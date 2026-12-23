package local

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"leftcue/internal/collect"
)

const (
	connectGrok     = `{"action":"connect","source":"grok"}`
	refreshGrokSite = `{"action":"refresh","source":"grok"}`
	stopGrok        = `{"action":"disconnect","source":"grok"}`
	loadSites       = `{"action":"load"}`
	sampleGrok      = `{"source":"grok","email":"demo@example.invalid","tier":"premium","used":22}`
)

func (b *bridgeFixture) waitForSite(action string) browserView {
	b.t.Helper()
	raw := b.call("POST", "/api/browser", grokTestOrigin, action, 200)
	var res struct{ OK bool }
	if json.Unmarshal(raw, &res) != nil || !res.OK {
		b.t.Fatal("missing status on successful action")
	}
	b.live.Wait()
	v := b.status()
	if v.Running {
		b.t.Fatal("completed website read still running")
	}
	return v
}

func TestBrowserConnectRefreshAndPause(t *testing.T) {
	b := testBridge(t)
	q := grokPremiumFixture("demo", b.now)
	saveMemberFixture(t, b.store, q)
	calls := []string{}
	body := sampleGrok
	var failure error
	read := func(ctx context.Context, source, mode string) ([]byte, error) {
		calls = append(calls, source+"-"+mode)
		d, ok := ctx.Deadline()
		limit := 55 * time.Second
		if mode == "connect" {
			limit = 6 * time.Minute
		}
		if !ok || time.Until(d) > limit || time.Until(d) < limit-5*time.Second {
			t.Error("incorrect site deadline")
		}
		return []byte(body), failure
	}
	b.live.SetBrowserReader(read)
	b.configure(refreshGrokSite, 409)
	if v := b.waitForSite(loadSites); len(calls) != 0 || len(v.Enabled) != 0 {
		t.Fatal("passive load launched a new site")
	}
	for _, invalid := range []string{
		"", sampleGrok + "{}", sampleGrok + strings.Repeat(" ", 4096), strings.Replace(sampleGrok, `"used":22`, `"used":22,"extra":"ignored"`, 1),
		strings.Replace(sampleGrok, "demo@", "wrong@", 1),
		`{"source":"gemini","ownerKey":"` + strings.Repeat("f", 64) + `","email":"demo@example.invalid","balances":[{"currency":"USD","paid":3}]}`,
	} {
		body = invalid
		if v := b.waitForSite(connectGrok); v.Sources["grok"].State != "skipped" || len(v.Enabled) > 0 || len(v.Sources) > 1 {
			t.Fatal("bad projection authorized a site")
		}
	}
	b.restart()
	b.live.SetBrowserReader(read)
	if v := b.status(); v.Sources["grok"].State != "skipped" || len(v.Enabled) > 0 {
		t.Fatal("incomplete login cannot be cleared after restart")
	}
	calls = nil
	body = sampleGrok
	if v := b.waitForSite(connectGrok); !slices.Equal(v.Enabled, []string{"grok"}) || v.Sources["grok"].State != "ok" {
		t.Fatal("successful login did not enable site")
	}
	original := quotaByID(t, b.store, q.ID, b.now)
	if len(original.Limits) != 1 || original.Limits[0].Left != 78 {
		t.Fatal("reader did not save projected quota")
	}
	b.configure(connectGrok, 409)
	b.configure(refreshGrokSite, 409)
	b.restart()
	b.live.SetBrowserReader(read)
	b.now = b.now.Add(29 * time.Second)
	b.configure(refreshGrokSite, 409)
	b.waitForSite(loadSites)
	if !slices.Equal(calls, []string{"grok-connect"}) {
		t.Fatal("fresh data not reused across restart")
	}
	b.now = b.now.Add(time.Second)
	failure = errors.New("sensitive-test-unavailable")
	if v := b.waitForSite(refreshGrokSite); v.Sources["grok"].State != "skipped" || v.Sources["grok"].At != b.now.Unix() {
		t.Fatal("missing error status")
	}
	if strings.Contains(string(b.call("GET", "/api/quotas", grokTestOrigin, "", 200)), failure.Error()) ||
		!reflect.DeepEqual(original, quotaByID(t, b.store, q.ID, b.now)) {
		t.Fatal("reader failure leaked information or wiped valid data")
	}
	b.restart()
	b.live.SetBrowserReader(read)
	b.configure(refreshGrokSite, 409)
	b.now = b.now.Add(269 * time.Second)
	b.waitForSite(loadSites)
	if !slices.Equal(calls, []string{"grok-connect", "grok-refresh"}) {
		t.Fatal("on-demand load ignored the last successful poll")
	}
	b.now = b.now.Add(time.Second)
	failure = errors.New("login_required")
	if v := b.waitForSite(loadSites); v.Sources["grok"].State != "paused" || len(v.Enabled) != 1 {
		t.Fatal("login timeout did not pause site")
	}
	b.restart()
	b.live.SetBrowserReader(read)
	b.now = b.now.Add(48 * time.Hour)
	b.waitForSite(loadSites)
	b.configure(refreshGrokSite, 409)
	if !slices.Equal(calls, []string{"grok-connect", "grok-refresh", "grok-refresh"}) {
		t.Fatal("paused site accessed without consent")
	}
	failure = nil
	saveMemberFixture(t, b.store, grokPremiumFixture("demo", b.now))
	for _, failure = range []error{errors.New("cancel"), nil} {
		body = "{}"
		if v := b.waitForSite(connectGrok); v.Sources["grok"].State != "paused" {
			t.Fatal("incomplete re-login silently reauthorized old login")
		}
		b.restart()
		b.live.SetBrowserReader(read)
		before := len(calls)
		b.now = b.now.Add(48 * time.Hour)
		b.waitForSite(loadSites)
		if len(calls) != before {
			t.Fatal("automatic read after incomplete re-login")
		}
	}
	body = sampleGrok
	saveMemberFixture(t, b.store, grokPremiumFixture("demo", b.now))
	if v := b.waitForSite(connectGrok); v.Sources["grok"].State != "ok" {
		t.Fatal("explicit re-login failed")
	}
	failure = errors.New("clear failed")
	if v := b.waitForSite(stopGrok); v.Sources["grok"].State != "clear_failed" || len(v.Enabled) > 0 {
		t.Fatal("failure to clear not reported")
	}
	b.restart()
	b.live.SetBrowserReader(read)
	if v := b.waitForSite(loadSites); v.Sources["grok"].State != "clear_failed" || len(v.Enabled) > 0 {
		t.Fatal("unfinished cleanup re-enabled site")
	}
	failure = nil
	if v := b.waitForSite(stopGrok); len(v.Sources) != 0 || len(v.Enabled) != 0 || calls[len(calls)-1] != "grok-clear" {
		t.Fatal("retry did not clear site")
	}
	b.restart()
	if v := b.status(); len(v.Sources) != 0 || len(v.Enabled) != 0 {
		t.Fatal("disconnected site restored")
	}
}

