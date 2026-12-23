package local

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

var walletSyncTime = time.Date(2027, 2, 1, 11, 0, 0, 0, time.Local)

func browserBalanceFixture(t *testing.T, accounts ...Account) *Store {
	t.Helper()
	s := openTest(t)
	p := Preferences{Accounts: accounts}
	if !p.valid() {
		t.Fatal("invalid test preference")
	}
	raw, err := s.preferencePayload(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE preferences SET payload=? WHERE id=1", string(raw)); err != nil {
		t.Fatal(err)
	}
	return s
}

func readWalletPrefs(t *testing.T, s *Store, revision int64) Preferences {
	t.Helper()
	p, err := s.preferences(context.Background())
	if err != nil || p.Revision != revision {
		t.Fatalf("read preferences: revision %d, want %d, error %v", p.Revision, revision, err)
	}
	return p
}

func TestBrowserWalletDeepSeekExplicitBinding(t *testing.T) {
	ctx := context.Background()
	ds := walletAccount("deepseek")
	ds.Email = "a.test.b@example.invalid"
	other := walletAccount("deepseek")
	other.ID, other.Wallet.Owner = "second", "team-B"
	noWallet := walletAccount("deepseek")
	noWallet.ID, noWallet.Wallet = "new", nil
	s := browserBalanceFixture(t, ds, other, noWallet)
	const masked = "a***b@example.invalid"
	update := []WalletBalance{
		{Currency: "USD", Paid: walletAmount(0), NoGrants: true},
		{Currency: "CNY", Paid: walletAmount(18), NoGrants: true},
	}
	reject := func(source, email, key, id string) {
		t.Helper()
		if !errors.Is(s.syncWallet(ctx, source, email, key, false, update, walletSyncTime, id), errBrowserWalletMismatch) {
			t.Fatal("accepted unmatched browser account")
		}
	}
	reject("deepseek", masked, "", "")
	reject("deepseek", masked, "", noWallet.ID)
	reject("deepseek", masked, "", ds.ID)
	key := strings.Repeat("e", 64)
	reject("deepseek", masked, key, "absent")
	reject("deepseek", "z***b@example.invalid", key, ds.ID)
	reject("deepseek", "a***z@example.invalid", key, ds.ID)
	reject("deepseek", "a***b@other.invalid", key, ds.ID)
	reject("deepseek", "***@example.invalid", key, ds.ID)
	reject("deepseek", "a**x*b@example.invalid", key, ds.ID)
	reject("deepseek", masked, "token", ds.ID)
	reject("gemini", ds.Email, strings.Repeat("c", 64), ds.ID)
	readWalletPrefs(t, s, 0)
	if err := s.syncWallet(ctx, "deepseek", masked, key, false, update, walletSyncTime, ds.ID); err != nil {
		t.Fatal(err)
	}
	p := readWalletPrefs(t, s, 1)
	w := p.Accounts[0].Wallet
	if !w.Synced || !walletBrowserKey.MatchString(w.BrowserKey) || p.Accounts[0].Email != ds.Email ||
		!reflect.DeepEqual(w.Balances, update) || !reflect.DeepEqual(p.Accounts[1], other) {
		t.Fatal("binding altered a manual email, amounts, or unrelated account")
	}
	reject("deepseek", masked, key, other.ID)
	reject("deepseek", masked, strings.Repeat("b", 64), ds.ID)
	reject("deepseek", masked, strings.Repeat("b", 64), "")
	reject("deepseek", "z***b@example.invalid", w.BrowserKey, "")
	if err := s.syncWallet(ctx, "deepseek", strings.ToUpper(masked), key, false, update, walletSyncTime.Add(time.Hour), ""); err != nil {
		t.Fatal(err)
	}
	if err := s.syncWallet(ctx, "deepseek", masked, key, false, update[1:], walletSyncTime.Add(2*time.Hour), ""); !errors.Is(err, errBrowserWalletInvalid) {
		t.Fatal("missing currency replaced a complete observation")
	}
	if readWalletPrefs(t, s, 2).Accounts[0].Wallet.BrowserKey != w.BrowserKey {
		t.Fatal("masked address identity was unstable")
	}
}

