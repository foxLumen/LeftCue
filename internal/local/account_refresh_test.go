package local

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"leftcue/internal/collect"
)

const accountRefreshPath = "/api/refresh-account"

func (b *bridgeFixture) refreshOne(id, want string) {
	b.t.Helper()
	raw := b.call("POST", accountRefreshPath, grokTestOrigin, `{"id":"`+id+`"}`, 200)
	var result struct {
		Started *bool
		Reason  string
	}
	if json.Unmarshal(raw, &result) != nil || result.Started == nil || *result.Started != (want == "") || result.Reason != want {
		b.t.Fatalf("wrong account refresh response, expected reason %q, got %q", want, result.Reason)
	}
}

func (b *bridgeFixture) attachReaders(readers ...QuotaReader) {
	b.t.Helper()
	b.live.Wait()
	live, err := NewQuotaSync(b.live.ctx, b.store, readers)
	if err != nil {
		b.t.Fatal(err)
	}
	live.now = func() time.Time { return b.now }
	b.live = live
	b.handler = b.store.Handler(grokTestHost, fstest.MapFS{}, func() bool { return false }, live)
}

func TestAccountRefreshOnlyRequestedSnapshotAndVerifiedSite(t *testing.T) {
	b := testBridge(t)
	a, c := grokPremiumFixture("demo", b.now), grokPremiumFixture("other", b.now)
	if err := b.store.saveSnapshots(b.live.ctx, Poll{Source: "cursor", Checked: a.At}, []collect.Quota{a, c}); err != nil {
		t.Fatal(err)
	}
	b.submit(sampleGrok, "ok")
	other := quotaByID(t, b.store, c.ID, b.now)
	b.now = b.now.Add(2 * time.Hour)
	var calls []string
	wait := make(chan struct{})
	cursor := QuotaReader{Source: "cursor", ReadAll: func(ctx context.Context) ([]collect.Quota, error) {
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		calls = append(calls, "cursor")
		// A single snapshot represents two distinct client logins.
		return []collect.Quota{c, a}, nil
	}}
	b.attachReaders(cursor, QuotaReader{Source: "agy", Read: func(context.Context) (collect.Quota, error) {
		t.Error("another client was read")
		return collect.Quota{}, nil
	}})
	b.live.SetBrowserReader(func(_ context.Context, source, mode string) ([]byte, error) {
		calls = append(calls, source+"-"+mode)
		return []byte(strings.Replace(sampleGrok, `"used":22`, `"used":42`, 1)), nil
	})
	b.refreshOne(a.ID, "")
	b.refreshOne(a.ID, "busy")
	close(wait)
	b.live.Wait()
	b.refreshOne(a.ID, "cooldown")
	if !slices.Equal(calls, []string{"cursor", "grok-refresh"}) {
		t.Fatalf("reads %v", calls)
	}
	wantOther := other
	wantOther.Stale = true
	if !reflect.DeepEqual(wantOther, quotaByID(t, b.store, c.ID, b.now)) {
		t.Fatal("other active account was changed")
	}
	updated := quotaByID(t, b.store, a.ID, b.now)
	if updated.At != b.now.Unix() || updated.LimitsAt != b.now.Unix() || updated.Limits[0].Left != 58 {
		t.Fatal("website did not follow the client refresh")
	}
	b.now = b.now.Add(11 * time.Minute)
	b.refreshOne(c.ID, "")
	b.live.Wait()
	if !slices.Equal(calls, []string{"cursor", "grok-refresh", "cursor"}) || !reflect.DeepEqual(updated, quotaByID(t, b.store, a.ID, b.now)) {
		t.Fatal("other account triggered the connected website")
	}
	b.restart()
	b.attachReaders(cursor)
	b.refreshOne(c.ID, "cooldown")
	if b.live.Start(true) {
		t.Fatal("section refresh bypassed the per-account cooldown")
	}
}

