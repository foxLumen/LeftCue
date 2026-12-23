package local

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"leftcue/internal/collect"
	"testing"
	"time"
)

func deepSeekFixture(t *testing.T) *bridgeFixture {
	b := testBridge(t)
	b.call("PUT", "/api/accounts", grokTestOrigin, `{"accounts":[{"id":"a","alias":"Dev","type":"api","tag":"dev","provider":"DeepSeek","currency":"CNY","balance":8},{"id":"b","alias":"Test","type":"api","tag":"dev","provider":"DeepSeek","currency":"CNY"}]}`, 200)
	return b
}
func (b *bridgeFixture) directAction(endpoint, id, want string) {
	b.t.Helper()
	body := map[string]string{"id": id}
	if endpoint == "disconnect" {
		body["grantVersion"] = b.live.Status().Direct[id].GrantVersion
	}
	payload, _ := json.Marshal(body)
	out := b.call("POST", "/api/"+endpoint+"-deepseek", grokTestOrigin, string(payload), 200)
	var result accountRefreshResult
	if json.Unmarshal(out, &result) != nil || result.Reason != want || result.Started != (want == "") {
		b.t.Fatalf("unexpected action %s %s", endpoint, out)
	}
}
func demoBalances() []WalletBalance {
	v, g := 2.5, 0.
	return []WalletBalance{{Currency: "CNY", Total: &v, Paid: &v, Grant: &g}}
}
func TestDirectWalletPriorityAndIsolation(t *testing.T) {
	b := deepSeekFixture(t)
	calls, prompts := 0, 0
	const fake = "demo-input-never-in-accounts"
	b.live.SetDeepSeekReader(func(_ context.Context, alias string) ([]byte, error) {
		if alias != "Dev" {
			t.Error("wrong account")
		}
		prompts++
		return []byte(fake), nil
	}, func(ctx context.Context, key []byte) ([]WalletBalance, error) {
		if string(key) != fake {
			t.Error("misdirected grant")
		}
		calls++
		return demoBalances(), nil
	})
	b.call("POST", "/api/connect-deepseek", "https://example.invalid", `{"id":"a"}`, 403)
	b.call("POST", "/api/connect-deepseek", grokTestOrigin, `{"id":"a","key":"forbidden"}`, 400)
	b.directAction("connect", "unknown", "unavailable")
	b.live.schedule(demand{page: "accounts", section: "api"})
	b.live.Wait()
	if prompts != 0 || calls != 0 {
		t.Fatal("automatic authorization")
	}
	b.directAction("connect", "a", "")
	b.live.Wait()
	b.refreshOne("a", "cooldown")
	b.refreshOne("b", "unavailable")
	snap := b.call("GET", "/api/quotas", grokTestOrigin, "", 200)
	if bytes.Contains(snap, []byte(fake)) || !bytes.Contains(snap, []byte(`"connected":true`)) {
		t.Fatal("unsafe status")
	}
	p, err := b.store.preferences(b.live.ctx)
	if err != nil || p.Accounts[0].Wallet == nil || !p.Accounts[0].Wallet.Direct || *p.Accounts[0].Wallet.Balances[0].Grant != 0 || *p.Accounts[0].Balance != 8 || p.Accounts[1].Wallet != nil {
		t.Fatal("lost snapshot or manual override")
	}
	p.Accounts[0].Wallet.Balances[0].Paid = new(float64)
	raw, _ := json.Marshal(p)
	b.call("PUT", "/api/accounts", grokTestOrigin, string(raw), 400)
	for _, sec := range []string{"subscription", "api", "api"} {
		b.now = b.now.Add(160 * time.Second)
		b.live.schedule(demand{page: "accounts", section: sec})
		b.live.Wait()
	}
	if calls != 2 || prompts != 1 {
		t.Fatalf("schedule calls=%d prompts=%d", calls, prompts)
	}
	// The last automatic read was 160 seconds ago. Start a new manual
	// cooldown immediately before revoking the grant.
	b.refreshOne("a", "")
	b.live.Wait()
	b.directAction("disconnect", "a", "")
	b.live.Wait()
	b.directAction("connect", "a", "cooldown")
	b.refreshOne("a", "unavailable")
	b.restart()
	if p, _ := b.store.preferences(b.live.ctx); !p.Accounts[0].Wallet.Direct || len(b.live.Status().Direct) != 0 {
		t.Fatal("restart must retain only the snapshot")
	}
}
func TestDirectWalletFailureAndCancel(t *testing.T) {
	b := deepSeekFixture(t)
	var calls int
	b.live.SetDeepSeekReader(func(context.Context, string) ([]byte, error) { return []byte("test"), nil }, func(ctx context.Context, key []byte) ([]WalletBalance, error) {
		calls++
		switch calls {
		case 1:
			return demoBalances(), nil
		case 2:
			return nil, errors.New("broken")
		default:
			return nil, errBalanceDenied
		}
	})
	b.directAction("connect", "a", "")
	b.live.Wait()
	b.now = b.now.Add(time.Minute)
	b.refreshOne("a", "")
	b.live.Wait()
	before := b.live.Status().Direct["a"]
	if !before.Failed || !before.Connected {
		t.Fatal("transient failure lost binding")
	}
	b.refreshOne("a", "cooldown")
	b.now = b.now.Add(time.Minute)
	b.refreshOne("a", "")
	b.live.Wait()
	after := b.live.Status().Direct["a"]
	if !after.Failed || after.Connected {
		t.Fatal("must stop on rejection")
	}
	p, _ := b.store.preferences(b.live.ctx)
	if p.Accounts[0].Wallet.At != b.now.Unix()-120 {
		t.Fatal("failure advanced timestamp")
	}
	b.now = b.now.Add(time.Hour)
	b.live.schedule(demand{page: "accounts", section: "api"})
	b.live.Wait()
	if calls != 3 {
		t.Fatal("silent retry after rejection")
	}
}
func TestDirectWalletPendingIdentity(t *testing.T) {
	b := deepSeekFixture(t)
	release := make(chan struct{})
	ready := make(chan struct{})
	b.live.SetDeepSeekReader(func(context.Context, string) ([]byte, error) { close(ready); <-release; return []byte("example"), nil }, func(context.Context, []byte) ([]WalletBalance, error) {
		t.Error("identity changed while prompting")
		return nil, nil
	})
	b.directAction("connect", "a", "")
	<-ready
	b.directAction("connect", "a", "busy")
	p, _ := b.store.preferences(b.live.ctx)
	p.Accounts[0].Email = "changed@example.invalid"
	raw, _ := json.Marshal(p)
	b.call("PUT", "/api/accounts", grokTestOrigin, string(raw), 200)
	close(release)
	b.live.Wait()
	if p, _ := b.store.preferences(b.live.ctx); p.Accounts[0].Wallet != nil || b.live.Status().Direct["a"].Connected {
		t.Fatal("switched account")
	}
}

