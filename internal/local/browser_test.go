package local

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"leftcue/internal/collect"
)

const testChromeOrigin = "chrome-extension://abcdefghijklmnopabcdefghijklmnop"

// All tests use only temporary data and synthetic observations.
type bridgeFixture struct {
	t       *testing.T
	dir     string
	now     time.Time
	store   *Store
	handler http.Handler
	live    *QuotaSync
	cancel  context.CancelFunc
}

func testBridge(t *testing.T) *bridgeFixture {
	t.Helper()
	b := &bridgeFixture{t: t, dir: t.TempDir(), now: walletSyncTime}
	b.restart()
	t.Cleanup(func() { b.cancel(); b.live.Wait(); b.store.Close() })
	return b
}

func (b *bridgeFixture) restart() {
	b.t.Helper()
	if b.store != nil {
		b.cancel()
		b.live.Wait()
		if err := b.store.Close(); err != nil {
			b.t.Fatal(err)
		}
	}
	s, err := Open(b.dir)
	if err != nil {
		b.t.Fatal(err)
	}
	b.store = s
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	live := memberSync(b.t, ctx, s, &b.now, QuotaReader{})
	b.live = live
	live.SetBrowserReader(func(context.Context, string, string) ([]byte, error) { return nil, nil })
	b.handler = s.Handler(grokTestHost, fstest.MapFS{}, func() bool { return false }, live)
}