func TestBrowserTimeoutDoesNotAuthorizeReads(t *testing.T) {
	b := testBridge(t)
	b.live.SetBrowserReader(func(_ context.Context, source, mode string) ([]byte, error) {
		return nil, errors.New("login_timeout")
	})
	b.waitForSite(connectGrok)
	b.restart()
	b.live.SetBrowserReader(func(_ context.Context, source, mode string) ([]byte, error) {
		t.Error("automatic read without a successful login")
		return nil, nil
	})
	b.now = b.now.Add(2 * 24 * time.Hour)
	if v := b.waitForSite(loadSites); v.Sources["grok"].State != "login_timeout" || len(v.Enabled) > 0 {
		t.Fatal("timed out connection should wait for the user")
	}
}

func TestBrowserCadenceByActivity(t *testing.T) {
	b := testBridge(t)
	site, at := b.live.browser, b.now.Unix()
	for _, source := range browserSites {
		site.links[source] = browserLink{synced: at, identity: "verified"}
		site.sources[source] = browserStatus{At: at, State: "ok"}
		rolling := source == "grok"
		if walletProviders[source] != "" {
			if site.due(source, at+86399, false) || !site.due(source, at+86400, false) ||
				site.due(source, at+29, true) || !site.due(source, at+30, true) {
				t.Errorf("wrong daily/manual website policy for %s", source)
			}
		}
		for _, interval := range []int64{300, 900} {
			if site.dueWithInterval(source, at+interval-1, false, interval) ||
				site.dueWithInterval(source, at+interval, false, interval) != rolling {
				t.Errorf("wrong frequency for %s at %d", source, interval)
			}
		}
		if site.dueWithInterval(source, at+29, false, 0) ||
			site.dueWithInterval(source, at+30, false, 0) != (source == "grok") {
			t.Errorf("invalid reset exception for %s", source)
		}
	}
}

