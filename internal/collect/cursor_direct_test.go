package collect

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func periodTestBody(now time.Time, used string) string {
	return fmt.Sprintf(`{"billingCycleStart":"%d","billingCycleEnd":%d,"planUsage":{"totalPercentUsed":%s,"autoPercentUsed":14,"apiPercentUsed":2}}`, now.Add(-time.Hour).UnixMilli(), now.Add(167*time.Hour).UnixMilli(), used)
}
func TestCursorPeriod(t *testing.T) {
	now := time.UnixMilli(1820000000123)
	for _, tc := range []struct {
		used string
		left float64
		ok   bool
	}{{"0", 100, true}, {"100", 0, true}, {"17.25", 82.75, true}, {"null", 0, false}, {"-1", 0, false}, {"101", 0, false}} {
		body := periodTestBody(now, tc.used)
		l, err := parseCursorPeriod([]byte(body), now)
		if tc.ok != (err == nil) || tc.ok && (l.Left != tc.left || l.ResetAtMs != now.Add(167*time.Hour).UnixMilli() || l.Reset != l.ResetAtMs/1000 || l.ResetDayUTC != "") {
			t.Fatal(tc, err, l)
		}
	}
	good := periodTestBody(now, "35")
	for _, s := range []string{strings.Replace(good, "totalPercentUsed", "unused", 1), periodTestBody(now.Add(-8*24*time.Hour), "10"), periodTestBody(now.Add(4*time.Hour), "20"), strings.Replace(good, fmt.Sprint(now.Add(167*time.Hour).UnixMilli()), fmt.Sprint(now.Add(670*time.Hour).UnixMilli()), 1), strings.Replace(good, `"planUsage":{`, `"planUsage":{"enabled":false,`, 1), strings.Replace(good, `"planUsage":{`, `"planUsage":{"totalPercentUsed":44,`, 1)} {
		if _, err := parseCursorPeriod([]byte(s), now); err == nil {
			t.Error("invalid period accepted")
		}
	}
}
func TestCursorDirect(t *testing.T) {
	for _, scenario := range []string{"ok", "already-authorized", "once", "expired", "wrong", "switch", "denied", "team", "changed", "unknown", "empty"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			home := t.TempDir()
			id := "auth0|user_mock"
			profile := `{"authId":"auth0|user_mock"}`
			writeTestCursorDesktop(t, home, profile, id, "a@example.invalid")
			rows, err := CursorAccount(ctx, home)
			if err != nil || len(rows) != 1 {
				t.Fatal("no account")
			}
			q := rows[0]
			q.BillingBrand = "Grok"
			q.Source = "cursor"
			if scenario == "unknown" {
				q.BillingBrand = ""
			}
			if scenario == "team" {
				writeTestCursorConfig(t, home, `{"authInfo":{"authId":"auth0|user_mock","email":"a@example.invalid","teamId":"other"}}`)
			}
			sub, exp := id, time.Now().Unix()+1000
			if scenario == "wrong" {
				sub = "different"
			}
			if scenario == "expired" {
				exp = 1
			}
			var login string
			save := func(n int) {
				claims, _ := json.Marshal(map[string]any{"sub": sub, "exp": exp, "test": n, "scenario": scenario, "instance": time.Now().UnixNano()})
				login = "mock." + base64.RawURLEncoding.EncodeToString(claims) + ".unsigned"
			}
			if scenario != "empty" {
				save(1)
			}
			marker := filepath.Join(home, ".local/bin")
			os.MkdirAll(marker, 0700)
			os.WriteFile(filepath.Join(marker, "cursor-agent"), []byte("#!/bin/sh\ntouch "+filepath.Join(home, "called")), 0700)
			calls := 0
			rt := quotaTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				if scenario == "switch" {
					writeTestCursorDesktop(t, home, `{"authId":"other"}`, "other", "b@example.invalid")
				}
				if scenario == "changed" {
					save(2)
				}
				if scenario == "denied" {
					return quotaResponse(401, "private"), nil
				}
				return quotaResponse(200, periodTestBody(time.Now(), "24.5")), nil
			})
			l, err := cursorWeekly(ctx, home, q, rt, func(prompt bool) string {
				if scenario == "once" && !prompt {
					return ""
				}
				if prompt && (scenario != "once" || calls > 0) {
					t.Fatal("unexpected prompt")
				}
				return login
			}, scenario == "once" || scenario == "already-authorized")
			if scenario == "ok" || scenario == "already-authorized" || scenario == "once" {
				if err != nil || l.Left != 75.5 || calls != 1 {
					t.Fatal(l, err, calls)
				}
			} else if l.Name != "" {
				t.Fatal("unverified quota accepted")
			}
			if (scenario == "denied" || scenario == "switch" || scenario == "changed" || scenario == "wrong") && err != ErrCursorIdentity {
				t.Fatal("identity mismatch lost", err)
			}
			if (scenario == "wrong" || scenario == "team" || scenario == "unknown" || scenario == "expired" || scenario == "empty") && calls != 0 {
				t.Fatal("invalid session caused a request")
			}
			if _, err := os.Stat(filepath.Join(home, "called")); !os.IsNotExist(err) {
				t.Fatal("ran CLI")
			}
		})
	}
}

func TestCursorLoginBounded(t *testing.T) {
	var gate cursorLoginGate
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started, unblock, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(returned)
		if s, ok := gate.lookup(ctx, func(bool) string { close(started); <-unblock; return "late" }, true); ok || s != "" {
			t.Error("accepted late authorization")
		}
	}()
	<-started
	cancel()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("blocked on system dialog")
	}
	for _, mode := range []bool{true, false} {
		if _, ok := gate.lookup(context.Background(), func(bool) string { t.Error("concurrent request"); return "" }, mode); ok {
			t.Fatal("concurrent authorization")
		}
	}
	close(unblock)
	deadline := time.Now().Add(time.Second)
	for gate.busy.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s, ok := gate.lookup(context.Background(), func(bool) string { return "fresh" }, false); !ok || s != "fresh" {
		t.Fatal("late grant reused or blocked login")
	}
}

func TestCursorEmailConflict(t *testing.T) {
	home := t.TempDir()
	writeTestCursorDesktop(t, home, `{"authId":"id-A"}`, "id-A", "a@example.invalid")
	writeTestCursorConfig(t, home, `{"authInfo":{"authId":"id-A","email":"other@example.invalid"}}`)
	if rows, err := CursorAccount(context.Background(), home); err != ErrCursorIdentity || len(rows) > 0 {
		t.Fatal("conflicting emails merged")
	}
}
