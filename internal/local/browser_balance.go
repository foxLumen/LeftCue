package local

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"leftcue/internal/collect"
)

var (
	walletProviders          = map[string]string{"gemini": "Gemini", "deepseek": "DeepSeek", "bigmodel": "智谱"}
	errBrowserWalletMismatch = errors.New("无法确认余额归属，请核对平台登录账号和本机关联")
	errBrowserWalletInvalid  = errors.New("余额信息不完整或无效，请在平台加载完成后重试")
)

// The normal preference editor can delete a snapshot or replace its amounts
// manually. Only a successful browser observation may create a binding or
// label new amounts as synced.
func (s *Store) validWalletEdits(ctx context.Context, p Preferences) error {
	old, err := s.preferences(ctx)
	if err != nil {
		return err
	}
	if old.Revision != p.Revision {
		return sql.ErrNoRows
	}
	previous := make(map[string]Account)
	for _, a := range old.Accounts {
		previous[a.ID] = a
	}
	for _, a := range p.Accounts {
		w := a.Wallet
		if w == nil {
			continue
		}
		prev := previous[a.ID]
		prior := prev.Wallet
		if prior == nil {
			if w.BrowserKey != "" || w.Synced || w.Direct {
				return errBrowserWalletMismatch
			}
			continue
		}
		if prev.ProviderAccountID != "" && prev.ProviderAccountID != a.ProviderAccountID {
			return errBrowserWalletMismatch
		}
		if prior.BrowserKey != w.BrowserKey || w.BrowserKey != "" && prior.EmailState != w.EmailState {
			return errBrowserWalletMismatch
		}
		if w.Direct && (!prior.Direct || w.At != prior.At || !sameOfficialAmounts(w, prior)) {
			return errBrowserWalletMismatch
		}
		if w.Synced && (!prior.Synced || w.At != prior.At || !reflect.DeepEqual(w.Balances, prior.Balances)) {
			return errBrowserWalletMismatch
		}
	}
	return nil
}

// A DeepSeek mask covers a single part of the local address. Never use it as
// a wildcard over the domain, or to select an account automatically.
func matchesBrowserEmail(source, stored, seen string) bool {
	if seen == "" || !collect.ValidEmail(seen) {
		return false
	}
	if !strings.Contains(seen, "*") {
		return stored == "" || strings.EqualFold(stored, seen)
	}
	local, domain, _ := strings.Cut(strings.ToLower(seen), "@")
	prefix, rest, masked := strings.Cut(local, "*")
	suffix := strings.TrimLeft(rest, "*")
	if source != "deepseek" || !masked || prefix+suffix == "" || strings.ContainsAny(suffix+domain, "*@") {
		return false
	}
	if stored == "" || strings.EqualFold(stored, seen) {
		return true
	}
	name, host, _ := strings.Cut(strings.ToLower(stored), "@")
	return host == domain && !strings.Contains(name, "*") && len(name) > len(prefix)+len(suffix) &&
		strings.HasPrefix(name, prefix) && strings.HasSuffix(name, suffix)
}

func browserWalletAccount(p Preferences, source, key, bindID string) *Account {
	var target *Account
	for i := range p.Accounts {
		a := &p.Accounts[i]
		if a.Type != "api" || walletProviders[source] == "" || walletProviders[source] != a.Provider {
			continue
		}
		// A user may pick an existing manual account with no snapshot yet.
		// Never select it implicitly by email or by provider.
		if a.Wallet == nil && bindID != "" && bindID == a.ID {
			a.Wallet = &Wallet{Source: source, Owner: availableWalletOwner(p, source)}
		}
		if a.Wallet == nil || a.Wallet.Source != source {
			continue
		}
		if a.Wallet.BrowserKey == key {
			if bindID != "" && bindID != a.ID {
				return nil
			}
		} else if bindID == "" || bindID != a.ID || a.Wallet.BrowserKey != "" {
			continue
		}
		if target != nil {
			return nil
		}
		target = a
	}
	return target
}