func TestBrowserRenewalFailureDoesNotConsumeTheDay(t *testing.T) {
	b := testBridge(t)
	site, at := b.live.browser, b.now.Unix()
	for _, source := range []string{"chatgpt", "play"} {
		site.links[source] = browserLink{synced: b.now.AddDate(0, 0, -1).Unix(), identity: "verified", failures: 2}
		site.sources[source] = browserStatus{At: at, State: "skipped"}
		if site.due(source, at+119, false) || !site.due(source, at+120, false) {
			t.Errorf("%s failed renewal should retry after backoff", source)
		}
	}
}

func TestBrowserFailureBackoffSurvivesRestart(t *testing.T) {
	b := testBridge(t)
	saveMemberFixture(t, b.store, grokPremiumFixture("demo", b.now))
	b.submit(sampleGrok, "ok")
	b.now = b.now.Add(5 * time.Minute)
	for _, delay := range []int64{60, 120, 240, 480, 900, 900} {
		saveMemberFixture(t, b.store, grokPremiumFixture("demo", b.now))
		b.live.SetBrowserReader(func(context.Context, string, string) ([]byte, error) {
			return nil, errors.New("offline")
		})
		v := b.waitForSite(refreshGrokSite)
		want := b.now.Unix() + delay
		if v.NextRefresh["grok"] != want {
			t.Fatalf("incorrect retry time, want %ds after failure", delay)
		}
		b.restart()
		b.now = time.Unix(want-1, 0)
		b.configure(refreshGrokSite, 409)
		b.configure(connectGrok, 409)
		site := b.live.browser
		if site.dueWithInterval("grok", want-1, false, 0) || !site.due("grok", want, false) {
			t.Fatal("automatic refresh ignored failure backoff")
		}
		if b.status().NextRefresh["grok"] != want {
			t.Fatal("lost backoff on restart")
		}
		b.now = b.now.Add(time.Second)
	}
	saveMemberFixture(t, b.store, grokPremiumFixture("demo", b.now))
	b.live.SetBrowserReader(func(context.Context, string, string) ([]byte, error) {
		return []byte(sampleGrok), nil
	})
	if v := b.waitForSite(refreshGrokSite); v.NextRefresh["grok"] != b.now.Unix()+30 {
		t.Fatal("successful read did not reset backoff")
	}
	b.now = b.now.Add(30 * time.Second)
	b.live.SetBrowserReader(func(context.Context, string, string) ([]byte, error) {
		return nil, errors.New("login_timeout")
	})
	if v := b.waitForSite(refreshGrokSite); v.Sources["grok"].State != "paused" || v.NextRefresh["grok"] != 0 {
		t.Fatal("lost login did not pause refresh")
	}
}

