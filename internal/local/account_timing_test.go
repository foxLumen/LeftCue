package local

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"leftcue/internal/collect"
)

func awaitAccountResult(t *testing.T, q *QuotaSync, done func(QuotaStatus) bool) {
	t.Helper()
	for until := time.Now().Add(2 * time.Second); time.Now().Before(until); {
		if done(q.Status()) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("independent account remained blocked")
}

func awaitAccountStart(t *testing.T, started <-chan struct{}) {
	t.Helper()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("account read never started")
	}
}

func TestAccountBatchPublishesFastResults(t *testing.T) {
	b := deepSeekFixture(t)
	slow, fast := testSnapshot("slow"), grokPremiumFixture("fast", b.now)
	started, release := make(chan struct{}), make(chan struct{})
	var clients, wallets atomic.Int32
	b.attachReaders(QuotaReader{Source: "codex", Read: func(ctx context.Context) (collect.Quota, error) {
		if clients.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return collect.Quota{}, ctx.Err()
			}
		}
		return slow, nil
	}}, QuotaReader{Source: "cursor", Read: func(context.Context) (collect.Quota, error) { return fast, nil }})
	b.live.SetDeepSeekReader(noPiPrompt, func(context.Context, []byte) ([]WalletBalance, error) {
		wallets.Add(1)
		return demoBalances(), nil
	})
	card := mustPiPrefs(t, b).Accounts[0]
	b.live.direct.grants[card.ID] = directLogin{owner: walletOwner(card), key: []byte("fixture")}
	d := demand{page: "accounts", section: "both"}
	start := b.now.Unix()
	b.live.schedule(d)
	awaitAccountStart(t, started)
	awaitAccountResult(t, b.live, func(s QuotaStatus) bool {
		return s.Running && len(s.batch) == 1 && s.batch["client:codex"]
	})
	if quotaByID(t, b.store, fast.ID, b.now).At != start || b.live.Status().Direct[card.ID].Next != start+30 {
		t.Fatal("completed account not visible while another reader is running")
	}
	b.live.schedule(d)
	b.refreshOne(card.ID, "cooldown")
	b.now = b.now.Add(9 * time.Second)
	close(release)
	b.live.Wait()
	if plan := b.live.schedule(d); plan.Running || plan.Next != 291 || clients.Load() != 1 || wallets.Load() != 1 {
		t.Fatal("duplicate work or fast deadline reset by slow completion", plan)
	}
}

