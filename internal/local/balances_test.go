package local

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func walletAmount(n float64) *float64 { return &n }

func walletAccount(source string) Account {
	providers := map[string]string{"deepseek": "DeepSeek", "gemini": "Gemini", "bigmodel": "智谱"}
	w := &Wallet{Source: source, Owner: "team-A", At: 1800000000}
	switch source {
	case "deepseek":
		w.Balances = []WalletBalance{
			{Currency: "CNY", Paid: walletAmount(19), Grant: walletAmount(4.1)},
			{Currency: "USD", Paid: walletAmount(0)},
		}
	case "gemini":
		w.Projects = []string{"project-a", "project-b"}
		w.Balances = []WalletBalance{{
			Currency: "USD", Paid: walletAmount(95.123456), Grant: walletAmount(0), DetailGrant: walletAmount(10),
			PaidUntil: "2028-02-29", GrantUntil: "2030-01-01",
		}}
	case "bigmodel":
		w.Balances = []WalletBalance{{
			Currency: "CNY", Total: walletAmount(8.75), Paid: walletAmount(8), Grant: walletAmount(.75), Frozen: walletAmount(0),
		}}
	}
	return Account{ID: source, Provider: providers[source], Type: "api", Alias: "测试账号", Tag: "个人", Wallet: w,
		Currency: "EUR", Balance: walletAmount(123.45), Spent: walletAmount(6.7)}
}

func TestWalletAmountAndSourceRules(t *testing.T) {
	valid := func(accounts ...Account) bool { return (Preferences{Accounts: accounts}).valid() }
	for _, source := range []string{"deepseek", "gemini", "bigmodel"} {
		if !valid(walletAccount(source)) {
			t.Fatalf("%s rejected valid example", source)
		}
		for _, change := range []func(*Account){
			func(a *Account) { a.Provider = "OpenAI" },
			func(a *Account) { a.Type = "subscription" },
			func(a *Account) { a.Wallet.Source = "unknown" },
			func(a *Account) { a.Wallet.At = 0 },
			func(a *Account) { a.Wallet.At = 1800000000000 },
			func(a *Account) { a.Wallet.Synced = true },
			func(a *Account) { a.Wallet.EmailState = "other" },
			func(a *Account) { a.Wallet.BrowserKey = strings.Repeat("A", 64) },
			func(a *Account) { a.Wallet.Balances = nil },
			func(a *Account) { a.Wallet.Balances = append(a.Wallet.Balances, a.Wallet.Balances[0]) },
			func(a *Account) { a.Wallet.Balances[0].Currency = "EUR" },
			func(a *Account) { a.Wallet.Balances[0].Grant = walletAmount(-1) },
			func(a *Account) { a.Wallet.Balances[0].Grant = walletAmount(.0000001) },
			func(a *Account) { a.Wallet.Balances[0].Grant = walletAmount(1e9) },
			func(a *Account) { a.Wallet.Balances[0].Paid = walletAmount(math.NaN()) },
			func(a *Account) { a.Wallet.Balances[0].Paid = walletAmount(math.Inf(1)) },
			func(a *Account) { a.Wallet.Balances[0].GrantUntil = "2027-02-29" },
			func(a *Account) { a.Wallet.Balances[0].NoGrants = true },
			func(a *Account) { a.Wallet.ConfirmedZero = true },
		} {
			a := walletAccount(source)
			change(&a)
			if valid(a) {
				t.Fatalf("%s accepted invalid account or balance", source)
			}
		}
	}
	ds := walletAccount("deepseek")
	ds.Wallet.Balances = []WalletBalance{{Currency: "CNY", Paid: walletAmount(0), NoGrants: true}}
	if !valid(ds) {
		t.Fatal("explicitly no grants should be distinct from a missing amount")
	}
	ds.Wallet.Balances[0].Grant = walletAmount(0)
	if valid(ds) {
		t.Fatal("no grants cannot be combined with an explicit grant amount, even zero")
	}
	ai := walletAccount("bigmodel")
	ai.Wallet.Balances = []WalletBalance{{Currency: "CNY", Total: walletAmount(0)}}
	if valid(ai) {
		t.Fatal("unconfirmed all-zero snapshot")
	}
	ai.Wallet.ConfirmedZero = true
	if !valid(ai) {
		t.Fatal("confirmed zero refused")
	}
	ai.Wallet.Balances[0].Total = nil
	if valid(ai) {
		t.Fatal("missing amounts must not be treated as zero")
	}
}