func TestAccountRefreshRejectsChangedLoginAndKeepsSiblings(t *testing.T) {
	b := testBridge(t)
	a, c := grokPremiumFixture("demo", b.now), grokPremiumFixture("other", b.now)
	if err := b.store.saveSnapshots(b.live.ctx, Poll{Source: "cursor", Checked: a.At}, []collect.Quota{a, c}); err != nil {
		t.Fatal(err)
	}
	b.submit(sampleGrok, "ok")
	other := quotaByID(t, b.store, c.ID, b.now)
	b.now = b.now.Add(11 * time.Minute)
	changed := a
	changed.Email = "changed@example.invalid"
	observations := []collect.Quota{changed, c}
	reader := QuotaReader{Source: "cursor", ReadAll: func(context.Context) ([]collect.Quota, error) { return observations, nil }}
	b.attachReaders(reader)
	b.live.SetBrowserReader(func(context.Context, string, string) ([]byte, error) {
		t.Error("identity mismatch triggered a website")
		return nil, nil
	})
	previous := quotaByID(t, b.store, a.ID, b.now)
	b.refreshOne(a.ID, "")
	b.live.Wait()
	previous.Stale, previous.Failed = true, true
	if !reflect.DeepEqual(previous, quotaByID(t, b.store, a.ID, b.now)) || !reflect.DeepEqual(other, quotaByID(t, b.store, c.ID, b.now)) {
		t.Fatal("changed login replaced account data or marked its sibling as failed")
	}
	b.restart()
	b.attachReaders(reader)
	b.now = b.now.Add(59 * time.Second)
	b.refreshOne(a.ID, "cooldown")
	b.now = b.now.Add(20 * time.Minute)
	observations = []collect.Quota{c}
	b.refreshOne(a.ID, "")
	b.live.Wait()
	if !reflect.DeepEqual(previous, quotaByID(t, b.store, a.ID, b.now)) {
		t.Fatal("missing login replaced the last good snapshot")
	}
	b.now = b.now.Add(time.Hour)
	observations = []collect.Quota{a, c}
	if !b.live.Start(false) {
		t.Fatal("source refresh blocked after backoff")
	}
	b.live.Wait()
	if recovered := quotaByID(t, b.store, a.ID, b.now); recovered.Failed || recovered.Stale {
		t.Fatal("successful full refresh did not clear failure")
	}
}

func TestAccountRefreshOnlyLinkedWallet(t *testing.T) {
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
	calls := 0
	b.live.SetBrowserReader(func(_ context.Context, source, mode string) ([]byte, error) {
		if source != "gemini" || mode != "refresh" {
			t.Error("unrelated or interactive website access")
		}
		calls++
		return []byte(strings.Replace(body, `"paid":2`, `"paid":1`, 1)), nil
	})
	b.refreshOne(a.ID, "cooldown")
	b.now = b.now.Add(10 * time.Minute)
	b.refreshOne(c.ID, "unavailable")
	b.refreshOne(a.ID, "")
	b.live.Wait()
	p := readWalletPrefs(t, b.store, 2)
	if calls != 1 || *p.Accounts[0].Wallet.Balances[0].Paid != 1 || !reflect.DeepEqual(p.Accounts[1], c) {
		t.Fatal("wrong wallet affected")
	}
	b.store.UseCacheOnly()
	b.now = b.now.Add(time.Hour)
	b.refreshOne(a.ID, "unavailable")
}

func TestAccountRefreshControlBoundary(t *testing.T) {
	b := testBridge(t)
	for _, invalid := range []string{`{}`, `{"id":null}`, `{"ID":"x"}`, `{"id":"a","id":"b"}`, `{"id":"a","email":"other@example.invalid"}`, `{"id":"../a"}`, `{"id":"x"}{}`} {
		b.call("POST", accountRefreshPath, grokTestOrigin, invalid, 400)
	}
	b.call("POST", accountRefreshPath, grokTestOrigin, `{}`, 415, func(r *http.Request) { r.Header.Del("Content-Type") })
	b.call("POST", accountRefreshPath, testChromeOrigin, `{}`, 403)
	b.refreshOne("not-found", "unavailable")
	old, current := memberFixture("old", b.now), memberFixture("current", b.now)
	saveMemberFixture(t, b.store, old)
	saveMemberFixture(t, b.store, current)
	b.refreshOne(old.ID, "unavailable")
	b.refreshOne("agy-current", "unavailable")
}