func TestBrowserWalletGeminiAmountsAndManualMetadata(t *testing.T) {
	ctx := context.Background()
	a := walletAccount("gemini")
	s := browserBalanceFixture(t, a)
	if _, err := s.db.Exec(`UPDATE preferences SET payload=json_set(payload,'$[0].username','legacy')`); err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("a", 64)
	const email = "person@example.invalid"
	update := []WalletBalance{{Currency: "USD", Paid: walletAmount(95.123456), Grant: walletAmount(20)}}
	for _, tc := range []struct{ address, key string }{
		{email, ""}, {email, strings.Repeat("A", 64)}, {email, strings.Repeat("0", 63)}, {"", key}, {"p***n@example.invalid", key},
	} {
		if !errors.Is(s.syncWallet(ctx, "gemini", tc.address, tc.key, false, update, walletSyncTime, a.ID), errBrowserWalletMismatch) {
			t.Fatal("accepted missing or masked Gemini identity")
		}
	}
	if err := s.syncWallet(ctx, "gemini", email, key, false, update, walletSyncTime, a.ID); err != nil {
		t.Fatal(err)
	}
	p := readWalletPrefs(t, s, 1)
	result := p.Accounts[0]
	got := result.Wallet.Balances[0]
	if got.PaidUntil != a.Wallet.Balances[0].PaidUntil || got.GrantUntil != "" || got.DetailGrant != nil || update[0].PaidUntil != "" {
		t.Fatal("changed or missing grants inherited stale detail or altered the submitted data")
	}
	if result.Wallet.At != walletSyncTime.Unix() || result.Wallet.BrowserKey != key || !result.Wallet.Synced || result.Email != email ||
		!reflect.DeepEqual(result.Wallet.Projects, a.Wallet.Projects) {
		t.Fatal("account binding or project metadata lost")
	}
	result.Wallet, result.Email = a.Wallet, a.Email
	if !reflect.DeepEqual(result, a) {
		t.Fatal("manual fields changed")
	}
	var oldName string
	if err := s.db.QueryRow(`SELECT json_extract(payload,'$[0].username') FROM preferences`).Scan(&oldName); err != nil || oldName != "legacy" {
		t.Fatal("sync lost retired local data")
	}
	for _, wrong := range []string{"unrelated@example.invalid", "p***n@example.invalid", ""} {
		if !errors.Is(s.syncWallet(ctx, "gemini", wrong, key, false, update, walletSyncTime, ""), errBrowserWalletMismatch) {
			t.Fatal("browser key displaced email verification")
		}
	}
	bad := []WalletBalance{{Currency: "USD", Paid: walletAmount(5)}}
	if !errors.Is(s.syncWallet(ctx, "gemini", email, key, false, bad, walletSyncTime, ""), errBrowserWalletInvalid) {
		t.Fatal("missing grant replaced known amount")
	}
	if !errors.Is(s.syncWallet(ctx, "gemini", email, key, false, update, walletSyncTime.Add(-time.Hour), ""), errBrowserWalletInvalid) {
		t.Fatal("stale observation accepted")
	}
	next := walletSyncTime.AddDate(2, 0, 0)
	if err := s.syncWallet(ctx, "gemini", strings.ToUpper(email), key, false, update, next, ""); err != nil {
		t.Fatal(err)
	}
	if readWalletPrefs(t, s, 2).Accounts[0].Wallet.Balances[0].PaidUntil != "" {
		t.Fatal("expired prepay batch inherited")
	}
}