func (b *bridgeFixture) call(method, path, origin, body string, want int, edits ...func(*http.Request)) []byte {
	b.t.Helper()
	req := httptest.NewRequest(method, grokTestOrigin+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	req.Header.Set("X-LeftCue", "1")
	if origin != grokTestOrigin {
		req.Header.Set("Sec-Fetch-Site", "cross-site")
	}
	for _, edit := range edits {
		edit(req)
	}
	res := httptest.NewRecorder()
	b.handler.ServeHTTP(res, req)
	if res.Code != want {
		b.t.Fatalf("%s %s: HTTP %d, want %d", method, path, res.Code, want)
	}
	if res.Header().Get("Access-Control-Allow-Origin") != "" || res.Header().Get("Cache-Control") != "no-store" {
		b.t.Fatal("response allowed cross-origin reads or caching")
	}
	return res.Body.Bytes()
}

func (b *bridgeFixture) configure(body string, code int) {
	b.t.Helper()
	b.call("POST", "/api/browser", grokTestOrigin, body, code)
}

// Exercise the internal reader's validation directly, independently of
// scheduling and cooldowns. There is no HTTP endpoint for observations.
func (b *bridgeFixture) submit(body, want string) {
	b.t.Helper()
	var item struct{ Source string }
	if json.Unmarshal([]byte(body), &item) != nil {
		b.t.Fatal("invalid projection fixture")
	}
	bridge := b.live.browser
	bridge.mu.Lock()
	defer bridge.mu.Unlock()
	p := bridge.observe(b.live.ctx, browserJob{source: item.Source, mode: "connect"}, []byte(body), b.now)
	if p.State != want {
		b.t.Fatalf("observation state %q, want %q", p.State, want)
	}
	if err := bridge.save(b.live.ctx, item.Source, p); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bridgeFixture) status() browserView {
	b.t.Helper()
	raw := b.call("GET", "/api/quotas", grokTestOrigin, "", 200)
	var payload struct{ Browser browserView }
	if json.Unmarshal(raw, &payload) != nil || payload.Browser.Enabled == nil || payload.Browser.Sources == nil || strings.Contains(string(raw), `"pending"`) {
		b.t.Fatal("incorrect reader state or exposed pending observation")
	}
	return payload.Browser
}

func TestBrowserAccessBoundaries(t *testing.T) {
	b := testBridge(t)
	const connect = `{"action":"connect","source":"grok"}`
	for _, body := range []string{
		connect + "{}", connect + strings.Repeat(" ", 2048), `{"action":"connect","origin":"` + testChromeOrigin + `"}`,
		`{"action":"connect","source":"https://example.invalid"}`, `{"action":"connect","source":"unknown"}`,
		`{"action":"connect","source":"grok","script":"test"}`, `{"action":"connect","source":"grok","source":"play"}`,
		`{"action":"connect","Source":"grok"}`, `{"action":"connect","source":null}`, `{"action":"connect"}`,
		`{"action":"load","source":"grok"}`, `{"action":"clear","source":"grok"}`, `{"action":"disconnect"}`,
		`{"action":"bind","source":"play","ticket":"one","id":"id"}`, `{"source":"grok","used":10}`,
	} {
		b.configure(body, 400)
	}
	for _, path := range []string{"/api/quotas", "/api/state", "/api/browser-sync"} {
		b.call("GET", path, testChromeOrigin, "", 403)
	}
	for _, path := range []string{"/api/browser", "/api/browser-sync", "/api/load-quotas"} {
		b.call("POST", path, testChromeOrigin, connect, 403)
		b.call("POST", path, "https://example.invalid", connect, 403)
		b.call("POST", path, grokTestOrigin, connect, 403, func(r *http.Request) { r.Header.Del("X-LeftCue") })
		b.call("POST", path, grokTestOrigin, connect, 403, func(r *http.Request) { r.Host = "other.invalid" })
		b.call("POST", path, grokTestOrigin, connect, 403, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") })
	}
	b.call("POST", "/api/browser-sync", grokTestOrigin, connect, 405)
	b.call("POST", "/api/browser", grokTestOrigin, connect, 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	if v := b.status(); !v.Available || v.Running || len(v.Enabled) > 0 || len(v.Sources) > 0 {
		t.Fatal("invalid command started a read")
	}
	b.live.SetBrowserReader(nil)
	b.configure(connect, 409)
	if b.status().Available {
		t.Fatal("missing reader advertised as available")
	}
	b.live.SetBrowserReader(func(context.Context, string, string) ([]byte, error) {
		t.Error("cache-only invoked a website")
		return nil, nil
	})
	b.store.UseCacheOnly()
	b.configure(connect, 409)
	if b.status().Available {
		t.Fatal("cache-only advertised website reads")
	}
}

func TestBrowserSubscriptionDatesAndWeeklyWindow(t *testing.T) {
	b := testBridge(t)
	grok := grokPremiumFixture("demo", b.now)
	grok.BillingBrand, grok.Subscription = "", nil
	google := memberFixture("demo", b.now)
	google.Tier, google.TierAt = "ultra", b.now.Unix()
	chat := memberFixture("demo", b.now)
	chat.ID, chat.Source, chat.Provider, chat.Tier = "codex-"+collect.Hash("demo"), "codex", "ChatGPT", "proLite"
	for _, q := range []collect.Quota{google, chat, grok} {
		saveMemberFixture(t, b.store, q)
	}
	const grokBase = `{"source":"grok","email":"demo@example.invalid","tier":"premium"`
	const usage = grokBase + `,"used":23.25,"resetDayUTC":"2027-02-05"}`
	b.submit(usage, "skipped")
	for _, tc := range []struct {
		q                      collect.Quota
		source, renewal, extra string
	}{
		{google, "play", "auto", ""}, {chat, "chatgpt", "end", ""}, {grok, "grok", "auto", `,"used":23.25,"resetDayUTC":"2027-02-05"`},
	} {
		body := `{"source":"` + tc.source + `","email":"DEMO@example.invalid","tier":"` + tc.q.Tier + `","date":"2027-03-01","renewal":"` + tc.renewal + `"` + tc.extra + `}`
		if tc.source != "grok" {
			b.call("POST", "/api/browser-sync", grokTestOrigin, body, 405)
		}
		b.submit(body, "ok")
		q := quotaByID(t, b.store, tc.q.ID, b.now)
		if q.Subscription == nil || !q.Subscription.Synced || q.Subscription.Date != "2027-03-01" || q.Subscription.Source != tc.source || q.Subscription.Renewal != tc.renewal ||
			q.Subscription.Tier != tc.q.Tier || q.At != tc.q.At || q.Provider != tc.q.Provider || b.status().Sources[tc.source].State != "ok" {
			t.Fatal("incorrect subscription projection")
		}
		if tc.source == "grok" {
			if q.BillingBrand != "Grok" || q.LimitsAt != b.now.Unix() || len(q.Limits) != 1 ||
				q.Limits[0] != (collect.Limit{Name: "每周共享", Left: 76.75, ResetDayUTC: "2027-02-05"}) {
				t.Fatal("incorrect Grok window or date precision")
			}
		} else if !reflect.DeepEqual(q.Limits, tc.q.Limits) || q.LimitsAt != 0 {
			t.Fatal("a subscription date changed ordinary quota data")
		}
		for _, rejected := range []string{
			strings.Replace(body, "DEMO@", "other@", 1), strings.Replace(body, "DEMO@", "d***o@", 1),
			strings.Replace(body, "2027-03-01", "2027-02-30", 1), strings.Replace(body, "2027-03-01", "2020-01-01", 1),
			strings.Replace(body, tc.q.Tier, "free", 1),
		} {
			b.submit(rejected, "skipped")
		}
		if !reflect.DeepEqual(q, quotaByID(t, b.store, tc.q.ID, b.now)) {
			t.Fatal("rejected date replaced prior quota or plan")
		}
	}
	before := quotaByID(t, b.store, grok.ID, b.now)
	// A well-formed but older observation must roll back the date with
	// the weekly window, even when the date itself would be accepted.
	b.now = b.now.Add(-time.Second)
	b.submit(grokBase+`,"date":"2027-04-01","renewal":"auto","used":18}`, "skipped")
	b.now = b.now.Add(time.Second)
	for _, suffix := range []string{
		`,"used":101}`, `,"used":-1}`, `,"used":24,"resetDayUTC":"2027-01-31"}`, `,"resetDayUTC":"2027-02-03"}`,
		`,"date":"2027-04-01","renewal":"auto","used":102}`,
	} {
		b.submit(grokBase+suffix, "skipped")
	}
	if !reflect.DeepEqual(before, quotaByID(t, b.store, grok.ID, b.now)) {
		t.Fatal("invalid usage partially changed the snapshot")
	}
	b.now = b.now.Add(time.Minute)
	b.submit(grokBase+`,"used":0}`, "ok")
	got := quotaByID(t, b.store, grok.ID, b.now)
	// A zero meter is real data, but does not prove a new reset window.
	want := before.Limits[0]
	want.Left = 100
	if got.LimitsAt != b.now.Unix() || len(got.Limits) != 1 || got.Limits[0] != want ||
		!reflect.DeepEqual(got.Subscription, before.Subscription) {
		t.Fatal("zero usage lost or a still-current reset day changed")
	}
	b.submit(grokBase+`,"used":100}`, "ok")
	if quotaByID(t, b.store, grok.ID, b.now).Limits[0].Left != 0 {
		t.Fatal("local Grok entry failed")
	}
	after := time.Date(2027, 2, 6, 0, 0, 0, 0, time.UTC)
	if err := updateGrokLimits(&got, []collect.Limit{{Name: "每周共享", Left: 100}}, after); err != nil ||
		got.Limits[0].ResetDayUTC != "" {
		t.Fatal("a previous UTC day leaked into the new reading")
	}
}

func TestBrowserWalletTicketsRequireDashboardConfirmation(t *testing.T) {
	b := testBridge(t)
	account := walletAccount("gemini")
	account.Email = "demo@example.invalid"
	body, err := json.Marshal(Preferences{Accounts: []Account{account}})
	if err != nil {
		t.Fatal(err)
	}
	b.call("PUT", "/api/accounts", grokTestOrigin, string(body), 200)
	key := strings.Repeat("a", 64)
	const prefix = `{"source":"gemini","email":"demo@example.invalid","ownerKey":"`
	input := prefix + key + `","balances":[{"currency":"USD","paid":9,"grant":5}]}`
	b.call("POST", "/api/browser-sync", grokTestOrigin, input, 405)
	for _, invalid := range []string{
		strings.Replace(input, "USD", "CNY", 1),
		strings.Replace(input, key, "", 1),
		strings.Replace(input, "demo@", "d***o@", 1),
		strings.Replace(input, `"paid":9`, `"paid":-1`, 1),
		`{"source":"bigmodel","unbound":true,"ownerKey":"` + key + `","balances":[{"currency":"CNY","total":0,"paid":0,"grant":0,"frozen":0}]}`,
		`{"source":"deepseek","balances":[{"currency":"CNY","paid":3}]}`,
	} {
		b.submit(invalid, "skipped")
	}
	for _, state := range b.status().Sources {
		if state.Ticket != "" || state.State == "confirm" {
			t.Fatal("invalid observation issued a confirmation ticket")
		}
	}
	pending := func() string {
		t.Helper()
		b.submit(input, "confirm")
		state := b.status().Sources["gemini"]
		if state.State != "confirm" || state.Ticket == "" || state.Email != account.Email || state.At != b.now.Unix() {
			t.Fatal("missing confirmation")
		}
		return state.Ticket
	}
	bind := func(ticket string) string {
		return `{"action":"bind","source":"gemini","id":"gemini","ticket":"` + ticket + `"}`
	}
	old := pending()
	b.restart()
	b.configure(bind(old), 409)
	old = pending()
	b.configure(`{"action":"disconnect","source":"gemini"}`, 200)
	b.live.Wait()
	if _, ok := b.status().Sources["gemini"]; ok {
		t.Fatal("pending identity survived disconnect")
	}
	b.configure(bind(old), 409)
	old = pending()
	b.now = b.now.Add(15 * time.Minute)
	b.configure(bind(old), 409)
	if expired := b.status().Sources["gemini"]; expired.State != "expired" || expired.Email != "" || expired.Ticket != "" {
		t.Fatal("expired pending data retained")
	}
	old = pending()
	ticket := pending()
	b.configure(bind(old), 409)
	b.configure(strings.Replace(bind(ticket), `"id":"gemini"`, `"id":"another"`, 1), 409)
	b.call("POST", "/api/browser", testChromeOrigin, bind(ticket), 403)
	if p := readWalletPrefs(t, b.store, 1); !reflect.DeepEqual(p.Accounts[0], account) {
		t.Fatal("unapproved observation modified a wallet")
	}
	captured := b.now.Unix()
	b.now = b.now.Add(2 * time.Minute)
	b.configure(bind(ticket), 200)
	b.configure(bind(ticket), 409)
	p := readWalletPrefs(t, b.store, 2)
	w := p.Accounts[0].Wallet
	if !w.Synced || w.At != captured || w.BrowserKey != key || *w.Balances[0].Paid != 9 || b.status().Sources["gemini"].Ticket != "" {
		t.Fatal("incorrect first confirmation")
	}
	b.submit(strings.Replace(input, `"paid":9`, `"paid":11`, 1), "ok")
	p = readWalletPrefs(t, b.store, 3)
	if *p.Accounts[0].Wallet.Balances[0].Paid != 11 {
		t.Fatal("verified key did not refresh its own balance")
	}
	b.submit(strings.Replace(input, `,"grant":5`, "", 1), "skipped")
	if !reflect.DeepEqual(p, readWalletPrefs(t, b.store, 3)) {
		t.Fatal("partial observation erased a balance")
	}
	b.submit(strings.Replace(input, key, strings.Repeat("b", 64), 1), "confirm")
	staleKey := b.status().Sources["gemini"].Ticket
	b.configure(bind(staleKey), 409)
	if !reflect.DeepEqual(p, readWalletPrefs(t, b.store, 3)) {
		t.Fatal("a different billing key took over an existing wallet")
	}
}

func TestBrowserTicketsStayScopedToPlatform(t *testing.T) {
	b := testBridge(t)
	ds, big := walletAccount("deepseek"), walletAccount("bigmodel")
	ds.Email, big.Email = "demo@example.invalid", "manual@example.invalid"
	body, err := json.Marshal(Preferences{Accounts: []Account{ds, big}})
	if err != nil {
		t.Fatal(err)
	}
	b.call("PUT", "/api/accounts", grokTestOrigin, string(body), 200)
	inputs := map[string]string{
		"deepseek": `{"source":"deepseek","email":"d***o@example.invalid","ownerKey":"` + strings.Repeat("c", 64) + `","balances":[{"currency":"CNY","paid":3,"noGrants":true},{"currency":"USD","paid":0,"noGrants":true}]}`,
		"bigmodel": `{"source":"bigmodel","unbound":true,"ownerKey":"` + strings.Repeat("d", 64) + `","balances":[{"currency":"CNY","total":9,"paid":7,"grant":2,"frozen":0}]}`,
	}
	for _, body := range inputs {
		b.submit(body, "confirm")
	}
	states := b.status().Sources
	bind := func(source, ticket string) string {
		return `{"action":"bind","source":"` + source + `","id":"` + source + `","ticket":"` + ticket + `"}`
	}
	b.configure(bind("bigmodel", states["deepseek"].Ticket), 409)
	for source := range inputs {
		b.configure(bind(source, states[source].Ticket), 200)
	}
	b.restart()
	for _, body := range inputs {
		b.submit(body, "ok")
	}
	p := readWalletPrefs(t, b.store, 5)
	if p.Accounts[0].Email != ds.Email || p.Accounts[1].Email != big.Email || p.Accounts[1].Wallet.EmailState != "unbound" ||
		!p.Accounts[0].Wallet.Synced || !p.Accounts[1].Wallet.Synced {
		t.Fatal("masked or unbound portal changed a manual email or did not retain its own link")
	}
}