func TestDirectWalletSiteFallbackAndConsent(t *testing.T) {
	b := deepSeekFixture(t)
	key := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if err := b.store.syncWallet(b.live.ctx, "deepseek", "mock@example.invalid", key, false, []WalletBalance{{Currency: "CNY", Paid: walletAmount(1), NoGrants: true}}, b.now, "a"); err != nil {
		t.Fatal(err)
	}
	var calls int
	b.live.SetDeepSeekReader(func(context.Context, string) ([]byte, error) { return []byte("demo"), nil }, func(context.Context, []byte) ([]WalletBalance, error) { calls++; return demoBalances(), nil })
	b.directAction("connect", "a", "")
	b.live.Wait()
	b.directAction("connect", "b", "")
	b.live.Wait()
	if calls != 1 || !b.live.Status().Direct["b"].Failed {
		t.Fatal("same grant accepted twice")
	}
	bridge := b.live.browser
	bridge.links["deepseek"] = browserLink{identity: collect.Hash("deepseek", key), synced: b.now.Unix()}
	b.now = b.now.Add(time.Hour)
	if !bridge.localCovers(b.live.ctx, "deepseek", b.now.Unix(), 300, true) {
		t.Fatal("API and browser scheduled together")
	}
	b.directAction("disconnect", "a", "")
	if !bridge.localCovers(b.live.ctx, "deepseek", b.now.Unix(), 300, false) || bridge.localCovers(b.live.ctx, "deepseek", b.now.Unix(), 300, true) {
		t.Fatal("only a manual site refresh should be due with a recent balance")
	}
	b.now = b.now.Add(23 * time.Hour)
	if bridge.localCovers(b.live.ctx, "deepseek", b.now.Unix(), 300, false) {
		t.Fatal("failed to return to site")
	}
	if err := b.store.syncWallet(b.live.ctx, "deepseek", "mock@example.invalid", key, false, []WalletBalance{{Currency: "CNY", Paid: walletAmount(3), NoGrants: true}}, b.now, ""); err != nil {
		t.Fatal(err)
	}
	p, _ := b.store.preferences(b.live.ctx)
	w := p.Accounts[0].Wallet
	if w.Direct || !w.Synced || w.Balances[0].Total != nil || *w.Balances[0].Paid != 3 {
		t.Fatal("stale official total retained")
	}
}
func TestDirectWalletCancelAndRemove(t *testing.T) {
	b := deepSeekFixture(t)
	calls := 0
	b.live.SetDeepSeekReader(func(context.Context, string) ([]byte, error) {
		calls++
		if calls == 1 {
			return nil, context.Canceled
		}
		return []byte("mock"), nil
	}, func(context.Context, []byte) ([]WalletBalance, error) { return demoBalances(), nil })
	b.directAction("connect", "a", "")
	b.live.Wait()
	if len(b.live.Status().Direct) > 0 {
		t.Fatal("cancelled prompt created a binding")
	}
	b.directAction("connect", "a", "")
	b.live.Wait()
	p, _ := b.store.preferences(b.live.ctx)
	p.Accounts = p.Accounts[1:]
	raw, _ := json.Marshal(p)
	b.call("PUT", "/api/accounts", grokTestOrigin, string(raw), 200)
	if len(b.live.Status().Direct) > 0 {
		t.Fatal("removed card retained its authorization")
	}
}

