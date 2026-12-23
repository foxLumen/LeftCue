package local

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type forbiddenVault struct{}

func (forbiddenVault) Add(string, []byte) bool    { panic("unexpected keychain add") }
func (forbiddenVault) Load(string) ([]byte, bool) { panic("unexpected keychain read") }
func (forbiddenVault) Delete(string) bool         { panic("unexpected keychain delete") }

const piDS = "sk-testonly-fake-example-01"
const piBM = "fakeexample.secret02"

func piFiles(t *testing.T) (string, string) {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join(home, ".pi", "agent")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	return home, path
}
func putPi(t *testing.T, dir, slot, value string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, slot+".json"), []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}
func piAuth(ds string) string {
	return `{"deepseek":{"type":"api_key","key":"` + ds + `"},"zhipu-api":{"type":"api_key","key":"` + piBM + `"}}`
}
func (b *bridgeFixture) piList(id string) []walletCandidate {
	b.t.Helper()
	body := b.call("POST", "/api/wallet-candidates", grokTestOrigin, `{"id":"`+id+`"}`, 200)
	var rows []walletCandidate
	if json.Unmarshal(body, &rows) != nil || bytes.Contains(body, []byte(piDS)) || bytes.Contains(body, []byte(piBM)) {
		b.t.Fatal("unsafe discovery response")
	}
	return rows
}
func (b *bridgeFixture) bindPi(id, token, want string) {
	b.t.Helper()
	b.bindPiVersion(id, token, b.live.Status().Direct[id].GrantVersion, want)
}
func (b *bridgeFixture) bindPiVersion(id, token, version, want string) {
	b.t.Helper()
	input := map[string]string{"id": id, "candidate": token}
	if version != "" {
		input["grantVersion"] = version
	}
	raw, _ := json.Marshal(input)
	body := b.call("POST", "/api/bind-wallet-key", grokTestOrigin, string(raw), 200)
	var status accountRefreshResult
	if json.Unmarshal(body, &status) != nil || status.Started != (want == "") || status.Reason != want {
		b.t.Fatalf("wrong Pi bind status %s", body)
	}
}
func noPiPrompt(context.Context, string) ([]byte, error) { panic("unexpected prompt") }