func TestSubscriptionLoadUsesLocalCalendar(t *testing.T) {
	b := testBridge(t)
	site := b.live.browser
	yesterday := time.Date(2031, 1, 15, 23, 59, 0, 0, time.Local)
	today := yesterday.Add(2 * time.Minute)
	for _, source := range []string{"chatgpt", "play", "grok", "gemini", "bigmodel", "deepseek"} {
		daily := source == "chatgpt" || source == "play"
		site.links[source] = browserLink{synced: yesterday.Unix(), identity: "verified"}
		site.sources[source] = browserStatus{At: yesterday.Unix(), State: "ok"}
		if site.due(source, today.Unix(), false) != daily {
			t.Errorf("%s ignored subscription calendar or wallet TTL", source)
		}
		if site.due(source, yesterday.Unix()+29, true) || !site.due(source, yesterday.Unix()+30, true) {
			t.Fatal("manual cooldown bypassed")
		}
		site.links[source] = browserLink{synced: today.Unix(), identity: "verified"}
		site.sources[source] = browserStatus{At: today.Unix(), State: "ok"}
		if site.due(source, today.Add(12*time.Hour).Unix(), false) != (source == "grok") {
			t.Errorf("unexpected same-day read of %s", source)
		}
	}
}

func TestAccountRefreshOnlyUsesFreshVerifiedSubscription(t *testing.T) {
	b := testBridge(t)
	q := grokPremiumFixture("demo", b.now)
	saveMemberFixture(t, b.store, q)
	b.submit(sampleGrok, "ok")
	var calls int
	b.live.SetBrowserReader(func(_ context.Context, site, mode string) ([]byte, error) {
		calls++
		if site != "grok" || mode != "refresh" {
			t.Error("unexpected interactive or unrelated website")
		}
		return []byte(sampleGrok), nil
	})
	b.refreshOne(q.ID, "cooldown")
	b.now = b.now.Add(10 * time.Minute)
	b.refreshOne(q.ID, "")
	b.live.Wait()
	b.now = b.now.Add(30 * time.Minute)
	b.refreshOne(q.ID, "unavailable")
	if calls != 1 {
		t.Fatal("website refreshed with stale client identity")
	}
}

func TestIndependentAccountReads(t *testing.T) {
	b := testBridge(t)
	a, c := grokPremiumFixture("demo", b.now), grokPremiumFixture("other", b.now)
	if err := b.store.saveSnapshots(b.live.ctx, Poll{Source: "cursor", Checked: a.At}, []collect.Quota{a, c}); err != nil {
		t.Fatal(err)
	}
	b.now = b.now.Add(time.Hour)
	started, release := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	var calls atomic.Int32
	b.attachReaders(QuotaReader{Source: "cursor", ReadAll: func(ctx context.Context) ([]collect.Quota, error) {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return []collect.Quota{a, c}, nil
	}})
	b.refreshOne(a.ID, "")
	<-started
	b.refreshOne(a.ID, "busy")
	b.refreshOne(c.ID, "")
	until := time.Now().Add(3 * time.Second)
	for !slices.Equal(b.live.Status().Refreshing, []string{a.ID}) && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if !b.live.Status().Running || quotaByID(t, b.store, c.ID, b.now).At != b.now.Unix() || quotaByID(t, b.store, a.ID, b.now).At == b.now.Unix() {
		t.Fatal("second account could not finish independently")
	}
	b.refreshOne(c.ID, "cooldown")
	close(release)
	b.live.Wait()
	if b.live.Status().Running || len(b.live.Status().Refreshing) != 0 || calls.Load() != 2 {
		t.Fatal("incorrect completion or duplicate read")
	}
	b.now = b.now.Add(time.Minute)
	b.refreshOne(a.ID, "")
	b.live.Wait()
	b.refreshOne(c.ID, "")
	b.live.Wait()
	if calls.Load() != 4 {
		t.Fatal("one account consumed the other account's cooldown")
	}
}

