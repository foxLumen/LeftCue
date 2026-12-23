package local

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

const reportSample = `{"success":true,"code":200,"data":{"balance":8.876543211,"availableBalance":8.876543211,"frozenBalance":0E-9,"rechargeAmount":100,"giveAmount":75,"totalSpendAmount":166.123456789}}`

func TestBigModelBalance(t *testing.T) {
	for _, code := range []int{200, 301, 401, 403, 429, 500} {
		calls := 0
		rt := balanceTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.String() != "https://open.bigmodel.cn/api/biz/account/query-customer-account-report" || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer example.test" || len(r.Cookies()) != 0 || r.Body != nil {
				t.Fatal("wrong request")
			}
			return &http.Response{StatusCode: code, Header: http.Header{"Location": {"https://example.invalid"}}, Body: io.NopCloser(strings.NewReader(reportSample))}, nil
		})
		amounts, err := readWalletReport(context.Background(), []byte("example.test"), rt, "bigmodel")
		if calls != 1 || (err == nil) != (code == 200) || (err == errBalanceDenied) != (code == 401 || code == 403) {
			t.Fatal("unexpected status", code)
		}
		if code == 200 {
			if len(amounts) != 1 {
				t.Fatal("wrong report")
			}
			a := amounts[0]
			if a.RechargeTotal == nil || *a.RechargeTotal != 100 || a.GiftTotal == nil || *a.GiftTotal != 75 || a.SpendTotal == nil || *a.SpendTotal != 166.123457 {
				t.Fatal("incorrect cumulative totals")
			}
			if a.Currency != "CNY" || *a.Total != 8.876543 || *a.Available != 8.876543 || *a.Frozen != 0 || a.Grant != nil || a.Paid != nil {
				t.Fatal("lifetime totals used as current money")
			}
		}
	}
	for _, bad := range []string{`{}`, strings.Replace(reportSample, "200", "500", 1), strings.Replace(reportSample, "true", "false", 1), strings.Replace(reportSample, "0E-9", "-1", 1), strings.Replace(reportSample, "0E-9", "null", 1), strings.Replace(reportSample, "availableBalance", "other", 1)} {
		if got, err := parseBigModelBalance([]byte(bad)); err == nil || got != nil {
			t.Fatal("accepted malformed report")
		}
	}
	for _, tc := range []struct{ site, key string }{{"bigmodel", "sk-fake"}, {"deepseek", "foo.bar"}, {"bigmodel", "AIza-test"}, {"example", "key"}} {
		_, err := readWalletReport(context.Background(), []byte(tc.key), balanceTransport(func(*http.Request) (*http.Response, error) {
			t.Fatal("provider mismatch went to network")
			return nil, nil
		}), tc.site)
		if err == nil {
			t.Fatal("provider mismatch")
		}
	}
}

func TestDirectTwoWallets(t *testing.T) {
	b := testBridge(t)
	ds, bm := walletAccount("deepseek"), walletAccount("bigmodel")
	ds.Wallet.At, bm.Wallet.At = b.now.Unix()-60, b.now.Unix()-60
	raw, _ := json.Marshal(Preferences{Accounts: []Account{ds, bm}})
	b.call("PUT", "/api/accounts", grokTestOrigin, string(raw), 200)
	av, bv := &fakeWallet{items: map[string][]byte{}}, &fakeWallet{items: map[string][]byte{}}
	var pc, dc, bc int
	attach := func() {
		b.live.SetDeepSeekReader(func(context.Context, string) ([]byte, error) { pc++; return []byte("fixtureDsOnly"), nil }, func(_ context.Context, key []byte) ([]WalletBalance, error) {
			if string(key) != "fixtureDsOnly" {
				t.Error("wrong DS key")
			}
			dc++
			return []WalletBalance{{Currency: "CNY", Total: walletAmount(8), Paid: walletAmount(7), Grant: walletAmount(1)}, {Currency: "USD", Total: walletAmount(0), Paid: walletAmount(0), Grant: walletAmount(0)}}, nil
		})
		b.live.SetBigModelReader(func(context.Context, string) ([]byte, error) { pc++; return []byte("fixtureBm.Only"), nil }, func(_ context.Context, key []byte) ([]WalletBalance, error) {
			if string(key) != "fixtureBm.Only" {
				t.Error("wrong GLM key")
			}
			bc++
			return parseBigModelBalance([]byte(reportSample))
		})
		b.live.UseBigModelKeychain(bv)
		b.live.UseDeepSeekKeychain(av)
	}
	attach()
	b.directAction("connect", "bigmodel", "unavailable")
	b.directAction("connect", "deepseek", "")
	b.live.Wait()
	b.call("POST", "/api/connect-bigmodel", grokTestOrigin, `{"id":"bigmodel","key":"notallowed"}`, 400)
	b.call("POST", "/api/connect-bigmodel", grokTestOrigin, `{"id":"bigmodel"}`, 200)
	b.live.Wait()
	for _, id := range []string{"deepseek", "bigmodel"} {
		if !b.live.Status().Direct[id].Saved {
			t.Fatal("not saved", id)
		}
	}
	if av.loads != 0 || bv.loads != 0 || pc != 2 || len(av.items) != 1 || len(bv.items) != 1 {
		t.Fatal("unexpected identity lookup")
	}
	q := b.call("GET", "/api/quotas", grokTestOrigin, "", 200)
	if bytes.Contains(q, []byte("fixtureDsOnly")) || bytes.Contains(q, []byte("fixtureBm.Only")) {
		t.Fatal("secret on wire")
	}
	b.restart()
	attach()
	b.now = b.now.Add(6 * time.Minute)
	b.live.schedule(demand{active: map[string]bool{"bigmodel": true}, section: "both"})
	b.live.Wait()
	if dc != 1 || bc != 2 || pc != 2 || av.loads != 0 || bv.loads != 1 {
		t.Fatal("wrong activity", dc, bc, pc, av.loads, bv.loads)
	}
	b.now = b.now.Add(time.Minute)
	b.refreshOne("bigmodel", "")
	b.refreshOne("deepseek", "")
	b.live.Wait()
	if dc != 2 || bc != 3 || pc != 2 {
		t.Fatal("unexpected repeat prompt")
	}
	b.call("POST", "/api/disconnect-bigmodel", grokTestOrigin, `{"id":"bigmodel","grantVersion":"`+b.live.Status().Direct["bigmodel"].GrantVersion+`"}`, 200)
	b.restart()
	attach()
	if !b.live.Status().Direct["deepseek"].Connected || b.live.Status().Direct["bigmodel"].Connected || len(bv.items) != 0 || len(av.items) != 1 {
		t.Fatal("disconnected wrong wallet")
	}
}
