//go:build darwin || linux

package local

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"leftcue/internal/collect"
)

const agyExample = `{"email":"Sample@example.invalid","product":"antigravity","plan_tier":"Google AI Ultra","quota":{"gemini-5h":{"remaining_fraction":0.125,"reset_in_seconds":120},"gemini-weekly":{"remaining_fraction":0},"3p-5h":{"disabled":true,"remaining_fraction":1}},"display_name":"not-forwarded","remaining_credits":19}`

func TestAgySocketRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("long", 32))
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(dir)
	ForwardAgyStatus(dir, strings.NewReader(agyExample))
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("helper created a listener or backlog")
	}
	results := make(chan collect.Quota, 10)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stop, err := ListenAgyStatus(ctx, dir, func(q collect.Quota) { results <- q })
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if other, err := ListenAgyStatus(ctx, dir, func(collect.Quota) {}); err == nil {
		other()
		t.Fatal("second listener took over")
	}
	for _, invalid := range []string{
		"{}",
		strings.Replace(agyExample, "Google AI Ultra", "", 1),
		`{"email":"sample@example.invalid","plan_tier":"pro"}`,
		`{"email":"sample@example.invalid","plan_tier":"plus","quota":{"3p-5h":{"disabled":true,"remaining_fraction":1}}}`,
	} {
		ForwardAgyStatus(dir, strings.NewReader(invalid))
	}
	now := time.Now().Unix()
	ForwardAgyStatus(dir, strings.NewReader(agyExample))
	select {
	case q := <-results:
		if q.ID != "agy-"+collect.Hash("email", "sample@example.invalid") ||
			q.Email != "" || q.DisplayName != "" || q.Credits != nil ||
			q.Provider != "Google" || q.Source != "agy" || q.Tier != "ultra" ||
			q.At < now || q.TierAt != q.At || q.LimitsAt != q.At || q.LimitsSource != "agy-passive" ||
			len(q.Limits) != 2 || q.Limits[0].Left != 12.5 || q.Limits[0].Reset != q.At+120 ||
			q.Limits[1].Name != "Gemini · 每周" || q.Limits[1].Left != 0 {
			t.Fatal("unexpected quota or excess fields")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no frame")
	}
	cancel()
	stop()
	_, sock, err := agyPaths(dir)
	if err != nil || len(sock) > 103 {
		t.Fatal("missing short path")
	}
	if _, err := os.Lstat(filepath.Dir(sock)); !os.IsNotExist(err) {
		t.Fatal("short temporary directory left behind")
	}
	if len(results) != 0 {
		t.Fatal("accepted incomplete frames")
	}
	after, _ := os.Stat(dir)
	if before.Mode() != after.Mode() {
		t.Fatal("changed permissions on data directory")
	}
}

func TestAgySocketBusy(t *testing.T) {
	dir := t.TempDir()
	entered := make(chan struct{}, 1)
	block := make(chan struct{})
	stop, err := ListenAgyStatus(t.Context(), dir, func(collect.Quota) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-block
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	defer close(block)
	ForwardAgyStatus(dir, strings.NewReader(agyExample))
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("no callback")
	}
	var senders sync.WaitGroup
	start := time.Now()
	for range 40 {
		senders.Go(func() { ForwardAgyStatus(dir, strings.NewReader(agyExample)) })
	}
	senders.Wait()
	if time.Since(start) > time.Second {
		t.Fatal("a busy receiver blocked status callbacks")
	}
}