func TestBrowserWalletBigmodelUnboundAndZero(t *testing.T) {
	ctx := context.Background()
	a := walletAccount("bigmodel")
	a.Email = "manual@example.invalid"
	s := browserBalanceFixture(t, a)
	key := strings.Repeat("5", 64)
	balances := a.Wallet.Balances
	for _, tc := range []struct {
		email, key string
		unbound    bool
	}{
		{"", key, false}, {"", "", true}, {a.Email, key, true}, {"wrong@example.invalid", key, false},
	} {
		if !errors.Is(s.syncWallet(ctx, "bigmodel", tc.email, tc.key, tc.unbound, balances, walletSyncTime, a.ID), errBrowserWalletMismatch) {
			t.Fatal("unverified email state accepted")
		}
	}
	if err := s.syncWallet(ctx, "bigmodel", "", key, true, balances, walletSyncTime, a.ID); err != nil {
		t.Fatal(err)
	}
	initial := readWalletPrefs(t, s, 1)
	if initial.Accounts[0].Email != a.Email || initial.Accounts[0].Wallet.EmailState != "unbound" {
		t.Fatal("wrong email state")
	}
	if !errors.Is(s.syncWallet(ctx, "bigmodel", a.Email, key, false, balances, walletSyncTime, ""), errBrowserWalletMismatch) {
		t.Fatal("manual email treated as proof of portal identity")
	}
	zero := []WalletBalance{{Currency: "CNY", Total: walletAmount(0), Paid: walletAmount(0), Grant: walletAmount(0), Frozen: walletAmount(0)}}
	for _, bad := range [][]WalletBalance{nil, zero, {{Currency: "CNY", Total: walletAmount(5)}}} {
		if !errors.Is(s.syncWallet(ctx, "bigmodel", "", key, true, bad, walletSyncTime, ""), errBrowserWalletInvalid) {
			t.Fatal("unconfirmed zero or partial amount accepted")
		}
	}
	if !reflect.DeepEqual(readWalletPrefs(t, s, 1), initial) {
		t.Fatal("rejected sync modified the account")
	}
	if err := s.syncWallet(ctx, "bigmodel", "", key, true, balances, walletSyncTime.Add(time.Hour), ""); err != nil {
		t.Fatal(err)
	}
	readWalletPrefs(t, s, 2)
}

func TestBrowserWalletPreferenceGuards(t *testing.T) {
	ctx := context.Background()
	a := walletAccount("bigmodel")
	s := browserBalanceFixture(t, a)
	p := readWalletPrefs(t, s, 0)
	p.Accounts[0].Wallet.EmailState = "unbound"
	if err := s.validWalletEdits(ctx, p); err != nil || !p.valid() {
		t.Fatal("manual unbound status blocked")
	}
	key := strings.Repeat("a", 64)
	p.Accounts[0].Wallet.BrowserKey = key
	if !errors.Is(s.validWalletEdits(ctx, p), errBrowserWalletMismatch) {
		t.Fatal("regular editor forged binding")
	}
	if err := s.syncWallet(ctx, "bigmodel", "", key, true, a.Wallet.Balances, walletSyncTime, a.ID); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.validWalletEdits(ctx, p), sql.ErrNoRows) {
		t.Fatal("stale manual edit accepted")
	}
	for _, patch := range []func(*Wallet){
		func(w *Wallet) { w.EmailState = "" },
		func(w *Wallet) { w.BrowserKey = strings.Repeat("b", 64) },
		func(w *Wallet) { w.At++ },
		func(w *Wallet) { w.Balances[0].Paid = walletAmount(4) },
	} {
		p := readWalletPrefs(t, s, 1)
		patch(p.Accounts[0].Wallet)
		if !errors.Is(s.validWalletEdits(ctx, p), errBrowserWalletMismatch) {
			t.Fatal("manual edit forged identity or synchronized amounts")
		}
	}
	p = readWalletPrefs(t, s, 1)
	p.Accounts[0].Alias = "new alias"
	if err := s.validWalletEdits(ctx, p); err != nil {
		t.Fatal(err)
	}
	p.Accounts[0].Wallet.Balances[0].Paid = walletAmount(4)
	p.Accounts[0].Wallet.Synced = false
	if err := s.validWalletEdits(ctx, p); err != nil {
		t.Fatal(err)
	}
	p.Accounts[0].Wallet = nil
	if err := s.validWalletEdits(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER collide BEFORE UPDATE OF payload ON preferences BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.syncWallet(ctx, "bigmodel", "", key, true, a.Wallet.Balances, walletSyncTime.Add(time.Hour), ""), sql.ErrNoRows) {
		t.Fatal("conflicting preference update was not detected")
	}
	readWalletPrefs(t, s, 1)
}