func TestGrokCanRefreshAndAuthorizeWhileChatGPTRuns(t *testing.T) {
	b := testBridge(t)
	grok := grokPremiumFixture("demo", b.now)
	chat := collect.Quota{ID: "codex-" + collect.Hash("chat"), Source: "codex", Provider: "ChatGPT", Tier: "pro", At: b.now.Unix() - 60}
	saveMemberFixture(t, b.store, chat)
	saveMemberFixture(t, b.store, grok)
	block := make(chan struct{})
	started := make(chan struct{})
	defer close(block)
	var silent, interactive atomic.Int32
	b.attachReaders(QuotaReader{Source: "codex", Read: func(ctx context.Context) (collect.Quota, error) {
		close(started)
		select {
		case <-block:
			return chat, nil
		case <-ctx.Done():
			return collect.Quota{}, ctx.Err()
		}
	}}, QuotaReader{Source: "cursor", ReadAll: func(context.Context) ([]collect.Quota, error) { return []collect.Quota{grok}, nil },
		CursorWeekly: func(context.Context, collect.Quota) (collect.Limit, error) {
			silent.Add(1)
			return collect.Limit{}, nil
		},
		CursorAuthorize: func(context.Context, collect.Quota) (collect.Limit, error) {
			interactive.Add(1)
			return cursorAPIFixture(b.now.Add(time.Hour), 50), nil
		},
	})
	b.refreshOne(chat.ID, "")
	<-started
	b.refreshOne(grok.ID, "")
	waitForGrok := func() {
		t.Helper()
		until := time.Now().Add(3 * time.Second)
		for !slices.Equal(b.live.Status().Refreshing, []string{chat.ID}) {
			if time.Now().After(until) {
				t.Fatal("Grok waited on ChatGPT")
			}
			time.Sleep(time.Millisecond)
		}
	}
	waitForGrok()
	if silent.Load() != 1 || interactive.Load() != 0 || b.live.Status().Sources[1].AuthorizeID != grok.ID || quotaByID(t, b.store, grok.ID, b.now).LimitsAt != 0 {
		t.Fatal("profile-only check did not preserve the missing weekly reading")
	}
	b.refreshOne(chat.ID, "busy")
	b.refreshOne(grok.ID, "cooldown")
	if reason, err := b.live.startAccount(b.live.ctx, grok.ID, true); reason != "" || err != nil {
		t.Fatalf("explicit follow-up blocked: %q %v", reason, err)
	}
	waitForGrok()
	if interactive.Load() != 1 || b.live.Status().Sources[1].AuthorizeID != "" || quotaByID(t, b.store, grok.ID, b.now).LimitsAt != b.now.Unix() {
		t.Fatal("explicit lookup did not complete independently")
	}
	if reason, _ := b.live.startAccount(b.live.ctx, grok.ID, true); reason != "cooldown" {
		t.Fatalf("duplicate prompt not suppressed: %q", reason)
	}
}

func TestAccountLogIsScopedToEachVerifiedLogin(t *testing.T) {
	b := testBridge(t)
	a, c := grokPremiumFixture("first", b.now), grokPremiumFixture("second", b.now)
	if err := b.store.saveSnapshots(b.live.ctx, Poll{Source: "cursor", Checked: a.At}, []collect.Quota{a, c}); err != nil {
		t.Fatal(err)
	}
	now := b.now.Unix()
	if err := b.store.saveAccountPoll(b.live.ctx, Poll{Source: "cursor", Checked: now, Failures: 1}, a, nil, nil); err != nil {
		t.Fatal(err)
	}
	manual := walletAccount("gemini")
	view := browserView{links: map[string]browserLink{"grok": {identity: collect.Hash("grok", c.ID, strings.ToLower(c.Email))}}, Sources: map[string]browserStatus{"grok": {State: "running", At: now}}}
	status := b.live.Status()
	if err := b.store.accountChecks(b.live.ctx, &status, view, []collect.Quota{a, c}, Preferences{Accounts: []Account{manual}}, now); err != nil {
		t.Fatal(err)
	}
	if len(status.Sites) != 1 || status.Sites["grok"] != c.ID || status.Checks[a.ID] != now || status.Checks[c.ID] != c.At || status.Checks[manual.ID] != 0 || !slices.Equal(status.Refreshing, []string{c.ID}) {
		t.Fatal("attempt credited to wrong login or to manual import")
	}
}