func TestDirectWalletBlocksNewBrowserBinding(t *testing.T) {
	b := deepSeekFixture(t)
	b.live.SetDeepSeekReader(func(context.Context, string) ([]byte, error) { return []byte("demo"), nil }, func(context.Context, []byte) ([]WalletBalance, error) { return demoBalances(), nil })
	b.live.SetBrowserReader(func(context.Context, string, string) ([]byte, error) {
		return []byte(`{"source":"deepseek","email":"demo@example.invalid","ownerKey":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","balances":[{"currency":"CNY","paid":32,"noGrants":true}]}`), nil
	})
	result := b.waitForSite(`{"action":"connect","source":"deepseek"}`)
	ticket := result.Sources["deepseek"].Ticket
	if ticket == "" {
		t.Fatal("missing browser ticket")
	}
	b.directAction("connect", "a", "")
	b.live.Wait()
	bind := `{"action":"bind","source":"deepseek","ticket":"` + ticket + `","id":"a"}`
	b.call("POST", "/api/browser", grokTestOrigin, bind, 409)
	p, _ := b.store.preferences(b.live.ctx)
	if !b.live.direct.connected(p.Accounts[0]) || p.Accounts[0].Wallet.BrowserKey != "" {
		t.Fatal("lost the selected source")
	}
	b.directAction("disconnect", "a", "")
	b.live.Wait()
	b.call("POST", "/api/browser", grokTestOrigin, bind, 200)
}

func TestDirectWalletRejectsNewAccountID(t *testing.T) {
	b := deepSeekFixture(t)
	edit := func(id string, want int) {
		p, _ := b.store.preferences(b.live.ctx)
		p.Accounts[0].ProviderAccountID = id
		raw, _ := json.Marshal(p)
		b.call("PUT", "/api/accounts", grokTestOrigin, string(raw), want)
	}
	edit("member-1", 200)
	b.live.SetDeepSeekReader(func(context.Context, string) ([]byte, error) { return []byte("mock"), nil }, func(context.Context, []byte) ([]WalletBalance, error) { return demoBalances(), nil })
	b.directAction("connect", "a", "")
	b.live.Wait()
	edit("member-2", 400)
	edit("", 400)
}
func TestDirectWalletSwitchDuringQuery(t *testing.T) {
	b := deepSeekFixture(t)
	release, started := make(chan struct{}), make(chan struct{})
	b.live.SetDeepSeekReader(func(context.Context, string) ([]byte, error) { return []byte("mock"), nil }, func(context.Context, []byte) ([]WalletBalance, error) {
		close(started)
		<-release
		return demoBalances(), nil
	})
	b.directAction("connect", "a", "")
	<-started
	p, _ := b.store.preferences(b.live.ctx)
	p.Accounts[0].Email = "switched@example.invalid"
	raw, _ := json.Marshal(p)
	b.call("PUT", "/api/accounts", grokTestOrigin, string(raw), 200)
	close(release)
	b.live.Wait()
	p, _ = b.store.preferences(b.live.ctx)
	if len(b.live.Status().Direct) > 0 || p.Accounts[0].Wallet != nil {
		t.Fatal("old balance or failure applied to changed identity")
	}
}

func TestConcurrentWalletRefreshPreservesBothBalances(t *testing.T) {
	b := deepSeekFixture(t)
	started, release := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	var refreshing bool
	b.live.SetDeepSeekReader(func(_ context.Context, alias string) ([]byte, error) { return []byte(alias), nil },
		func(ctx context.Context, key []byte) ([]WalletBalance, error) {
			if refreshing && string(key) == "Dev" {
				close(started)
				select {
				case <-release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return demoBalances(), nil
		})
	for _, id := range []string{"a", "b"} {
		b.directAction("connect", id, "")
		b.live.Wait()
	}
	refreshing = true
	b.now = b.now.Add(time.Minute)
	b.refreshOne("a", "")
	<-started
	b.refreshOne("b", "")
	until := time.Now().Add(3 * time.Second)
	for len(b.live.Status().Refreshing) > 1 && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if b.live.Status().Direct["b"].Next != b.now.Unix()+30 {
		t.Fatal("second wallet waited for first")
	}
	close(release)
	b.live.Wait()
	p, err := b.store.preferences(b.live.ctx)
	if err != nil || len(p.Accounts) != 2 {
		t.Fatal("missing accounts")
	}
	for _, a := range p.Accounts {
		if a.Wallet == nil || a.Wallet.At != b.now.Unix() || b.live.Status().Direct[a.ID].Failed {
			t.Fatal("lost concurrent wallet update")
		}
	}
}