func TestBrowserWalletCannotReuseIdentity(t *testing.T) {
	ctx := context.Background()
	a, b := walletAccount("gemini"), walletAccount("gemini")
	key := strings.Repeat("b", 64)
	b.ID, b.Wallet.Owner = "another", "another"
	a.Email, b.Email = "test@example.invalid", "test@example.invalid"
	a.Wallet.BrowserKey, b.Wallet.BrowserKey = key, key
	duplicate := Preferences{Accounts: []Account{a, b}}
	if duplicate.valid() || browserWalletAccount(duplicate, "gemini", key, "") != nil {
		t.Fatal("a repeated billing identity must not select a winner")
	}
	b.Wallet.BrowserKey = ""
	s := browserBalanceFixture(t, a, b)
	if !errors.Is(s.syncWallet(ctx, "gemini", a.Email, key, false, a.Wallet.Balances, walletSyncTime, b.ID), errBrowserWalletMismatch) {
		t.Fatal("a different account took ownership of an existing key")
	}
	s.UseCacheOnly()
	if err := s.syncWallet(ctx, "gemini", a.Email, key, false, a.Wallet.Balances, walletSyncTime, ""); err == nil {
		t.Fatal("cache-only service allowed a sync")
	}
	readWalletPrefs(t, s, 0)
}

// Emulate a direct balance commit after its network call, with a Gemini
// result arriving while it holds the shared preference revision.
func TestGeminiAndDirectCommits(t *testing.T) {
	a := Account{ID: "a", Alias: "Dev", Type: "api", Tag: "dev", Provider: "DeepSeek", Currency: "CNY", Balance: walletAmount(8)}
	google := walletAccount("gemini")
	s := browserBalanceFixture(t, a, google)
	q := memberSync(t, t.Context(), s, &walletSyncTime, QuotaReader{})
	q.SetDeepSeekReader(noPiPrompt, func(context.Context, []byte) ([]WalletBalance, error) { return demoBalances(), nil })
	d := q.direct
	before, err := s.preferences(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	started, done := make(chan struct{}), make(chan error, 1)
	d.mu.Lock()
	go func() {
		close(started)
		update := []WalletBalance{{Currency: "USD", Paid: walletAmount(86), Grant: walletAmount(20)}}
		done <- q.browser.commitWallet(t.Context(), "gemini", "person@example.invalid", strings.Repeat("a", 64), false, update, walletSyncTime, google.ID)
	}()
	<-started
	select {
	case err := <-done:
		d.mu.Unlock()
		t.Fatalf("website raced a direct commit: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	_, err = s.saveDirectWallet(t.Context(), before, a, demoBalances(), walletSyncTime, "", false)
	d.mu.Unlock()
	if browserErr := <-done; err != nil || browserErr != nil {
		t.Fatalf("commit failed: %v %v", err, browserErr)
	}
	after := readWalletPrefs(t, s, before.Revision+2)
	if !after.Accounts[0].Wallet.Direct || !after.Accounts[1].Wallet.Synced || *after.Accounts[1].Wallet.Balances[0].Paid != 86 {
		t.Fatal("lost a wallet update")
	}
}