func TestWalletExpiryMatchesLocalSnapshotDay(t *testing.T) {
	a := walletAccount("gemini")
	a.Wallet.At = time.Date(2020, 2, 29, 23, 59, 59, 0, time.Local).Unix()
	a.Wallet.Balances[0].PaidUntil = "2020-02-29"
	if !a.Wallet.valid(a.Provider) {
		t.Fatal("a previously valid snapshot should survive subsequent preference edits")
	}
	a.Wallet.At++
	if a.Wallet.valid(a.Provider) {
		t.Fatal("new snapshot accepted an amount that had already expired")
	}
}

func TestWalletProviderBoundaries(t *testing.T) {
	for _, tc := range []struct {
		source string
		patch  func(*Wallet)
	}{
		{"deepseek", func(w *Wallet) { w.Projects = []string{"extra"} }},
		{"deepseek", func(w *Wallet) { w.EmailState = "unbound" }},
		{"deepseek", func(w *Wallet) { w.Balances[0].Paid = nil }},
		{"deepseek", func(w *Wallet) { w.Balances[0].Total = walletAmount(1) }},
		{"deepseek", func(w *Wallet) { w.Balances[0].Frozen = walletAmount(2) }},
		{"deepseek", func(w *Wallet) { w.Balances[0].PaidUntil = "2030-01-01" }},
		{"deepseek", func(w *Wallet) { w.Balances[0].DetailGrant = walletAmount(0) }},
		{"gemini", func(w *Wallet) { w.Projects = []string{"demo", "DEMO"} }},
		{"gemini", func(w *Wallet) { w.EmailState = "unbound" }},
		{"gemini", func(w *Wallet) { w.Projects = []string{"bad\nname"} }},
		{"gemini", func(w *Wallet) { w.Balances[0].Currency = "CNY" }},
		{"gemini", func(w *Wallet) { w.Balances[0].Paid, w.Balances[0].PaidUntil = nil, "" }},
		{"gemini", func(w *Wallet) { w.Balances[0].Total = walletAmount(100) }},
		{"gemini", func(w *Wallet) { w.Balances[0].Frozen = walletAmount(0) }},
		{"gemini", func(w *Wallet) { w.Balances[0].PaidUntil = "2030-2-01" }},
		{"gemini", func(w *Wallet) { w.Balances[0].Grant = nil }},
		{"gemini", func(w *Wallet) { w.Balances[0].Grant, w.Balances[0].GrantUntil = nil, "" }},
		{"bigmodel", func(w *Wallet) { w.Projects = []string{"extra"} }},
		{"bigmodel", func(w *Wallet) { w.Balances[0].Total = nil }},
		{"bigmodel", func(w *Wallet) { w.Balances[0].Currency = "USD" }},
		{"bigmodel", func(w *Wallet) { w.Balances[0].PaidUntil = "2030-01-01" }},
		{"bigmodel", func(w *Wallet) { w.Balances[0].DetailGrant = walletAmount(0) }},
	} {
		a := walletAccount(tc.source)
		tc.patch(a.Wallet)
		if a.Wallet.valid(a.Provider) {
			t.Fatalf("%s accepted a foreign or malformed field", tc.source)
		}
	}
	for _, owner := range []string{"", "  ", "bad\tname", strings.Repeat("a", 65), "sk-test", "ABC123-ABC123-ABC123"} {
		a := walletAccount("gemini")
		a.Wallet.Owner = owner
		if a.Wallet.valid(a.Provider) {
			t.Fatal("invalid owner")
		}
	}
}

