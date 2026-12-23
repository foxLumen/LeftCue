package local

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

type fakeWallet struct {
	items  map[string][]byte
	locked bool
	loads  int
}

func (s *fakeWallet) Add(ref string, k []byte) bool {
	if s.locked || len(s.items[ref]) != 0 {
		return false
	}
	s.items[ref] = bytes.Clone(k)
	return true
}
func (s *fakeWallet) Load(ref string) ([]byte, bool) {
	s.loads++
	if s.locked {
		return nil, false
	}
	k, ok := s.items[ref]
	return bytes.Clone(k), !ok
}
func (s *fakeWallet) Delete(ref string) bool {
	if s.locked {
		return false
	}
	delete(s.items, ref)
	return true
}

func TestWalletGrantRestarts(t *testing.T) {
	b := deepSeekFixture(t)
	vault := &fakeWallet{items: map[string][]byte{}}
	prompts, reads := 0, 0
	var fault error
	const fake = "fake-secret-never-saved-in-db"
	install := func() {
		b.live.SetDeepSeekReader(func(context.Context, string) ([]byte, error) {
			prompts++
			return []byte(fake), nil
		}, func(ctx context.Context, key []byte) ([]WalletBalance, error) {
			reads++
			if string(key) != fake {
				t.Error("wrong key")
			}
			return demoBalances(), fault
		})
		b.live.UseDeepSeekKeychain(vault)
	}
	install()
	b.directAction("connect", "a", "")
	b.live.Wait()
	if !b.live.Status().Direct["a"].Saved || len(vault.items) != 1 {
		t.Fatal("missing grant")
	}
	var link []byte
	if err := b.store.db.QueryRow("SELECT link FROM wallet_grants").Scan(&link); err != nil || bytes.Contains(link, []byte(fake)) {
		t.Fatal("bad grant reference")
	}
	b.restart()
	install()
	if vault.loads != 0 || !b.live.Status().Direct["a"].Connected || b.live.Status().Direct["b"].Connected {
		t.Fatal("eager or misdirected restoration")
	}
	b.now = b.now.Add(6 * time.Minute)
	b.live.schedule(demand{page: "accounts", section: "api"})
	b.live.Wait()
	if reads != 2 || prompts != 1 || vault.loads != 1 {
		t.Fatal("automatic check prompted or skipped")
	}
	b.now = b.now.Add(time.Minute)
	b.refreshOne("a", "")
	b.live.Wait()
	if reads != 3 || prompts != 1 {
		t.Fatal("lost manual refresh")
	}
	b.restart()
	install()
	vault.locked = true
	b.now = b.now.Add(time.Minute)
	b.refreshOne("a", "")
	b.live.Wait()
	if s := b.live.Status().Direct["a"]; !s.Locked || !s.Connected || reads != 3 {
		t.Fatal("locked item lost or used")
	}
	vault.locked = false
	fault = errors.New("offline")
	b.now = b.now.Add(2 * time.Minute)
	b.refreshOne("a", "")
	b.live.Wait()
	if !b.live.Status().Direct["a"].Saved || reads != 4 {
		t.Fatal("network failure disconnected")
	}
	fault = errBalanceDenied
	b.now = b.now.Add(4 * time.Minute)
	b.refreshOne("a", "")
	b.live.Wait()
	b.restart()
	install()
	if b.live.Status().Direct["a"].Connected || len(vault.items) != 0 || prompts != 1 {
		t.Fatal("rejected key restored")
	}
}

func TestWalletGrantRevocation(t *testing.T) {
	for _, mode := range []string{"disconnect", "locked", "owner", "unsaved"} {
		t.Run(mode, func(t *testing.T) {
			b := deepSeekFixture(t)
			vault := &fakeWallet{items: map[string][]byte{}, locked: mode == "unsaved"}
			install := func() {
				b.live.SetDeepSeekReader(func(context.Context, string) ([]byte, error) { return []byte("sample"), nil }, func(context.Context, []byte) ([]WalletBalance, error) { return demoBalances(), nil })
				b.live.UseDeepSeekKeychain(vault)
			}
			install()
			b.directAction("connect", "a", "")
			b.live.Wait()
			if s := b.live.Status().Direct["a"]; !s.Connected || s.Saved == (mode == "unsaved") {
				t.Fatal("wrong persistence state")
			}
			switch mode {
			case "owner":
				b.call("PUT", "/api/accounts", grokTestOrigin, `{"revision":2,"accounts":[]}`, 200)
			case "disconnect", "locked":
				vault.locked = mode == "locked"
				b.directAction("disconnect", "a", "")
			}
			b.restart()
			install()
			if b.live.Status().Direct["a"].Connected {
				t.Fatal("resurrected grant")
			}
			vault.locked = false
			b.restart()
			install()
			if len(vault.items) > 0 {
				t.Fatal("item not removed")
			}
		})
	}
}