func TestAccountAliasIsOptional(t *testing.T) {
	p := Preferences{Accounts: []Account{
		{ID: "sub", Provider: "ChatGPT", Type: "subscription"},
		{ID: "wallet", Provider: "DeepSeek", Type: "api", Currency: "CNY"},
	}}
	if !p.valid() {
		t.Fatal("empty aliases should be valid")
	}
	p.Accounts[1].Alias = "line\nbreak"
	if p.valid() {
		t.Fatal("malformed alias should still be rejected")
	}
}

// Exercise the JSON consumed by the account page, including the distinction
// between a real poll, a displayed observation and the automatic deadline.
func (b *bridgeFixture) manualDeadlines() map[string]int64 {
	b.t.Helper()
	var body struct {
		Sync struct {
			ManualReadyAt map[string]int64 `json:"manualReadyAt"`
		}
	}
	if err := json.Unmarshal(b.call("GET", "/api/quotas", grokTestOrigin, "", 200), &body); err != nil {
		b.t.Fatal(err)
	}
	return body.Sync.ManualReadyAt
}

func TestManualReadyAtPerLoginAndSharedReader(t *testing.T) {
	b := testBridge(t)
	now := b.now.Unix()
	a, c := grokPremiumFixture("demo", b.now), grokPremiumFixture("other", b.now)
	if err := b.store.saveSnapshots(b.live.ctx, Poll{Source: "cursor", Checked: now - 60, Next: now + 240}, []collect.Quota{a, c}); err != nil {
		t.Fatal(err)
	}
	if err := b.store.saveAccountPoll(b.live.ctx, Poll{Source: "cursor", Checked: now - 2, Next: now + 118, Failures: 2}, a, nil, nil); err != nil {
		t.Fatal(err)
	}
	reader := QuotaReader{Source: "cursor", ReadAll: func(context.Context) ([]collect.Quota, error) { panic("status ran a client") }}
	b.attachReaders(reader)
	if got := b.manualDeadlines(); len(got) != 2 || got[a.ID] != now+118 || got[c.ID] != now-30 {
		t.Fatal("shared login or automatic deadline leaked across cards", got)
	}
	b.refreshOne(a.ID, "cooldown")
	b.restart()
	b.attachReaders(reader)
	if got := b.manualDeadlines(); got[a.ID] != now+118 || got[c.ID] != now-30 {
		t.Fatal("per-account backoff lost at restart", got)
	}
	b.attachReaders(QuotaReader{Source: "cursor", Read: func(context.Context) (collect.Quota, error) { panic("status ran a client") }})
	if got := b.manualDeadlines(); got[a.ID] != now+118 || got[c.ID] != now+118 {
		t.Fatal("single-session reader must honor the shared retry deadline", got)
	}
	b.refreshOne(c.ID, "cooldown")
	b.store.UseCacheOnly()
	if len(b.manualDeadlines()) != 0 {
		t.Fatal("cache-only mode cannot refresh")
	}
}

func TestManualReadyAtPassiveObservation(t *testing.T) {
	b := testBridge(t)
	q := verifiedGoogle(b.now.Add(-time.Minute), "demo")
	saveMemberFixture(t, b.store, q)
	b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: bTestNoSession(t)})
	b.live.ApplyAgyStatus(observedGoogle(b.now, "demo"))
	if row := quotaByID(t, b.store, q.ID, b.now); row.At != b.now.Unix() || row.LimitsSource != "agy-passive" {
		t.Fatal("fixture lacks a fresh passive observation")
	}
	if got := b.manualDeadlines(); got[q.ID] != q.At+30 {
		t.Fatal("passive update restarted manual cooldown", got)
	}
	b.refreshOne(q.ID, "recent")
}