func TestAgySocketOwnership(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "lc-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	private := filepath.Join(dir, ".agy")
	sock := filepath.Join(private, "status.sock")
	start := func(wantOK bool) func() {
		t.Helper()
		stop, err := ListenAgyStatus(t.Context(), dir, func(collect.Quota) {})
		if (err == nil) != wantOK {
			if stop != nil {
				stop()
			}
			t.Fatalf("want success %v, got %v", wantOK, err)
		}
		return stop
	}
	if err := os.Symlink(t.TempDir(), private); err != nil {
		t.Fatal(err)
	}
	start(false)
	if err := os.Remove(private); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(private, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(private, 0755); err != nil {
		t.Fatal(err)
	}
	start(false)
	if err := os.Chmod(private, 0700); err != nil {
		t.Fatal(err)
	}
	writeOther := func() {
		t.Helper()
		if err := os.WriteFile(sock, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	checkOther := func() {
		t.Helper()
		if b, err := os.ReadFile(sock); err != nil || string(b) != "keep" {
			t.Fatal("removed unrelated file")
		}
	}
	writeOther()
	start(false)
	checkOther()
	if err := os.Remove(sock); err != nil {
		t.Fatal(err)
	}
	previous, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: sock, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer previous.Close()
	if err := os.Chmod(sock, 0600); err != nil {
		t.Fatal(err)
	}
	start(false)
	// Inspect what actually crossed the socket, including any fields the
	// normal receiver would drop. All input here is synthetic.
	ForwardAgyStatus(dir, strings.NewReader(agyExample))
	if err := previous.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var buf [agyPacketMax + 1]byte
	n, err := previous.Read(buf[:])
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := decodeAgyPacket(buf[:n], time.Now().Unix()); !ok || strings.Contains(string(buf[:n]), "@") ||
		strings.Contains(string(buf[:n]), "not-forwarded") {
		t.Fatal("helper sent fields outside the whitelist")
	}
	previous.Close()
	stop := start(true)
	if info, err := os.Lstat(sock); err != nil || info.Mode().Perm() != 0600 || info.Mode().Type() != os.ModeSocket {
		t.Fatal("not a private socket")
	}
	stop()
	if _, err := os.Lstat(sock); !os.IsNotExist(err) {
		t.Fatal("socket not cleaned up")
	}
	stop = start(true)
	defer stop()
	if err := os.Remove(sock); err != nil {
		t.Fatal(err)
	}
	writeOther()
	stop()
	checkOther()
}

func TestAgySocketWhitelist(t *testing.T) {
	const now = 1600000000
	id := "agy-" + collect.Hash("email", "sample@example.invalid")
	window := `{"Name":"Gemini · 每周","Left":0,"Reset":0}`
	good := `{"ID":"` + id + `","Tier":"pro","At":1600000000,"Limits":[` + window + `]}`
	if _, ok := decodeAgyPacket([]byte(good), now); !ok {
		t.Fatal("valid zero failed")
	}
	for name, replacement := range map[string][2]string{
		"identity":          {id, "agy-current"},
		"raw identity":      {id, "sample@example.invalid"},
		"unknown tier":      {"pro", "other"},
		"missing tier":      {`"Tier":"pro",`, ""},
		"unknown pool":      {"Gemini", "future"},
		"no windows":        {window, ""},
		"duplicate pool":    {window, window + "," + window},
		"missing percent":   {`"Left":0,`, ""},
		"null percent":      {`"Left":0`, `"Left":null`},
		"duplicate percent": {`"Left":0`, `"Left":100,"Left":0`},
		"negative":          {`"Left":0`, `"Left":-1`},
		"excess":            {`"Left":0`, `"Left":101`},
		"expired window":    {`"Reset":0`, `"Reset":1600000000`},
		"far reset":         {`"Reset":0`, `"Reset":1600691201`},
		"future":            {"1600000000", "1600000001"},
		"replay":            {"1600000000", "1599999989"},
		"extra field":       {`"Reset":0`, `"Reset":0,"account":"ignored"`},
		"oversize":          {`"Tier"`, strings.Repeat(" ", agyPacketMax) + `"Tier"`},
	} {
		bad := strings.Replace(good, replacement[0], replacement[1], 1)
		if _, ok := decodeAgyPacket([]byte(bad), now); ok {
			t.Errorf("accepted %s", name)
		}
	}
}
