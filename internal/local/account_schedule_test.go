package local

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"leftcue/internal/collect"
)

func TestBoundLocalCoverage(t *testing.T) {
	b := testBridge(t)
	ctx := b.live.ctx
	a := grokPremiumFixture("demo", b.now)
	saveMemberFixture(t, b.store, a)
	b.submit(sampleGrok, "ok")
	site := b.live.browser
	site.links["grok"] = browserLink{identity: collect.Hash("grok", a.ID, strings.ToLower(a.Email)), synced: b.now.Unix() - 900}
	if !site.localCovers(ctx, "grok", b.now.Unix()+299, 300, false) || site.localCovers(ctx, "grok", b.now.Unix()+300, 300, false) {
		t.Fatal("client login time was substituted for the Grok reading")
	}
	site.links["grok"] = browserLink{identity: "someone-else", synced: b.now.Unix() - 900}
	if !site.localCovers(ctx, "grok", b.now.Unix()+300, 300, true) || !site.localCovers(ctx, "deepseek", b.now.Unix(), 300, false) {
		t.Fatal("absent binding must not open a website")
	}
}
func TestAccountPlanHTTP(t *testing.T) {
	b := testBridge(t)
	a := grokPremiumFixture("demo", b.now)
	var calls []string
	b.attachReaders(QuotaReader{Source: "cursor", Read: func(context.Context) (collect.Quota, error) {
		calls = append(calls, "client")
		return a, nil
	}})
	b.live.SetBrowserReader(func(_ context.Context, site, mode string) ([]byte, error) {
		calls = append(calls, site)
		return []byte(sampleGrok), nil
	})
	const path = "/api/check-accounts"
	const check = `{"page":"accounts","section":"both","mode":"auto"}`
	b.call("POST", path, grokTestOrigin, strings.Replace(check, "both", "hidden", 1), 400)
	run := func(delta int, body string, want ...string) {
		t.Helper()
		b.now = b.now.Add(time.Duration(delta) * time.Second)
		calls = nil
		var result struct{ Next int }
		if json.Unmarshal(b.call("POST", path, grokTestOrigin, body, 200), &result) != nil || result.Next < 1 || result.Next > 900 {
			t.Fatal(result)
		}
		b.live.Wait()
		if !slices.Equal(calls, want) {
			t.Fatalf("after %ds %s got %v want %v", delta, body, calls, want)
		}
	}
	run(0, check, "client")
	b.waitForSite(connectGrok)
	run(0, check)
	run(299, check)
	run(1, check, "client", "grok")
	usage := strings.Replace(check, "accounts", "usage", 1)
	run(300, usage)
	run(599, usage)
	run(1, usage, "client", "grok")
	run(300, strings.Replace(check, "both", "api", 1))
	run(0, check, "client", "grok")
	manual := strings.Replace(check, "auto", "manual", 1)
	run(29, manual)
	run(1, manual, "client", "grok")
}

func TestActiveAndResetSchedule(t *testing.T) {
	b := testBridge(t)
	calls := 0
	a := testSnapshot("sched")
	a.Limits[0].Reset = b.now.Unix() + 65
	b.attachReaders(QuotaReader{Source: "codex", Read: func(context.Context) (collect.Quota, error) {
		calls++
		return a, nil
	}})
	for _, step := range []struct {
		after, want int
		source      string
	}{
		{0, 0, ""}, {0, 0, "cursor"}, {0, 1, "codex"}, {74, 1, "codex"}, {1, 2, "codex"}, {30, 2, "codex"}, {269, 2, "codex"}, {1, 3, "codex"},
	} {
		b.now = b.now.Add(time.Duration(step.after) * time.Second)
		v := b.live.schedule(demand{active: map[string]bool{step.source: true}, section: "both"})
		b.live.Wait()
		if calls != step.want || step.after == 74 && v.Next != 1 {
			t.Fatal(step, calls, v)
		}
	}
}