func availableWalletOwner(p Preferences, source string) string {
	used := map[string]bool{}
	for _, a := range p.Accounts {
		if a.Wallet != nil && a.Wallet.Source == source {
			used[a.Wallet.Owner] = true
		}
	}
	name := "官网余额"
	for n := 2; used[name]; n++ {
		name = fmt.Sprintf("官网余额 %d", n)
	}
	return name
}

// Expirations entered by hand apply to a specific batch, not to whichever
// credit balance happens to appear at the next sync.
func carryWalletExpiry(old, next *float64, until string, day string) string {
	if old != nil && next != nil && *old == *next && until >= day {
		return until
	}
	return ""
}

func updateBrowserAmounts(w *Wallet, balances []WalletBalance, now time.Time) bool {
	next := slices.Clone(balances)
	day := now.Local().Format(time.DateOnly)
	for _, old := range w.Balances {
		index := slices.IndexFunc(next, func(b WalletBalance) bool { return b.Currency == old.Currency })
		if index < 0 {
			return false
		}
		b := &next[index]
		// A missing field is not a reported zero. A separate Gemini detail
		// page observation is optional and never counted as another grant.
		// The DeepSeek dashboard reports components only. When switching
		// back to it, discard the previous API total with its provenance.
		if old.Total != nil && b.Total == nil && !(w.Source == "deepseek" && w.Direct) || old.Paid != nil && b.Paid == nil ||
			old.Grant != nil && b.Grant == nil && !b.NoGrants || old.Frozen != nil && b.Frozen == nil {
			return false
		}
		if b.PaidUntil == "" {
			b.PaidUntil = carryWalletExpiry(old.Paid, b.Paid, old.PaidUntil, day)
		}
		if b.GrantUntil == "" {
			b.GrantUntil = carryWalletExpiry(old.Grant, b.Grant, old.GrantUntil, day)
		}
	}
	// A manual confirmation of an earlier all-zero result does not cover a
	// subsequent page load where the portal might still be showing placeholders.
	w.Balances, w.At, w.Synced, w.ConfirmedZero, w.Direct = next, now.Unix(), true, false, false
	return true
}

// All balances share one preferences revision. Serialize just the
// read/merge/write with direct commits, even for different providers.
func (b *browserBridge) commitWallet(ctx context.Context, source, email, key string, unbound bool, balances []WalletBalance, now time.Time, bindID string) error {
	if d := b.live.direct; d != nil {
		d.mu.Lock()
		defer d.mu.Unlock()
		for id, grant := range d.grants {
			if grant.active() && grant.owner.source == source && (id == bindID || key != "" && grant.owner.site == key) {
				return errBrowserWalletInvalid
			}
		}
	}
	return b.store.syncWallet(ctx, source, email, key, unbound, balances, now, bindID)
}

func (s *Store) syncWallet(ctx context.Context, source, email, key string, unbound bool, balances []WalletBalance, now time.Time, bindID string) error {
	email = strings.TrimSpace(email)
	if s.Status().CacheOnly || unbound && (source != "bigmodel" || email != "") {
		return errBrowserWalletMismatch
	}
	if !walletBrowserKey.MatchString(key) {
		return errBrowserWalletMismatch
	}
	p, err := s.preferences(ctx)
	if err != nil {
		return err
	}
	a := browserWalletAccount(p, source, key, bindID)
	if a == nil {
		return errBrowserWalletMismatch
	}
	w := a.Wallet
	if unbound {
		if w.BrowserKey != "" && w.EmailState != "unbound" {
			return errBrowserWalletMismatch
		}
		w.EmailState = "unbound"
	} else {
		if w.EmailState != "" || !matchesBrowserEmail(source, a.Email, email) {
			return errBrowserWalletMismatch
		}
		if a.Email == "" {
			if bindID == "" {
				return errBrowserWalletMismatch
			}
			a.Email = email
		}
	}
	w.BrowserKey = key
	if now.Unix() < w.At || !updateBrowserAmounts(w, balances, now) || !p.valid() {
		return errBrowserWalletInvalid
	}
	body, err := s.preferencePayload(ctx, p)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, "UPDATE preferences SET revision=revision+1,payload=? WHERE id=1 AND revision=?", string(body), p.Revision)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return sql.ErrNoRows
	}
	return nil
}