func TestAccountBatchWalletClocksAndRetry(t *testing.T) {
	b := deepSeekFixture(t)
	started, release := make(chan struct{}), make(chan struct{})
	var slow, fast atomic.Int32
	b.live.SetDeepSeekReader(noPiPrompt, func(ctx context.Context, key []byte) ([]WalletBalance, error) {
		if string(key) == "a" {
			if slow.Add(1) == 1 {
				close(started)
				select {
				case <-release:
					return nil, errBalanceTimeout
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
		} else {
			fast.Add(1)
		}
		return demoBalances(), nil
	})
	start := b.now.Unix()
	for _, a := range mustPiPrefs(t, b).Accounts {
		b.live.direct.grants[a.ID] = directLogin{owner: walletOwner(a), key: []byte(a.ID), checked: start - 299}
	}
	d := demand{page: "accounts", section: "api"}
	b.live.schedule(demand{page: "accounts", section: "api", manual: true})
	awaitAccountStart(t, started)
	awaitAccountResult(t, b.live, func(s QuotaStatus) bool {
		return s.Direct["b"].checked == start && !s.batch["wallet:b"]
	})
	b.now = b.now.Add(8 * time.Second)
	b.live.schedule(d)
	b.refreshOne("a", "busy")
	close(release)
	b.live.Wait()
	state := b.live.Status().Direct
	if !state["a"].Failed || state["a"].Next != start+68 || state["b"].Next != start+30 {
		t.Fatal("incorrect per-card clock or failure backoff")
	}
	b.now = b.now.Add(59 * time.Second)
	if plan := b.live.schedule(d); plan.Running || plan.Next != 1 {
		t.Fatal("retry before completion-based deadline", plan)
	}
	b.now = b.now.Add(time.Second)
	b.live.schedule(d)
	b.live.Wait()
	if slow.Load() != 2 || fast.Load() != 1 || b.live.Status().Direct["a"].Failed {
		t.Fatal("retry refreshed an unrelated account or failed to recover")
	}
}

func TestAccountSingleRefreshDoesNotDelaySibling(t *testing.T) {
	b := testBridge(t)
	one, two := grokPremiumFixture("one", b.now), grokPremiumFixture("two", b.now)
	one.At, two.At = b.now.Unix()-299, b.now.Unix()-299
	if err := b.store.saveSnapshots(t.Context(), Poll{Source: "cursor", Checked: one.At}, []collect.Quota{one, two}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	b.attachReaders(QuotaReader{Source: "cursor", ReadAll: func(ctx context.Context) ([]collect.Quota, error) {
		calls++
		return []collect.Quota{one, two}, nil
	}})
	b.refreshOne(one.ID, "")
	b.live.Wait()
	d := demand{page: "accounts", section: "subscription"}
	if plan := b.live.schedule(d); plan.Running || plan.Next != 1 {
		t.Fatal("single-card check delayed the other login", plan)
	}
	b.now = b.now.Add(time.Second)
	b.live.schedule(d)
	b.live.Wait()
	if calls != 2 || quotaByID(t, b.store, one.ID, b.now).At != b.now.Unix()-1 || quotaByID(t, b.store, two.ID, b.now).At != b.now.Unix() {
		t.Fatal("automatic plan refreshed the wrong login")
	}
	if plan := b.live.schedule(d); plan.Running || plan.Next != 299 {
		t.Fatal("next check should follow the first completion", plan)
	}
}

func TestAccountBatchDuringTarget(t *testing.T) {
	b := deepSeekFixture(t)
	started, release := make(chan struct{}), make(chan struct{})
	var slow, fast atomic.Int32
	b.live.SetDeepSeekReader(noPiPrompt, func(ctx context.Context, key []byte) ([]WalletBalance, error) {
		if string(key) == "a" {
			if slow.Add(1) == 1 {
				close(started)
				select {
				case <-release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
		} else {
			fast.Add(1)
		}
		return demoBalances(), nil
	})
	for _, a := range mustPiPrefs(t, b).Accounts {
		b.live.direct.grants[a.ID] = directLogin{owner: walletOwner(a), key: []byte(a.ID)}
	}
	b.refreshOne("a", "")
	awaitAccountStart(t, started)
	d := demand{page: "accounts", section: "api"}
	b.live.schedule(d)
	b.live.schedule(d)
	awaitAccountResult(t, b.live, func(s QuotaStatus) bool { return s.Direct["b"].checked == b.now.Unix() })
	close(release)
	b.live.Wait()
	if slow.Load() != 1 || fast.Load() != 1 {
		t.Fatal("overlapping target and batch read an account twice")
	}
}

func TestAccountBatchSharedReaderBackoff(t *testing.T) {
	for _, last := range []string{"success", "failure"} {
		t.Run(last, func(t *testing.T) {
			b := testBridge(t)
			now := b.now.Unix()
			a, c := grokPremiumFixture("one", b.now), grokPremiumFixture("two", b.now)
			a.At, c.At = now-1200, now-1200
			if err := b.store.saveSnapshots(t.Context(), Poll{Source: "cursor", Checked: a.At}, []collect.Quota{a, c}); err != nil {
				t.Fatal(err)
			}
			failedAt := now - 400
			if last == "failure" {
				failedAt = now - 120
			}
			if err := b.store.saveAccountPoll(t.Context(), Poll{Source: "cursor", Checked: failedAt, Next: failedAt + 120, Failures: 2}, a, nil, nil); err != nil {
				t.Fatal(err)
			}
			c.At = now - 300
			if err := b.store.saveAccountPoll(t.Context(), Poll{Source: "cursor", Checked: c.At, Next: now}, c, &c, nil); err != nil {
				t.Fatal(err)
			}
			calls := 0
			reader := QuotaReader{Source: "cursor", ReadAll: func(context.Context) ([]collect.Quota, error) {
				calls++
				if calls == 1 {
					return nil, context.DeadlineExceeded
				}
				return []collect.Quota{a, c}, nil
			}}
			b.attachReaders(reader)
			d := demand{page: "accounts", section: "subscription"}
			b.live.schedule(d)
			b.live.Wait()
			b.restart()
			b.attachReaders(reader)
			deadlines := b.manualDeadlines()
			if deadlines[a.ID] != now+240 || deadlines[c.ID] != now+60 {
				t.Fatalf("different retry clocks collapsed into %d and %d", deadlines[a.ID]-now, deadlines[c.ID]-now)
			}
			for _, old := range []collect.Quota{a, c} {
				if got := quotaByID(t, b.store, old.ID, b.now); got.At != old.At || !got.Failed {
					t.Fatal("lost previous snapshot or failure")
				}
			}
			b.now = b.now.Add(time.Minute)
			b.live.schedule(d)
			b.live.Wait()
			if calls != 2 || !quotaByID(t, b.store, a.ID, b.now).Failed || quotaByID(t, b.store, c.ID, b.now).Failed || b.manualDeadlines()[a.ID] != now+240 {
				t.Fatal("shorter retry affected the other login")
			}
		})
	}
}

func TestAccountBatchOnlyFollowsDueLogin(t *testing.T) {
	for _, linkedDue := range []bool{true, false} {
		b := testBridge(t)
		linked, other := grokPremiumFixture("demo", b.now), grokPremiumFixture("other", b.now)
		if err := b.store.saveSnapshots(t.Context(), Poll{Source: "cursor", Checked: linked.At}, []collect.Quota{linked, other}); err != nil {
			t.Fatal(err)
		}
		b.submit(sampleGrok, "ok")
		b.now = b.now.Add(10 * time.Minute)
		fresh := linked
		if linkedDue {
			fresh = other
		}
		fresh.At = b.now.Unix() - 1
		if err := b.store.saveAccountPoll(t.Context(), Poll{Source: "cursor", Checked: fresh.At}, fresh, &fresh, nil); err != nil {
			t.Fatal(err)
		}
		b.attachReaders(QuotaReader{Source: "cursor", ReadAll: func(context.Context) ([]collect.Quota, error) { return []collect.Quota{linked, other}, nil }})
		calls := 0
		b.live.SetBrowserReader(func(_ context.Context, site, mode string) ([]byte, error) { calls++; return []byte(sampleGrok), nil })
		b.live.schedule(demand{page: "accounts", section: "subscription"})
		b.live.Wait()
		if (calls == 1) != linkedDue || calls > 1 {
			t.Fatalf("linked login due %v, website calls %d", linkedDue, calls)
		}
	}
}

func TestAccountBatchLogoutKeepsCoolingLogin(t *testing.T) {
	t.Run("first", func(t *testing.T) { checkLoginExit(t, true, false) })
	t.Run("second", func(t *testing.T) { checkLoginExit(t, false, false) })
	t.Run("replaced", func(t *testing.T) { checkLoginExit(t, true, true) })
}

func checkLoginExit(t *testing.T, first, replaced bool) {
	b := testBridge(t)
	now := b.now.Unix()
	a, c := grokPremiumFixture("left", b.now), grokPremiumFixture("kept", b.now)
	a.At, c.At = now-300, now-300
	logins := []collect.Quota{a, c}
	if !first {
		logins[0], logins[1] = logins[1], logins[0]
	}
	if err := b.store.saveSnapshots(t.Context(), Poll{Source: "cursor", Checked: a.At}, logins); err != nil {
		t.Fatal(err)
	}
	if err := b.store.saveAccountPoll(t.Context(), Poll{Source: "cursor", Checked: now - 5, Next: now + 115, Failures: 2}, c, nil, nil); err != nil {
		t.Fatal(err)
	}
	var weekly int
	current := []collect.Quota{c}
	if replaced {
		current = append(current, grokPremiumFixture("new", b.now))
	}
	reader := QuotaReader{Source: "cursor", ReadAll: func(context.Context) ([]collect.Quota, error) { return current, nil },
		CursorWeekly: func(context.Context, collect.Quota) (collect.Limit, error) { weekly++; return collect.Limit{}, nil }}
	b.attachReaders(reader)
	d := demand{page: "accounts", section: "subscription"}
	b.live.schedule(d)
	b.live.Wait()
	if weekly != 0 || !quotaByID(t, b.store, a.ID, b.now).Inactive {
		t.Fatalf("remaining login queried %d times or logout not recognized", weekly)
	}
	for attempt := range 2 {
		if attempt == 1 {
			b.restart()
			b.attachReaders(reader)
		}
		got := quotaByID(t, b.store, c.ID, b.now)
		if replaced {
			if newLogin := quotaByID(t, b.store, current[1].ID, b.now); newLogin.Inactive || newLogin.At != now || b.manualDeadlines()[newLogin.ID] != now+30 {
				t.Fatal("new login not discovered independently")
			}
		}
		if !got.Failed || got.At != c.At || b.manualDeadlines()[c.ID] != now+115 || !quotaByID(t, b.store, a.ID, b.now).Inactive {
			t.Fatal("logout changed the remaining login's snapshot or backoff")
		}
		if plan := b.live.schedule(d); plan.Running || plan.Next != 115 {
			t.Fatal("logout changed the next check", plan)
		}
	}
}