func TestWatchActivityWithoutReadersStaysIdle(t *testing.T) {
	b := testBridge(t)
	b.live.WatchActivity()
	d := demand{page: "accounts", section: "subscription"}
	if v := b.live.schedule(d); v.Running || v.Next != 300 {
		t.Fatalf("unexpected work without a bound source: %+v", v)
	}
}

func TestConcurrentAccountDemandCoalesces(t *testing.T) {
	b := testBridge(t)
	calls := 0
	gate := make(chan struct{})
	a := grokPremiumFixture("demo", b.now)
	b.attachReaders(QuotaReader{Source: "cursor", Read: func(ctx context.Context) (collect.Quota, error) {
		select {
		case <-gate:
		case <-ctx.Done():
			return collect.Quota{}, ctx.Err()
		}
		calls++
		return a, nil
	}})
	for i := 0; i < 10; i++ {
		if !b.live.schedule(demand{page: "accounts", section: "both", manual: i%2 == 1}).Running {
			t.Fatal("missing single flight")
		}
	}
	close(gate)
	b.live.Wait()
	if calls != 1 || len(quotaByID(t, b.store, a.ID, b.now).Limits) != 0 {
		t.Fatal("concurrent checks should store a single profile-only snapshot", calls)
	}
}

func TestResetRequiresOwnBoundAccount(t *testing.T) {
	b := testBridge(t)
	a := grokPremiumFixture("demo", b.now)
	c := grokPremiumFixture("other", b.now)
	if err := b.store.saveSnapshots(b.live.ctx, Poll{Source: "cursor", Checked: a.At}, []collect.Quota{a, c}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	b.live.SetBrowserReader(func(ctx context.Context, site, mode string) ([]byte, error) {
		calls++
		return []byte(sampleGrok), nil
	})
	b.waitForSite(connectGrok)
	set := func(q collect.Quota, delta int64) {
		end := b.now.Unix() + delta
		if err := b.store.setGrokLimits(b.live.ctx, q.Email, []collect.Limit{{Name: "每周共享", Left: 2, Reset: end, ResetAtMs: end*1000 + 500}}, b.now); err != nil {
			t.Fatal(err)
		}
	}
	set(c, 35)
	set(a, 90)
	for _, step := range []struct{ after, want int }{{46, 1}, {54, 1}, {1, 2}, {40, 2}} {
		b.now = b.now.Add(time.Duration(step.after) * time.Second)
		b.live.schedule(demand{page: "accounts", section: "subscription"})
		b.live.Wait()
		if calls != step.want {
			t.Fatal(step, calls)
		}
	}
}

func TestWalletWebsiteDailyAcrossPages(t *testing.T) {
	b := testBridge(t)
	a := walletAccount("gemini")
	a.Wallet = nil
	data, _ := json.Marshal(Preferences{Accounts: []Account{a}})
	b.call("PUT", "/api/accounts", grokTestOrigin, string(data), 200)
	calls := 0
	b.live.SetBrowserReader(func(_ context.Context, site, mode string) ([]byte, error) {
		if site != "gemini" {
			t.Error(site)
		}
		calls++
		return []byte(`{"source":"gemini","email":"sample@example.invalid","ownerKey":"` + strings.Repeat("d", 64) + `","balances":[{"currency":"USD","paid":11,"grant":0}]}`), nil
	})
	ticket := b.waitForSite(`{"action":"connect","source":"gemini"}`).Sources["gemini"].Ticket
	b.waitForSite(`{"action":"bind","source":"gemini","ticket":"` + ticket + `","id":"gemini"}`)
	usage := demand{page: "usage", section: "both"}
	account := demand{page: "accounts", section: "api"}
	check := func(after, n int, d demand) {
		t.Helper()
		b.now = b.now.Add(time.Duration(after) * time.Second)
		b.live.schedule(d)
		b.live.Wait()
		if calls != n {
			t.Fatal(d, after, calls, n)
		}
	}
	check(900, 1, usage)
	check(300, 1, account)
	active := demand{active: map[string]bool{"gemini": true}}
	check(86400-1201, 1, active)
	check(1, 1, demand{page: "accounts", section: "subscription"})
	check(0, 1, demand{active: map[string]bool{"deepseek": true}})
	check(0, 2, active)
	b.refreshOne("gemini", "cooldown")
	check(30, 3, demand{page: "accounts", section: "api", manual: true})
	check(86399, 3, account)
	check(1, 4, usage)
	b.now = b.now.Add(30 * time.Second)
	b.refreshOne("gemini", "")
	b.live.Wait()
	check(86399, 5, active)
	check(1, 6, account)
	b.store.UseCacheOnly()
	check(86400, 6, usage)
}

func TestNewLimitsShortenWake(t *testing.T) {
	b := testBridge(t)
	a := testSnapshot("observed")
	a.Limits[0].Reset = b.now.Unix() + 25
	calls := 0
	b.attachReaders(QuotaReader{Source: "codex", Read: func(context.Context) (collect.Quota, error) { calls++; return a, nil }})
	d := demand{active: map[string]bool{"codex": true}, section: "both"}
	if plan := b.live.schedule(d); !plan.Running || plan.Next > 30 {
		t.Fatal(plan)
	}
	b.live.Wait()
	var current struct{ ResetIn int64 }
	if json.Unmarshal(b.call("GET", "/api/quotas", grokTestOrigin, "", 200), &current) != nil || current.ResetIn != 35 {
		t.Fatal(current)
	}
	b.now = b.now.Add(5 * time.Second)
	if got := b.live.schedule(d); got.Running || got.Next != 30 {
		t.Fatal(got)
	}
	b.now = b.now.Add(30 * time.Second)
	b.live.schedule(d)
	b.live.Wait()
	if calls != 2 || json.Unmarshal(b.call("GET", "/api/quotas", grokTestOrigin, "", 200), &current) != nil || current.ResetIn != 0 {
		t.Fatal(calls, current)
	}
}

func TestQueueRechecksWalletAgeBeforeVisiting(t *testing.T) {
	b := testBridge(t)
	a := walletAccount("gemini")
	a.Email = "demo@example.invalid"
	a.Wallet.BrowserKey = strings.Repeat("d", 64)
	save := func(revision int64) {
		raw, err := b.store.preferencePayload(t.Context(), Preferences{Revision: revision, Accounts: []Account{a}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = b.store.db.Exec("UPDATE preferences SET payload=? WHERE id=1", string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	save(0)
	b.submit(`{"source":"gemini","email":"demo@example.invalid","ownerKey":"`+a.Wallet.BrowserKey+`","balances":[{"currency":"USD","paid":2,"grant":0}]}`, "ok")
	b.now = b.now.Add(25 * time.Hour)
	gate, started := make(chan struct{}), make(chan struct{})
	b.live.SetBrowserReader(func(ctx context.Context, site, mode string) ([]byte, error) {
		if site != "grok" || mode != "connect" {
			t.Error("fresh local wallet ignored")
			return nil, nil
		}
		close(started)
		select {
		case <-gate:
		case <-ctx.Done():
		}
		return nil, nil
	})
	b.configure(connectGrok, 200)
	<-started
	b.live.schedule(demand{page: "usage", section: "api"})
	br := b.live.browser
	br.mu.Lock()
	queued := len(br.queue) == 2 && br.queue[1].source == "gemini"
	br.mu.Unlock()
	// A more recent local report supersedes the queued daily visit.
	a.Wallet.At = b.now.Add(-7 * time.Hour).Unix()
	save(1)
	close(gate)
	b.live.Wait()
	if !queued || b.status().Sources["gemini"].State != "ok" {
		t.Fatal("stale queued job replaced the report")
	}
}