func TestManualReadyAtIndependentWebsite(t *testing.T) {
	b := testBridge(t)
	now := b.now.Unix()
	q := grokPremiumFixture("demo", b.now)
	if err := b.store.saveSnapshots(b.live.ctx, Poll{Source: "cursor", Checked: now - 5, Next: now + 295}, []collect.Quota{q}); err != nil {
		t.Fatal(err)
	}
	b.attachReaders(QuotaReader{Source: "cursor", ReadAll: func(context.Context) ([]collect.Quota, error) { panic("client read") }})
	b.live.SetBrowserReader(func(context.Context, string, string) ([]byte, error) { panic("site visit") })
	bridge := b.live.browser
	bridge.sources["grok"] = browserStatus{State: "ok", At: now - 20}
	bridge.links["grok"] = browserLink{synced: now - 20, identity: collect.Hash("grok", q.ID, q.Email)}
	if got := b.manualDeadlines(); got[q.ID] != now+10 {
		t.Fatal("eligible site should recover before the client", got)
	}
	b.refreshOne(q.ID, "cooldown")
	bridge.sources["grok"] = browserStatus{State: "skipped", At: now - 2}
	if got := b.manualDeadlines(); got[q.ID] != now+25 {
		t.Fatal("site backoff postponed a valid client", got)
	}
	bridge.sources["grok"] = browserStatus{State: "ok", At: now - 60}
	bridge.links["grok"] = browserLink{synced: now - 60, identity: collect.Hash("grok", q.ID, "other@example.invalid")}
	if got := b.manualDeadlines(); got[q.ID] != now+25 {
		t.Fatal("different site login shortened the deadline", got)
	}
	bridge.links["grok"] = browserLink{synced: now - 60, identity: collect.Hash("grok", q.ID, q.Email)}
	b.now = b.now.Add(31 * time.Minute)
	if got := b.manualDeadlines(); got[q.ID] != now+25 {
		t.Fatal("stale login allowed an independent visit", got)
	}
}

func TestManualReadyAtWebsiteOnly(t *testing.T) {
	b := testBridge(t)
	now := b.now.Unix()
	q := collect.Quota{ID: "codex-" + collect.Hash("test"), Source: "codex", Provider: "ChatGPT", Tier: "pro", At: now, Email: "test@example.invalid"}
	saveMemberFixture(t, b.store, q)
	bridge := b.live.browser
	bridge.sources["chatgpt"] = browserStatus{State: "skipped", At: now - 5}
	bridge.links["chatgpt"] = browserLink{synced: now - 300, identity: collect.Hash("chatgpt", q.ID, q.Email), failures: 3}
	if got := b.manualDeadlines(); got[q.ID] != now+235 {
		t.Fatal("website-only retry missing", got)
	}
	q.Renewal, q.Until = "auto", now+3600
	saveMemberFixture(t, b.store, q)
	if got := b.manualDeadlines(); len(got) != 0 {
		t.Fatal("locally covered website created a false cooldown", got)
	}
}

func TestManualReadyAtWalletPriorityAndIdentity(t *testing.T) {
	b := testBridge(t)
	now := b.now.Unix()
	a, c := walletAccount("deepseek"), walletAccount("deepseek")
	a.Wallet.BrowserKey, c.Wallet.BrowserKey = strings.Repeat("a", 64), strings.Repeat("b", 64)
	c.ID, c.Wallet.Owner = "other", "other"
	raw, err := b.store.preferencePayload(t.Context(), Preferences{Accounts: []Account{a, c}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.store.db.Exec("UPDATE preferences SET payload=? WHERE id=1", string(raw)); err != nil {
		t.Fatal(err)
	}
	b.live.SetDeepSeekReader(noPiPrompt, func(context.Context, []byte) ([]WalletBalance, error) { panic("balance lookup") })
	bridge := b.live.browser
	bridge.links["deepseek"] = browserLink{synced: now - 120, identity: collect.Hash("deepseek", a.Wallet.BrowserKey), failures: 2}
	bridge.sources["deepseek"] = browserStatus{State: "skipped", At: now - 1}
	b.live.direct.grants[a.ID] = directLogin{owner: walletOwner(a), ref: "fixture", checked: now - 3}
	if got := b.manualDeadlines(); len(got) != 1 || got[a.ID] != now+27 {
		t.Fatal("direct wallet did not win", got)
	}
	b.refreshOne(a.ID, "cooldown")
	b.live.direct.grants[a.ID] = directLogin{owner: walletOwner(a), failures: 1, checked: now}
	if got := b.manualDeadlines(); len(got) != 1 || got[a.ID] != now+119 {
		t.Fatal("wallet fallback ignored site identity or retry deadline", got)
	}
	bridge.sources["deepseek"] = browserStatus{State: "paused", At: now}
	if got := b.manualDeadlines(); len(got) != 0 {
		t.Fatal("paused website or inactive grant supplied a deadline", got)
	}
}