func TestBrowserInterruptedRefreshAndLegacyMigration(t *testing.T) {
	b := testBridge(t)
	account := grokPremiumFixture("demo", b.now)
	saveMemberFixture(t, b.store, account)
	// Recreate the original schema and two previously connected sources.
	if _, err := b.store.db.Exec("ALTER TABLE browser_sources DROP COLUMN failures"); err != nil {
		t.Fatal(err)
	}
	at := b.now.Unix()
	if _, err := b.store.db.Exec(`INSERT INTO browser_sources(source,checked,synced,state,identity) VALUES
 ('grok',?,?,'skipped',?),('deepseek',?,?,'ok','verified')`, at, at-600, collect.Hash("grok", account.ID, account.Email), at, at); err != nil {
		t.Fatal(err)
	}
	b.restart()
	if v := b.status(); v.NextRefresh["grok"] != at+60 || v.NextRefresh["deepseek"] != at+30 {
		t.Fatal("legacy attempts not migrated independently")
	}
	b.now = b.now.Add(time.Minute)
	b.configure(`{"action":"refresh","source":"deepseek"}`, 409) // no matching local wallet
	started := make(chan struct{})
	b.live.SetBrowserReader(func(ctx context.Context, source, mode string) ([]byte, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	b.configure(refreshGrokSite, 200)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("missing refresh")
	}
	b.configure(refreshGrokSite, 409)
	b.restart()
	if v := b.status(); v.NextRefresh["grok"] != b.now.Unix()+120 || v.NextRefresh["deepseek"] != at+30 {
		t.Fatal("interruption lost retry delay or throttled another site")
	}
}

func TestBrowserRefreshRechecksQueuedIdentity(t *testing.T) {
	b := testBridge(t)
	saveMemberFixture(t, b.store, grokPremiumFixture("demo", b.now))
	b.submit(sampleGrok, "ok")
	b.now = b.now.Add(time.Minute)
	started, release := make(chan struct{}), make(chan struct{})
	b.live.SetBrowserReader(func(ctx context.Context, source, mode string) ([]byte, error) {
		if source != "play" {
			t.Error("website opened after the local account changed")
			return nil, nil
		}
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil, errors.New("cancel")
	})
	b.configure(`{"action":"connect","source":"play"}`, 200)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("missing first job")
	}
	b.configure(refreshGrokSite, 200)
	saveMemberFixture(t, b.store, grokPremiumFixture("another", b.now))
	close(release)
	b.live.Wait()
	b.configure(refreshGrokSite, 409)
	if v := b.status(); v.Running || v.Sources["grok"].State != "ok" {
		t.Fatal("skipping a stale queued request modified the last result")
	}
}