func TestWalletHTTPIsolatedRoundTrip(t *testing.T) {
	s := openTest(t)
	h := s.Handler(grokTestHost, fstest.MapFS{}, func() bool { return false })
	call := func(method, path, body string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, grokTestOrigin+path, strings.NewReader(body))
		r.Header.Set("Origin", grokTestOrigin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-LeftCue", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got HTTP %d, want %d", method, path, w.Code, want)
		}
		return w.Body.Bytes()
	}
	put := func(status int, revision int64, accounts ...Account) {
		t.Helper()
		value := Preferences{Revision: revision, Accounts: accounts}
		b, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		raw := call(http.MethodPut, "/api/accounts", string(b), status)
		if status == 200 {
			var result Preferences
			value.Revision++
			if json.Unmarshal(raw, &result) != nil || !reflect.DeepEqual(result, value) {
				t.Fatal("wallet or manual amount changed in PUT response")
			}
		}
	}
	ds, gem, big := walletAccount("deepseek"), walletAccount("gemini"), walletAccount("bigmodel")
	// A label can be reused across services. Projects on a single billing
	// account must not create independent copies of the same credit balance.
	other := walletAccount("gemini")
	other.ID, other.Wallet.Owner, other.Wallet.Projects = "second", "TEAM-a", []string{"different"}
	put(400, 0, gem, other)
	forged := walletAccount("gemini")
	forged.Wallet.BrowserKey = strings.Repeat("1", 64)
	put(400, 0, forged)
	put(200, 0, ds, gem, big)
	put(409, 0, ds, gem, big)
	var state struct {
		Preferences Preferences `json:"preferences"`
	}
	if json.Unmarshal(call(http.MethodGet, "/api/state", "", 200), &state) != nil ||
		!reflect.DeepEqual(state.Preferences, Preferences{Revision: 1, Accounts: []Account{ds, gem, big}}) {
		t.Fatal("snapshot lost missing/zero distinction, added credits or changed manual amounts")
	}
	changed := walletAccount("gemini")
	changed.Wallet.Owner = "another"
	put(400, 1, ds, changed, big)
	put(400, 1, ds, other, big)
	bad := walletAccount("bigmodel")
	bad.Wallet.Balances[0].Grant = walletAmount(-1)
	put(400, 1, ds, gem, bad)
	unknown := `{"revision":1,"accounts":[{"id":"test","alias":"test","type":"api","currency":"USD","provider":"Gemini","wallet":{"source":"gemini","owner":"extra","at":1800000000,"balances":[{"currency":"USD","paid":1,"extra":1}]}}]}`
	call(http.MethodPut, "/api/accounts", unknown, 400)
	if current, err := s.preferences(context.Background()); err != nil || !reflect.DeepEqual(current, state.Preferences) {
		t.Fatal("rejected request modified preferences")
	}
	gem.Alias, gem.Wallet.Owner = "新别名", "TEAM-a"
	gem.Email = "demo@example.invalid"
	gem.Wallet.At++
	gem.Wallet.Balances[0].Paid = walletAmount(10)
	put(200, 1, big, gem, ds)
	gem.Email = ""
	put(400, 2, big, gem, ds)
	gem.Email = "second@example.invalid"
	put(400, 2, big, gem, ds)
	gem.Email, gem.Tag = "DEMO@example.invalid", "测试"
	put(200, 2, big, gem, ds)
	gem.Email = "second@example.invalid"
	gem.Wallet = nil
	put(200, 3, big, gem, ds)
	if current, err := s.preferences(context.Background()); err != nil || !reflect.DeepEqual(current.Accounts[1], gem) {
		t.Fatal("clearing a wallet lost the manual balance or spent amount")
	}
	put(200, 4, big, changed, ds)
}
