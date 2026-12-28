package local

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestGoogleReuseScope(t *testing.T) {
	for _, mode := range []string{"linked", "wrong-email", "cancel", "play-logout", "billing-switch", "concurrent-logout"} {
		t.Run(mode, func(t *testing.T) {
			b := testBridge(t)
			a := memberFixture("demo", b.now)
			a.Tier, a.TierAt = "ultra", b.now.Unix()
			saveMemberFixture(t, b.store, a)
			acct := walletAccount("gemini")
			acct.Wallet, acct.Email = nil, "DEMO@example.invalid"
			other := acct
			other.ID, other.Email = "other", "other@example.invalid"
			raw, _ := json.Marshal(Preferences{Accounts: []Account{acct, other}})
			b.call("PUT", "/api/accounts", grokTestOrigin, string(raw), 200)
			const reuse = `{"action":"reuse-google","id":"gemini","source":"gemini"}`
			const unlink = `{"action":"disconnect","source":"gemini"}`
			const logout = `{"action":"disconnect","source":"play"}`
			b.configure(reuse, 409)
			b.submit(`{"source":"play","email":"demo@example.invalid","tier":"ultra","date":"2027-05-08","renewal":"auto"}`, "ok")
			b.configure(`{"action":"reuse-google","id":"other","source":"gemini"}`, 409)
			b.configure(`{"action":"reuse-google","id":"gemini","source":"grok"}`, 400)
			count := 0
			started := make(chan struct{})
			read := func(ctx context.Context, site, kind string) ([]byte, error) {
				if site == "play" && kind == "clear" {
					return nil, nil
				}
				if site != "gemini" || kind != "refresh-play" {
					t.Error("wrong reader", site, kind)
				}
				count++
				if mode == "concurrent-logout" {
					close(started)
					<-ctx.Done()
				}
				email, key := "demo@example.invalid", "a"
				if mode == "wrong-email" {
					email = "other@example.invalid"
				}
				if mode == "billing-switch" && count > 1 {
					key = "b"
				}
				return []byte(`{"source":"gemini","email":"` + email + `","ownerKey":"` + strings.Repeat(key, 64) + `","balances":[{"currency":"USD","paid":10,"grant":2,"grantUntil":"2099-01-31"}]}`), nil
			}
			b.live.SetBrowserReader(read)
			if mode == "concurrent-logout" {
				b.configure(reuse, 200)
				<-started
				if v := b.waitForSite(logout); len(v.Enabled) != 0 || v.Sources["gemini"].Ticket != "" {
					t.Fatal("late read granted access")
				}
				return
			}
			v := b.waitForSite(reuse)
			item := v.Sources["gemini"]
			if mode == "wrong-email" {
				if item.State != "paused" || item.Ticket != "" || item.Email != "" {
					t.Fatal("wrong account accepted")
				}
				return
			}
			if item.State != "confirm" || !item.SharedGoogle || item.ForAccount != acct.ID {
				t.Fatal("missing scoped confirmation", item.State)
			}
			if mode == "cancel" {
				if v := b.waitForSite(unlink); len(v.Enabled) != 1 || v.Enabled[0] != "play" {
					t.Fatal("cancel affected Play")
				}
				return
			}
			bind := func(id string) string {
				return `{"action":"bind","source":"gemini","id":"` + id + `","ticket":"` + item.Ticket + `"}`
			}
			b.configure(bind(other.ID), 409)
			b.waitForSite(bind(acct.ID))
			b.restart()
			b.live.SetBrowserReader(read)
			b.now = b.now.Add(6 * time.Minute)
			b.refreshOne(acct.ID, "")
			b.live.Wait()
			v = b.status()
			if count != 2 || !v.Sources["gemini"].SharedGoogle {
				t.Fatal("missing persistent sharing", count)
			}
			if mode == "billing-switch" {
				if v.Sources["gemini"].State != "paused" {
					t.Fatal("changed wallet accepted")
				}
				return
			}
			if v.Sources["gemini"].State != "ok" {
				t.Fatal("could not refresh")
			}
			if mode == "play-logout" {
				if v := b.waitForSite(logout); len(v.Enabled) != 0 {
					t.Fatal("remained linked after logout")
				}
			} else if v := b.waitForSite(unlink); len(v.Enabled) != 1 || v.Enabled[0] != "play" {
				t.Fatal("unlinked wrong login")
			}
			b.restart()
			if b.status().Sources["gemini"].SharedGoogle {
				t.Fatal("connection revived after restart")
			}
		})
	}
}