func TestBrowserDisconnectSerialAndShutdown(t *testing.T) {
	b := testBridge(t)
	q := grokPremiumFixture("demo", b.now)
	saveMemberFixture(t, b.store, q)
	gate := make(chan string, 6)
	var running atomic.Bool
	b.live.SetBrowserReader(func(ctx context.Context, source, mode string) ([]byte, error) {
		if running.Swap(true) {
			t.Error("overlapping site reads")
		}
		defer running.Store(false)
		gate <- source + "-" + mode
		if mode == "clear" {
			return nil, nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
			t.Error("read was not canceled")
		}
		return []byte(sampleGrok), nil // Even an uncooperative reader cannot save after disconnect.
	})
	next := func(want string) {
		t.Helper()
		select {
		case got := <-gate:
			if got != want {
				t.Fatalf("got job %s, want %s", got, want)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("missing event")
		}
	}
	b.configure(connectGrok, 200)
	next("grok-connect")
	b.configure(connectGrok, 409)
	b.configure(`{"action":"connect","source":"play"}`, 200)
	b.configure(`{"action":"disconnect","source":"play"}`, 200)
	if v := b.status(); !v.Running || v.Sources["grok"].State != "running" {
		t.Fatal("status blocked during login")
	}
	b.configure(stopGrok, 200)
	next("grok-clear")
	next("play-clear")
	b.live.Wait()
	if v := b.status(); v.Running || len(v.Sources) != 0 || len(v.Enabled) != 0 || quotaByID(t, b.store, q.ID, b.now).LimitsAt != 0 {
		t.Fatal("late login result committed")
	}
	b.configure(connectGrok, 200)
	next("grok-connect")
	b.configure(`{"action":"connect","source":"play"}`, 200)
	b.cancel()
	b.live.Wait()
	if running.Load() || len(gate) != 0 || b.status().Running {
		t.Fatal("shutdown failed to drain worker or launched queued site")
	}
	b.configure(connectGrok, 409)
	b.restart()
	if v := b.status(); len(v.Enabled) > 0 || v.Sources["grok"].State != "paused" || len(v.Sources) != 1 {
		t.Fatal("interrupted login cannot be cleaned up safely")
	}
}

func TestBrowserBindManualWalletAndActiveLoad(t *testing.T) {
	b := testBridge(t)
	main := walletAccount("gemini")
	main.Wallet, main.Email = nil, "person@example.invalid"
	existing := walletAccount("gemini")
	existing.ID, existing.Wallet.Owner = "existing", "官网余额"
	other := main
	other.ID, other.Email = "other", "other@example.invalid"
	ds := walletAccount("deepseek")
	ds.Wallet = nil
	p := Preferences{Accounts: []Account{main, existing, other, ds}}
	body, _ := json.Marshal(p)
	b.call("PUT", "/api/accounts", grokTestOrigin, string(body), 200)
	const start = `{"action":"connect","source":"gemini"}`
	var calls int
	paid := "20"
	read := func(ctx context.Context, source, mode string) ([]byte, error) {
		calls++
		if source != "gemini" {
			t.Error("wrong billing source")
		}
		return []byte(`{"source":"gemini","email":"PERSON@example.invalid","ownerKey":"` + strings.Repeat("d", 64) + `","balances":[{"currency":"USD","paid":` + paid + `}]}`), nil
	}
	b.live.SetBrowserReader(read)
	v := b.waitForSite(start)
	ticket := v.Sources["gemini"].Ticket
	if len(v.Enabled) != 0 || ticket == "" {
		t.Fatal("not awaiting approval")
	}
	b.restart()
	b.live.SetBrowserReader(read)
	if v := b.waitForSite(loadSites); v.Sources["gemini"].State != "expired" || v.Sources["gemini"].Email != "" || v.Sources["gemini"].Ticket != "" || len(v.Enabled) != 0 || calls != 1 {
		t.Fatal("pending account leaked across restart or granted authorization")
	}
	bind := func(id string) string {
		return `{"action":"bind","source":"gemini","ticket":"` + ticket + `","id":"` + id + `"}`
	}
	b.configure(bind(main.ID), 409)
	ticket = b.waitForSite(start).Sources["gemini"].Ticket
	b.configure(bind(ds.ID), 409)
	b.configure(bind(other.ID), 409)
	if !reflect.DeepEqual(readWalletPrefs(t, b.store, 1).Accounts, p.Accounts) {
		t.Fatal("wrong email or provider edited a manual account")
	}
	if !slices.Equal(b.waitForSite(bind(main.ID)).Enabled, []string{"gemini"}) {
		t.Fatal("explicit binding did not opt site in")
	}
	check := func(revision int64, amount float64) {
		t.Helper()
		result := readWalletPrefs(t, b.store, revision)
		w := result.Accounts[0].Wallet
		if w == nil || w.Owner != "官网余额 2" || !w.Synced || *w.Balances[0].Paid != amount {
			t.Fatal("unexpected auto-created wallet")
		}
		result.Accounts[0].Wallet = nil
		if !reflect.DeepEqual(result.Accounts, p.Accounts) {
			t.Fatal("manual fields or unrelated accounts changed")
		}
	}
	check(2, 20)
	b.restart()
	b.live.SetBrowserReader(read)
	b.now = b.now.Add(24*time.Hour - time.Second)
	b.waitForSite(loadSites)
	if calls != 2 {
		t.Fatal("wallet expired before one day")
	}
	b.now = b.now.Add(time.Second)
	paid = "21"
	b.waitForSite(loadSites)
	check(3, 21)
	b.waitForSite(`{"action":"disconnect","source":"gemini"}`)
	check(3, 21)
}

func TestHTTPQuotaLoadRespectsPollIntervals(t *testing.T) {
	b := testBridge(t)
	var calls atomic.Int32
	q := memberSync(t, b.live.ctx, b.store, &b.now, QuotaReader{Source: "agy", Read: func(ctx context.Context) (collect.Quota, error) {
		calls.Add(1)
		return memberFixture("demo", b.now), nil
	}})
	defer q.Wait()
	b.handler = b.store.Handler(grokTestHost, fstest.MapFS{}, func() bool { return false }, q)
	load := func(path string, want bool) {
		t.Helper()
		var response map[string]bool
		raw := b.call("POST", path, grokTestOrigin, "", 200)
		if json.Unmarshal(raw, &response) != nil || !reflect.DeepEqual(response, map[string]bool{"started": want}) {
			t.Fatal("incorrect launch status")
		}
		q.Wait()
	}
	if v := b.status(); v.Available || calls.Load() != 0 {
		t.Fatal("unregistered site reader or unsolicited poll")
	}
	load("/api/load-quotas", true)
	b.now = b.now.Add(61 * time.Second)
	load("/api/load-quotas", false)
	load("/api/refresh-quotas", true)
	b.now = b.now.Add(quotaInterval)
	load("/api/load-quotas", true)
	b.store.UseCacheOnly()
	load("/api/load-quotas", false)
	if calls.Load() != 3 {
		t.Fatal("the load route forced an early poll")
	}
}

func TestBrowserLoadVisibleSectionsOnly(t *testing.T) {
	b := testBridge(t)
	saveMemberFixture(t, b.store, grokPremiumFixture("demo", b.now))
	account := walletAccount("gemini")
	account.Wallet = nil
	prefs, _ := json.Marshal(Preferences{Accounts: []Account{account}})
	b.call("PUT", "/api/accounts", grokTestOrigin, string(prefs), 200)
	var seen []string
	b.live.SetBrowserReader(func(_ context.Context, source, mode string) ([]byte, error) {
		seen = append(seen, source)
		if source == "grok" {
			return []byte(sampleGrok), nil
		}
		return []byte(`{"source":"gemini","email":"demo@example.invalid","ownerKey":"` + strings.Repeat("a", 64) + `","balances":[{"currency":"USD","paid":2,"grant":0}]}`), nil
	})
	b.waitForSite(connectGrok)
	ticket := b.waitForSite(`{"action":"connect","source":"gemini"}`).Sources["gemini"].Ticket
	b.waitForSite(`{"action":"bind","source":"gemini","ticket":"` + ticket + `","id":"gemini"}`)
	b.restart()
	b.live.SetBrowserReader(func(_ context.Context, source, mode string) ([]byte, error) {
		if mode != "refresh" {
			t.Error("passive load opened login")
		}
		seen = append(seen, source)
		return nil, errors.New("offline")
	})
	seen = nil
	b.now = b.now.Add(24 * time.Hour)
	saveMemberFixture(t, b.store, grokPremiumFixture("demo", b.now))
	b.configure(`{"action":"load","section":"bad"}`, 400)
	b.configure(`{"action":"refresh-section"}`, 400)
	b.waitForSite(`{"action":"load","section":"api"}`)
	if !slices.Equal(seen, []string{"gemini"}) {
		t.Fatalf("API opened %v", seen)
	}
	b.waitForSite(`{"action":"load","section":"subscription"}`)
	b.waitForSite(`{"action":"refresh-section","section":"api"}`)
	if !slices.Equal(seen, []string{"gemini", "grok"}) {
		t.Fatalf("wrong section or cooldown %v", seen)
	}
	b.now = b.now.Add(15 * time.Minute)
	b.waitForSite(`{"action":"load","section":"api"}`)
	if !slices.Equal(seen, []string{"gemini", "grok"}) {
		t.Fatal("offline wallet retried automatically on the same day")
	}
	b.waitForSite(`{"action":"refresh-section","section":"api"}`)
	if !slices.Equal(seen, []string{"gemini", "grok", "gemini"}) {
		t.Fatalf("API manual refresh %v", seen)
	}
}

func TestBrowserRefreshRequiresSameSubscription(t *testing.T) {
	b := testBridge(t)
	a, c := grokPremiumFixture("demo", b.now), grokPremiumFixture("another", b.now)
	if err := b.store.saveSnapshots(b.live.ctx, Poll{Source: "cursor", Checked: a.At}, []collect.Quota{a, c}); err != nil {
		t.Fatal(err)
	}
	b.submit(sampleGrok, "ok")
	b.restart()
	b.now = b.now.Add(10 * time.Minute)
	b.live.SetBrowserReader(func(context.Context, string, string) ([]byte, error) {
		return []byte(strings.Replace(sampleGrok, "demo@", "another@", 1)), nil
	})
	if v := b.waitForSite(refreshGrokSite); v.Sources["grok"].State != "paused" || quotaByID(t, b.store, c.ID, b.now).LimitsAt != 0 {
		t.Fatal("a changed login updated another valid account")
	}
	if v := b.waitForSite(connectGrok); v.Sources["grok"].State != "ok" || quotaByID(t, b.store, c.ID, b.now).LimitsAt != b.now.Unix() {
		t.Fatal("confirmed change of login failed")
	}
}

func TestBrowserRefreshRequiresSameWallet(t *testing.T) {
	b := testBridge(t)
	a, c := walletAccount("gemini"), walletAccount("gemini")
	a.Email, c.Email = "demo@example.invalid", "demo@example.invalid"
	c.ID, c.Wallet.Owner = "other", "another"
	a.Wallet.BrowserKey = strings.Repeat("a", 64)
	c.Wallet.BrowserKey = strings.Repeat("b", 64)
	raw, err := b.store.preferencePayload(t.Context(), Preferences{Accounts: []Account{a, c}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.store.db.Exec("UPDATE preferences SET payload=? WHERE id=1", string(raw)); err != nil {
		t.Fatal(err)
	}
	body := `{"source":"gemini","email":"demo@example.invalid","ownerKey":"` + a.Wallet.BrowserKey + `","balances":[{"currency":"USD","paid":2,"grant":0}]}`
	b.submit(body, "ok")
	b.restart()
	b.now = b.now.Add(24 * time.Hour)
	b.live.SetBrowserReader(func(context.Context, string, string) ([]byte, error) {
		return []byte(strings.Replace(body, a.Wallet.BrowserKey, c.Wallet.BrowserKey, 1)), nil
	})
	v := b.waitForSite(loadSites)
	if v.Sources["gemini"].State != "paused" || v.Sources["gemini"].Ticket != "" || !reflect.DeepEqual(readWalletPrefs(t, b.store, 1).Accounts[1], c) {
		t.Fatal("another billing key for the same email was updated")
	}
}

// Exercise the public controls against a reopened store. The website remains
// a fixture so this test cannot confirm any user's real login.
func TestWalletWebsiteReconnectAndDailyRefresh(t *testing.T) {
	b := testBridge(t)
	names := []string{"deepseek", "gemini", "bigmodel"}
	var cards []Account
	for _, name := range names {
		a := walletAccount(name)
		a.Wallet = nil
		cards = append(cards, a)
	}
	raw, _ := json.Marshal(Preferences{Accounts: cards})
	b.call("PUT", "/api/accounts", grokTestOrigin, string(raw), 200)
	results := map[string]string{
		"deepseek": `{"source":"deepseek","email":"d***o@example.invalid","ownerKey":"` + strings.Repeat("c", 64) + `","balances":[{"currency":"CNY","paid":3},{"currency":"USD","paid":0}]}`,
		"gemini":   `{"source":"gemini","email":"test@example.invalid","ownerKey":"` + strings.Repeat("e", 64) + `","balances":[{"currency":"USD","paid":8,"grant":2,"grantUntil":"2099-01-31"}]}`,
		"bigmodel": `{"source":"bigmodel","unbound":true,"ownerKey":"` + strings.Repeat("d", 64) + `","balances":[{"currency":"CNY","total":9,"paid":7,"grant":2,"frozen":0}]}`,
	}
	calls := make(map[string]int)
	reader := func(_ context.Context, source, mode string) ([]byte, error) {
		if results[source] == "" || (calls[source] == 0 && mode != "connect") || (calls[source] > 0 && mode != "refresh") {
			t.Errorf("unexpected website operation %s %s", source, mode)
		}
		calls[source]++
		return []byte(results[source]), nil
	}
	b.live.SetBrowserReader(reader)
	for _, name := range names {
		v := b.waitForSite(`{"action":"connect","source":"` + name + `"}`)
		ticket := v.Sources[name].Ticket
		b.waitForSite(`{"action":"bind","source":"` + name + `","id":"` + name + `","ticket":"` + ticket + `"}`)
	}
	reopen := func() { b.restart(); b.live.SetBrowserReader(reader) }
	reopen()
	b.now = b.now.Add(30 * time.Second)
	for _, name := range names {
		b.refreshOne(name, "")
	}
	b.live.Wait()
	reopen()
	last := b.now.Unix()
	check := func(after time.Duration, count int, at int64) {
		t.Helper()
		b.now = b.now.Add(after)
		b.call("POST", "/api/check-accounts", grokTestOrigin, `{"page":"accounts","section":"api","mode":"auto"}`, 200)
		b.live.Wait()
		p, err := b.store.preferences(b.live.ctx)
		if err != nil || len(p.Accounts) != len(names) {
			t.Fatal("missing cards", err)
		}
		for _, a := range p.Accounts {
			if calls[a.ID] != count || a.Wallet == nil || !a.Wallet.Synced || a.Wallet.At != at || b.status().Sources[a.ID].State != "ok" {
				t.Fatal(a.ID, "wrong count or stale balance", calls[a.ID])
			}
		}
	}
	check(24*time.Hour-time.Second, 2, last)
	check(time.Second, 3, last+86400)
	check(time.Minute, 3, last+86400)
}
