package collect

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Every credential is scoped to a single first-party service. No request
// target, headers, command line or login material comes from dashboard input.
type quotaEndpoint uint8

const (
	cursorPeriod quotaEndpoint = iota
	codexUsageEndpoint
	codexCards
)

var (
	errQuotaLogin = errors.New("当前登录不可用")
	errQuotaRead  = errors.New("额度暂时无法读取")
)

// Remember only an in-process fingerprint for a rejected login per
// operation. A denial of card details must not disable the usage summary.
// A different session can be used immediately. Nothing is persisted.
type quotaTransport struct {
	mu     sync.Mutex
	denied [codexCards + 1][sha256.Size]byte
}

var directQuotas quotaTransport

func quotaRead(ctx context.Context, transport http.RoundTripper, op quotaEndpoint, access, workspace string) ([]byte, error) {
	return directQuotas.read(ctx, transport, op, access, workspace)
}

func (t *quotaTransport) read(ctx context.Context, transport http.RoundTripper, op quotaEndpoint, access, workspace string) ([]byte, error) {
	if len(access) == 0 || len(access) > 32<<10 || strings.ContainsAny(access, " \t\n\r") {
		return nil, errQuotaLogin
	}
	var url string
	var body io.Reader
	method := http.MethodGet
	switch op {
	case cursorPeriod:
		if workspace != "" {
			return nil, errQuotaLogin
		}
		url = "https://api2.cursor.sh/aiserver.v1.DashboardService/GetCurrentPeriodUsage"
		method, body = http.MethodPost, strings.NewReader("{}")
	case codexUsageEndpoint, codexCards:
		if workspace == "" || len(workspace) > 256 || strings.ContainsAny(workspace, " \t\n\r") {
			return nil, errQuotaLogin
		}
		url = "https://chatgpt.com/backend-api/wham/usage"
		if op == codexCards {
			url = "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits"
		}
	default:
		return nil, errQuotaRead
	}
	fingerprint := sha256.Sum256([]byte(access))
	t.mu.Lock()
	denied := t.denied[op] == fingerprint
	t.mu.Unlock()
	if denied {
		return nil, errQuotaLogin
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, errQuotaRead
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Accept", "application/json")
	if op == cursorPeriod {
		req.Header.Set("Connect-Protocol-Version", "1")
		req.Header.Set("Content-Type", "application/json")
	} else {
		req.Header.Set("ChatGPT-Account-Id", workspace)
	}
	client := &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errQuotaRead
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		t.mu.Lock()
		t.denied[op] = fingerprint
		t.mu.Unlock()
		return nil, errQuotaLogin
	default:
		return nil, errQuotaRead
	}
	const maxResponse = 256 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(data) == 0 || len(data) > maxResponse {
		return nil, errQuotaRead
	}
	return data, nil
}
