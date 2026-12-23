package local

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	errBalanceDenied  = errors.New("余额查询授权不可用，请重新连接")
	errBalanceTimeout = errors.New("余额查询超时")
	errBalanceRead    = errors.New("暂时无法读取余额")
	deepSeekDecimal   = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,6})?$`)
)

// ReadDeepSeekBalance only uses an explicitly supplied, in-memory credential.
// The caller owns key. The balance response does not identify its owner.
func ReadDeepSeekBalance(ctx context.Context, key []byte) ([]WalletBalance, error) {
	return readDeepSeekBalance(ctx, key, walletTransport())
}

func walletTransport() *http.Transport {
	return &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10}
}

func readDeepSeekBalance(ctx context.Context, key []byte, rt http.RoundTripper) ([]WalletBalance, error) {
	return readWalletReport(ctx, key, rt, "deepseek")
}

func readWalletReport(ctx context.Context, key []byte, rt http.RoundTripper, source string) ([]WalletBalance, error) {
	var url string
	var parse func([]byte) ([]WalletBalance, error)
	switch source {
	case "deepseek":
		url, parse = "https://api.deepseek.com/user/balance", parseDeepSeekBalance
	case "bigmodel":
		url, parse = "https://open.bigmodel.cn/api/biz/account/query-customer-account-report", parseBigModelBalance
	default:
		return nil, errBalanceRead
	}
	if ctx.Err() != nil || mismatchedKey(source, key) || len(key) == 0 || len(key) > 512 {
		return nil, errBalanceRead
	}
	for _, b := range key {
		if b < 0x21 || b > 0x7e {
			return nil, errBalanceRead
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errBalanceRead
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+string(key))
	timeout := 8 * time.Second
	if source == "bigmodel" {
		// The mainland report can take over eight seconds. Allow a slower
		// response within one GET rather than sending an extra request.
		timeout = 16 * time.Second
	}
	client := &http.Client{Transport: rt, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, errBalanceTimeout
	}
	if err != nil {
		return nil, errBalanceRead
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden, http.StatusUnauthorized:
		return nil, errBalanceDenied
	default:
		return nil, errBalanceRead
	}
	const maxSize = 16 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, errBalanceTimeout
	}
	if err != nil || len(data) > maxSize || ctx.Err() != nil {
		return nil, errBalanceRead
	}
	return parse(data)
}

// Reconcile the three wire amounts as millionths before conversion to the
// dashboard's numeric type. Do not round invalid precision or mix currencies.
func deepSeekMicros(amount string) (int64, bool) {
	if !deepSeekDecimal.MatchString(amount) {
		return 0, false
	}
	whole, fraction, _ := strings.Cut(amount, ".")
	n, err := strconv.ParseInt(whole+fraction+strings.Repeat("0", 6-len(fraction)), 10, 64)
	return n, err == nil
}

func parseDeepSeekBalance(data []byte) ([]WalletBalance, error) {
	var wire struct {
		Available *bool `json:"is_available"`
		Infos     []struct {
			Currency string `json:"currency"`
			Total    string `json:"total_balance"`
			Paid     string `json:"topped_up_balance"`
			Grant    string `json:"granted_balance"`
		} `json:"balance_infos"`
	}
	if json.Unmarshal(data, &wire) != nil || wire.Available == nil || len(wire.Infos) == 0 || len(wire.Infos) > 2 {
		return nil, errBalanceRead
	}
	out := make([]WalletBalance, 0, len(wire.Infos))
	seen := map[string]bool{}
	value := func(n int64) *float64 { v := float64(n) / 1e6; return &v }
	for _, item := range wire.Infos {
		total, tOK := deepSeekMicros(item.Total)
		paid, pOK := deepSeekMicros(item.Paid)
		grant, gOK := deepSeekMicros(item.Grant)
		if (item.Currency != "CNY" && item.Currency != "USD") || seen[item.Currency] || !tOK || !pOK || !gOK || total != paid+grant {
			return nil, errBalanceRead
		}
		seen[item.Currency] = true
		out = append(out, WalletBalance{Currency: item.Currency, Total: value(total), Paid: value(paid), Grant: value(grant)})
	}
	return out, nil
}