const (
	playBill    = `{"source":"play","email":"demo@example.invalid","tier":"ultra","date":"2027-05-08","renewal":"auto"}`
	reuseGemini = `{"action":"reuse-google","id":"gemini","source":"gemini"}`
	autoGemini  = `{"page":"accounts","section":"api","mode":"auto"}`
)

func googleBillingFixture(t *testing.T) *bridgeFixture {
	t.Helper()
	b := testBridge(t)
	q := memberFixture("demo", b.now)
	q.Tier, q.TierAt = "ultra", b.now.Unix()
	saveMemberFixture(t, b.store, q)
	a := walletAccount("gemini")
	a.Wallet, a.Email = nil, q.Email
	raw, _ := json.Marshal(Preferences{Accounts: []Account{a}})
	b.call("PUT", "/api/accounts", grokTestOrigin, string(raw), 200)
	b.submit(playBill, "ok")
	return b
}

func geminiBill(key string) []byte {
	return []byte(`{"source":"gemini","email":"demo@example.invalid","ownerKey":"` + strings.Repeat(key, 64) + `","balances":[{"currency":"USD","paid":10,"grant":2}]}`)
}

func bindGemini(t *testing.T, b *bridgeFixture) {
	t.Helper()
	b.live.SetBrowserReader(func(context.Context, string, string) ([]byte, error) { return geminiBill("a"), nil })
	ticket := b.waitForSite(reuseGemini).Sources["gemini"].Ticket
	b.waitForSite(`{"action":"bind","source":"gemini","id":"gemini","ticket":"` + ticket + `"}`)
}

func TestGoogleReattachExistingBillingOnly(t *testing.T) {
	b := googleBillingFixture(t)
	b.now = b.now.Add(2 * quotaInterval)
	b.configure(reuseGemini, 409) // A new card still requires fresh local identity.
	q := memberFixture("demo", b.now)
	q.Tier, q.TierAt = "ultra", b.now.Unix()
	saveMemberFixture(t, b.store, q)
	bindGemini(t, b)
	b.waitForSite(`{"action":"disconnect","source":"gemini"}`)
	b.restart()
	b.now = b.now.Add(48 * time.Hour)
	key := "b"
	calls := 0
	b.live.SetBrowserReader(func(_ context.Context, source, mode string) ([]byte, error) {
		if source != "gemini" || mode != "refresh-play" {
			t.Errorf("unexpected reader %s %s", source, mode)
		}
		calls++
		return geminiBill(key), nil
	})
	b.call("POST", "/api/check-accounts", grokTestOrigin, autoGemini, 200)
	b.live.Wait()
	if calls != 0 {
		t.Fatal("detached wallet visited without consent")
	}
	if v := b.waitForSite(reuseGemini); v.Sources["gemini"].State != "paused" || len(v.Enabled) != 1 {
		t.Fatal("different billing account permitted")
	}
	readWalletPrefs(t, b.store, 2)
	key = "a"
	if v := b.waitForSite(reuseGemini); v.Sources["gemini"].State != "ok" || !v.Sources["gemini"].SharedGoogle || calls != 2 {
		t.Fatal("could not reconnect the original account")
	}
	if w := readWalletPrefs(t, b.store, 3).Accounts[0].Wallet; w.At != b.now.Unix() || w.BrowserKey != strings.Repeat("a", 64) {
		t.Fatal("missing original wallet update")
	}
}

func TestGoogleAutoRefreshWithQueuedPlay(t *testing.T) {
	b := googleBillingFixture(t)
	bindGemini(t, b)
	b.restart()
	started, release := make(chan struct{}), make(chan struct{})
	visits := 0
	b.live.SetBrowserReader(func(ctx context.Context, source, mode string) ([]byte, error) {
		if source == "play" && mode == "refresh" {
			return []byte(playBill), nil
		}
		if source != "gemini" || mode != "refresh-play" {
			t.Errorf("unexpected reader %s %s", source, mode)
		}
		visits++
		if visits == 1 {
			close(started)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
			}
		}
		return geminiBill("a"), nil
	})
	check := func() { b.call("POST", "/api/check-accounts", grokTestOrigin, autoGemini, 200) }
	b.now = b.now.Add(24*time.Hour - time.Second)
	check()
	if b.status().Running {
		t.Fatal("visited before 24 hours")
	}
	b.now = b.now.Add(time.Second)
	check()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("no automatic Gemini check")
	}
	b.configure(`{"action":"load","section":"subscription"}`, 200)
	if b.status().Sources["play"].State != "running" {
		t.Fatal("Play was not queued")
	}
	close(release)
	b.live.Wait()
	v := b.status()
	if v.Sources["gemini"].State != "ok" || v.Sources["play"].State != "ok" {
		t.Fatal("queued Play invalidated the wallet", v.Sources["gemini"].State, v.Sources["play"].State)
	}
	if readWalletPrefs(t, b.store, 3).Accounts[0].Wallet.At != b.now.Unix() {
		t.Fatal("wallet not updated")
	}
	b.now = b.now.Add(24 * time.Hour)
	check()
	b.live.Wait()
	if visits != 2 {
		t.Fatal("next automatic visit lost")
	}
}

