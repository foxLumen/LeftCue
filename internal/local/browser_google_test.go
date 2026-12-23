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
