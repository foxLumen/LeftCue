package local

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type balanceTransport func(*http.Request) (*http.Response, error)

func (f balanceTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

const fixtureBalance = `{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"0.300001","granted_balance":"0.100001","topped_up_balance":"0.20"},{"currency":"USD","total_balance":"0","granted_balance":"0.00","topped_up_balance":"0"}]}`

func TestDeepSeekBalanceRequest(t *testing.T) {
	key := []byte("fixture")
	called := 0
	rt := balanceTransport(func(r *http.Request) (*http.Response, error) {
		called++
		if r.Method != "GET" || r.URL.String() != "https://api.deepseek.com/user/balance" || r.Body != nil ||
			r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("Accept") != "application/json" ||
			len(r.Cookies()) > 0 {
			t.Fatal("unexpected destination, method or headers")
		}
		if _, ok := r.Context().Deadline(); !ok {
			t.Fatal("missing deadline")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(fixtureBalance))}, nil
	})
	b, err := readDeepSeekBalance(context.Background(), key, rt)
	if err != nil || called != 1 || len(b) != 2 || b[0].Currency != "CNY" || *b[0].Total != 0.300001 || *b[0].Grant != 0.100001 || *b[0].Paid != 0.2 ||
		b[1].Currency != "USD" || *b[1].Total != 0 || *b[1].Paid != 0 || *b[1].Grant != 0 || b[1].NoGrants || b[0].GrantUntil != "" {
		t.Fatal("incomplete balance")
	}
	zero := `{"is_available":false,"balance_infos":[{"currency":"CNY","total_balance":"0","granted_balance":"0","topped_up_balance":"0"}]}`
	if b, err := parseDeepSeekBalance([]byte(zero)); err != nil || len(b) != 1 || *b[0].Paid != 0 {
		t.Fatal("explicit zero was lost")
	}
}

func TestDeepSeekBalanceRejectsInvalid(t *testing.T) {
	for _, bad := range []string{"-1", "9999999999", "1e0", "NaN", "0.3000010", "0.300002", ".3", "0.", "+0.300001", " 0.300001"} {
		if b, err := parseDeepSeekBalance([]byte(strings.Replace(fixtureBalance, "0.300001", bad, 1))); err == nil || b != nil {
			t.Fatal("invalid or inconsistent decimal accepted")
		}
	}
	for _, raw := range []string{"", "{}", "null", fixtureBalance + "{}", `{"is_available":false,"balance_infos":[]}`,
		strings.Replace(fixtureBalance, "USD", "CNY", 1), strings.Replace(fixtureBalance, "USD", "EUR", 1),
		strings.Replace(fixtureBalance, "true", "null", 1), strings.Replace(fixtureBalance, "granted_balance", "omitted", 1),
		strings.Replace(fixtureBalance, `"0.20"`, "0.20", 1)} {
		if b, err := parseDeepSeekBalance([]byte(raw)); err == nil || b != nil {
			t.Fatal("invalid snapshot accepted")
		}
	}
}

func TestDeepSeekBalanceFailsClosed(t *testing.T) {
	for _, status := range []int{0, 200, 301, 307, 401, 403, 429, 503} {
		calls := 0
		rt := balanceTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if calls != 1 {
				t.Fatal("request followed a redirect")
			}
			if status == 0 {
				return nil, errors.New("fixture")
			}
			return &http.Response{StatusCode: status, Header: http.Header{"Location": {"https://example.invalid/"}},
				Body: io.NopCloser(strings.NewReader(fixtureBalance + strings.Repeat(" ", 1<<17)))}, nil
		})
		b, err := readDeepSeekBalance(context.Background(), []byte("fixture"), rt)
		if calls != 1 || b != nil || err == nil || errors.Is(err, errBalanceDenied) != (status == 401 || status == 403) || strings.Contains(err.Error(), "fixture") {
			t.Fatalf("unexpected failure handling for status %d", status)
		}
	}
	rt := balanceTransport(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected network request"); return nil, nil })
	for _, key := range []string{"", "a\nb", " a", "a\x00", strings.Repeat("a", 513)} {
		if _, err := readDeepSeekBalance(context.Background(), []byte(key), rt); err == nil {
			t.Fatal("invalid authorization accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := readDeepSeekBalance(ctx, []byte("fixture"), rt); err == nil {
		t.Fatal("cancellation not honored")
	}
}

func TestWalletTimeoutIsNotRevocation(t *testing.T) {
	for _, source := range []string{"deepseek", "bigmodel"} {
		calls := 0
		_, err := readWalletReport(context.Background(), []byte("fixture"), balanceTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			return nil, context.DeadlineExceeded
		}), source)
		if err != errBalanceTimeout || calls != 1 {
			t.Fatal("timeout should be redacted, classified, and never replayed")
		}
	}
}