func TestPiWalletNoKeychain(t *testing.T) {
	b := testBridge(t)
	ds, bm := walletAccount("deepseek"), walletAccount("bigmodel")
	ds.Wallet.At, bm.Wallet.At = b.now.Unix()-60, b.now.Unix()-60
	body, _ := json.Marshal(Preferences{Accounts: []Account{ds, bm}})
	b.call("PUT", "/api/accounts", grokTestOrigin, string(body), 200)
	home, dir := piFiles(t)
	putPi(t, dir, "auth", piAuth(piDS))
	dc, bc := 0, 0
	var fault error
	install := func() {
		b.live.SetDeepSeekReader(noPiPrompt, func(_ context.Context, key []byte) ([]WalletBalance, error) {
			if string(key) != piDS {
				t.Error("wrong key")
			}
			dc++
			return append(demoBalances(), WalletBalance{Currency: "USD", Total: walletAmount(0), Paid: walletAmount(0), Grant: walletAmount(0)}), fault
		})
		b.live.SetBigModelReader(noPiPrompt, func(_ context.Context, key []byte) ([]WalletBalance, error) {
			if string(key) != piBM {
				t.Error("wrong provider")
			}
			bc++
			return parseBigModelBalance([]byte(reportSample))
		})
		b.live.UseWalletFiles(home)
		b.live.UseDeepSeekKeychain(forbiddenVault{})
		b.live.UseBigModelKeychain(forbiddenVault{})
	}
	install()
	b.call("POST", "/api/wallet-candidates", "https://example.invalid", `{"id":"deepseek"}`, 403)
	b.call("POST", "/api/wallet-candidates", grokTestOrigin, `{"id":"deepseek","path":"other"}`, 400)
	for _, input := range []string{`{"id":"deepseek"}`, `{"id":"deepseek","key":"value"}`, `{"id":"deepseek","candidate":""}`, `{"id":"deepseek","candidate":"foo","candidate":"bar"}`} {
		b.call("POST", "/api/bind-wallet-key", grokTestOrigin, input, 400)
	}
	d, big := b.piList("deepseek"), b.piList("bigmodel")
	if len(d) != 1 || len(big) != 1 || d[0].Mask != "sk••••01" || big[0].Mask != "fa••••02" || !choiceToken.MatchString(d[0].ID) {
		t.Fatal("missing masked choice")
	}
	b.bindPi("deepseek", big[0].ID, "unavailable")
	b.live.schedule(demand{page: "accounts", section: "api", manual: true})
	b.live.Wait()
	if dc+bc != 0 {
		t.Fatal("unconfirmed request")
	}
	b.bindPi("deepseek", d[0].ID, "")
	b.bindPi("bigmodel", big[0].ID, "")
	b.live.Wait()
	if dc != 1 || bc != 1 {
		t.Fatal("missing first check")
	}
	for _, id := range []string{"deepseek", "bigmodel"} {
		st := b.live.Status().Direct[id]
		g := b.live.direct.grants[id]
		if !st.Connected || !st.Saved || st.KeyMask == "" || len(g.key) != 0 || len(b.piList(id)) != 1 || !b.piList(id)[0].Current {
			t.Fatal("bad grant", id)
		}
		var sealed []byte
		if err := b.store.db.QueryRow("SELECT link FROM wallet_grants WHERE id=?", id).Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		plain, err := b.store.accountCipher.Open(nil, nil, sealed, []byte(id+"/"+id))
		if err != nil || bytes.Contains(plain, []byte(piDS)) || bytes.Contains(plain, []byte(piBM)) || !fileReference.Match(plain[:len(plain)-32]) {
			t.Fatal("bad reference")
		}
	}
	b.restart()
	install()
	b.now = b.now.Add(time.Minute)
	b.refreshOne("deepseek", "")
	b.refreshOne("bigmodel", "")
	b.live.Wait()
	b.now = b.now.Add(time.Minute)
	b.live.schedule(demand{page: "accounts", section: "api", manual: true})
	b.live.Wait()
	if dc != 3 || bc != 3 {
		t.Fatal("manual checks after restart", dc, bc)
	}
	b.now = b.now.Add(5 * time.Minute)
	b.live.schedule(demand{page: "accounts", section: "api"})
	b.live.Wait()
	if dc != 4 || bc != 4 {
		t.Fatal("page schedule")
	}
	b.now = b.now.Add(24*time.Hour - time.Second)
	b.live.schedule(demand{section: "api", background: true})
	b.live.Wait()
	if dc != 4 || bc != 4 {
		t.Fatal("early daily refresh")
	}
	b.now = b.now.Add(time.Second)
	b.live.schedule(demand{section: "api", background: true})
	b.live.Wait()
	if dc != 5 || bc != 5 {
		t.Fatal("missing idle check")
	}
	last := b.now.Unix()
	fault = errBalanceTimeout
	b.now = b.now.Add(time.Minute)
	b.refreshOne("deepseek", "")
	b.live.Wait()
	if s := b.live.Status().Direct["deepseek"]; !s.Failed || !s.Connected || s.Problem != "timeout" {
		t.Fatal("lost grant on network failure")
	}
	b.directAction("disconnect", "deepseek", "")
	if data, err := os.ReadFile(filepath.Join(dir, "auth.json")); err != nil || string(data) != piAuth(piDS) {
		t.Fatal("Pi was changed")
	}
	putPi(t, dir, "auth", strings.Replace(piAuth(piDS), piBM, "fakedifferent.secret02", 1))
	b.now = b.now.Add(time.Minute)
	b.refreshOne("bigmodel", "")
	b.live.Wait()
	if bc != 5 || b.live.Status().Direct["bigmodel"].Connected || b.live.Status().Direct["bigmodel"].Problem != "changed" {
		t.Fatal("silently followed key rotation")
	}
	b.restart()
	install()
	b.bindPi("deepseek", d[0].ID, "unavailable")
	if len(b.live.Status().Direct) != 0 {
		t.Fatal("revoked grant restored")
	}
	for _, a := range mustPiPrefs(t, b).Accounts {
		if a.Wallet.At != last {
			t.Fatal("failure changed last success")
		}
	}
	snap := b.call("GET", "/api/quotas", grokTestOrigin, "", 200)
	if bytes.Contains(snap, []byte(piDS)) || bytes.Contains(snap, []byte(piBM)) || bytes.Contains(snap, []byte(d[0].ID)) {
		t.Fatal("sensitive snapshot")
	}
}
func mustPiPrefs(t *testing.T, b *bridgeFixture) Preferences {
	t.Helper()
	p, err := b.store.preferences(b.live.ctx)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPiWalletSourcesAndDuplicates(t *testing.T) {
	b := deepSeekFixture(t)
	home, dir := piFiles(t)
	calls := 0
	install := func() {
		b.live.SetDeepSeekReader(noPiPrompt, func(context.Context, []byte) ([]WalletBalance, error) { calls++; return demoBalances(), nil })
		b.live.UseWalletFiles(home)
	}
	install()
	models := func(host, key string) string {
		return `{"providers":{"deepseek":{"baseUrl":"https://` + host + `/v1","apiKey":"` + key + `"}}}`
	}
	putPi(t, dir, "auth", piAuth("!echo forbidden"))
	putPi(t, dir, "models", models("api.deepseek.com.invalid", piDS))
	if len(b.piList("a")) != 0 {
		t.Fatal("unsafe config accepted")
	}
	putPi(t, dir, "auth", piAuth(piDS))
	putPi(t, dir, "models", models("api.deepseek.com", piDS))
	list := b.piList("a")
	if len(list) != 1 {
		t.Fatal("duplicated same key")
	}
	b.bindPi("b", list[0].ID, "unavailable")
	putPi(t, dir, "models", models("api.deepseek.com", piDS+"xx"))
	if len(b.piList("a")) != 2 {
		t.Fatal("lost second option")
	}
	putPi(t, dir, "auth", piAuth("sk-rotated-fake-sample-01"))
	b.bindPi("a", list[0].ID, "unavailable")
	if calls != 0 {
		t.Fatal("stale candidate submitted")
	}
	b.bindPi("a", b.piList("a")[1].ID, "")
	b.live.Wait()
	b.restart()
	install()
	if !b.live.Status().Direct["a"].Connected {
		t.Fatal("restore should work without a vault")
	}
	b.bindPi("b", b.piList("b")[1].ID, "")
	b.live.Wait()
	if calls != 1 || b.live.Status().Direct["b"].Connected {
		t.Fatal("duplicate binding")
	}
	file := filepath.Join(dir, "auth.json")
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if len(b.piList("b")) != 1 {
		t.Fatal("insecure file")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("models.json", file); err != nil {
		t.Fatal(err)
	}
	if b.live.direct.files.config(".pi/agent/auth.json") != nil {
		t.Fatal("followed symlink")
	}
}

func TestWalletFilePriorityAndSwitch(t *testing.T) {
	b := deepSeekFixture(t)
	home, dir := piFiles(t)
	for _, path := range []string{".dsh/profiles/desktop", ".gemini", ".grok"} {
		if err := os.MkdirAll(filepath.Join(home, path), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const first = "sk-example-harness-key-01"
	const custom = "sk-example-custom-key-02"
	const last = "sk-example-grok-key-03"
	const older = "sk-example-gemini-key-04"
	write(".dsh/.credentials.yaml", "version: 1\nrefs:\n  DEEPSEEK_API_KEY: "+first+"\n  CUSTOM_EAST: "+custom+"\n  UNKNOWN: "+older+"\nrecords:\n  DEEPSEEK_API_KEY: "+last+"\n")
	write(".dsh/profiles/desktop/cordis.patch.yml", "plugins:\n  - baseUrl: https://api.deepseek.com/v1\n    apiKeyEnv: CUSTOM_EAST\n")
	write(".gemini/settings.json", `{"providers":{"demo":{"baseUrl":"https://api.deepseek.com/v1","apiKey":"`+older+`","updatedAt":"2024-02-01T00:00:00Z"}}}`)
	write(".grok/config.toml", "[providers.d]\nbase_url='https://api.deepseek.com/v1'\napi_key='"+last+"'\nupdated_at=1735862400000\n")
	putPi(t, dir, "auth", piAuth(piDS))
	var calls []string
	var fault error
	install := func() {
		b.live.SetDeepSeekReader(noPiPrompt, func(_ context.Context, key []byte) ([]WalletBalance, error) {
			calls = append(calls, string(key))
			return demoBalances(), fault
		})
		b.live.UseWalletFiles(home)
		b.live.UseDeepSeekKeychain(forbiddenVault{})
	}
	install()
	rows := b.piList("a")
	if len(rows) != 5 || !rows[0].Official || !rows[0].Default || !rows[1].Official || rows[1].Default ||
		rows[0].Path != "~/.dsh/.credentials.yaml" || rows[0].Mask != "sk••••01" || rows[1].Mask != "sk••••02" ||
		rows[2].Source != "Grok Build" || rows[3].Source != "Gemini CLI" || rows[4].Source != "Pi" || len(calls) != 0 {
		t.Fatal("wrong wallet key ranking", len(rows))
	}
	putPi(t, dir, "auth", piAuth(first))
	rows = b.piList("a")
	if len(rows) != 4 || len(rows[0].Also) != 1 || rows[0].Also[0] != "~/.pi/agent/auth.json" {
		t.Fatal("duplicate source not consolidated")
	}
	b.bindPi("a", rows[0].ID, "")
	b.live.Wait()
	rows = b.piList("a")
	b.now = b.now.Add(time.Minute)
	fault = errBalanceDenied
	b.bindPi("a", rows[2].ID, "")
	b.live.Wait()
	if !b.piList("a")[0].Current {
		t.Fatal("failed switch dropped existing key")
	}
	fault = nil
	b.now = b.now.Add(time.Minute)
	b.bindPi("a", rows[1].ID, "")
	b.live.Wait()
	b.restart()
	install()
	if !b.piList("a")[1].Current {
		t.Fatal("new selection did not survive restart")
	}
	b.now = b.now.Add(time.Minute)
	b.refreshOne("a", "")
	b.live.Wait()
	if len(calls) != 4 || calls[0] != first || calls[1] != last || calls[2] != custom || calls[3] != custom {
		t.Fatal("wrong key used")
	}
}

func TestWalletEnvLiteralOnly(t *testing.T) {
	home, _ := piFiles(t)
	if err := os.Mkdir(filepath.Join(home, ".gemini"), 0700); err != nil {
		t.Fatal(err)
	}
	data := "DEEPSEEK_API_KEY=" + piDS + "\nDEEPSEEK_API_KEY_OTHER=$(command)\nZHIPU_API_KEY='" + piBM + "'\nGEMINI_API_KEY=sk-not-a-deepseek-key"
	if err := os.WriteFile(filepath.Join(home, ".gemini", ".env"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	p := &walletFiles{home: home}
	for _, provider := range []string{"deepseek", "bigmodel"} {
		options, _ := p.choices(walletAccount(provider), "", "", "")
		if len(options) != 1 || options[0].Path != "~/.gemini/.env" || options[0].Official {
			t.Fatal("unexpected env candidates")
		}
	}
}