func TestGoogleFailedClientCheckDoesNotRevokeBilling(t *testing.T) {
	b := googleBillingFixture(t)
	bindGemini(t, b)
	b.now = b.now.Add(24 * time.Hour)
	if err := b.store.saveQuota(t.Context(), Poll{Source: "agy", Checked: b.now.Unix(), Failures: 1}, nil); err != nil {
		t.Fatal(err)
	}
	visits := 0
	b.live.SetBrowserReader(func(context.Context, string, string) ([]byte, error) { visits++; return geminiBill("a"), nil })
	check := func() { b.call("POST", "/api/check-accounts", grokTestOrigin, autoGemini, 200); b.live.Wait() }
	check()
	if retry := b.live.schedule(demand{page: "accounts", section: "api"}); retry.Running || retry.Next < 60 {
		t.Fatalf("unavailable local identity caused rapid requeue: %+v", retry)
	}
	if visits != 0 {
		t.Fatal("read with unverified identity")
	}
	readWalletPrefs(t, b.store, 2)
	b.now = b.now.Add(time.Minute)
	saveMemberFixture(t, b.store, memberFixture("demo", b.now))
	check()
	if visits != 1 || b.status().Sources["gemini"].State != "ok" {
		t.Fatal("temporary client failure disabled Gemini")
	}
}

func TestGoogleReadWhileIdentityChanges(t *testing.T) {
	for _, change := range []string{"cleared-wallet", "cleared-wallet-same-key", "failed-client", "failed-client-wrong-email"} {
		t.Run(change, func(t *testing.T) {
			b := googleBillingFixture(t)
			bindGemini(t, b)
			reconnect := strings.HasPrefix(change, "cleared-wallet")
			if reconnect {
				b.waitForSite(`{"action":"disconnect","source":"gemini"}`)
			}
			b.now = b.now.Add(24 * time.Hour)
			started, release := make(chan struct{}), make(chan struct{})
			b.live.SetBrowserReader(func(ctx context.Context, source, mode string) ([]byte, error) {
				close(started)
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-release:
				}
				switch change {
				case "cleared-wallet":
					return geminiBill("b"), nil
				case "failed-client-wrong-email":
					return []byte(strings.Replace(string(geminiBill("a")), "demo@", "other@", 1)), nil
				default:
					return geminiBill("a"), nil
				}
			})
			if reconnect {
				b.configure(reuseGemini, 200)
			} else {
				b.call("POST", "/api/check-accounts", grokTestOrigin, autoGemini, 200)
			}
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("no billing reader")
			}
			if reconnect {
				p := readWalletPrefs(t, b.store, 2)
				p.Accounts[0].Wallet = nil
				body, _ := json.Marshal(p)
				b.call("PUT", "/api/accounts", grokTestOrigin, string(body), 200)
			} else if err := b.store.saveQuota(t.Context(), Poll{Source: "agy", Checked: b.now.Unix(), Failures: 1}, nil); err != nil {
				t.Fatal(err)
			}
			close(release)
			b.live.Wait()
			view := b.status()
			v := view.Sources["gemini"]
			want := "paused"
			if change == "failed-client" {
				want = "skipped"
			}
			if v.State != want || v.Ticket != "" || reconnect && len(view.Enabled) != 1 {
				t.Fatalf("unexpected result %s, want %s without a ticket", v.State, want)
			}
			if reconnect {
				if readWalletPrefs(t, b.store, 3).Accounts[0].Wallet != nil {
					t.Fatal("cleared wallet reappeared")
				}
			} else {
				readWalletPrefs(t, b.store, 2)
			}
		})
	}
}
