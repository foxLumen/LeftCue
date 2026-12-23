package collect

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type quotaTrip func(*http.Request) (*http.Response, error)

func (f quotaTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func quotaResponse(status int, body string) *http.Response {
	return &http.Response{Header: make(http.Header), StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}
func TestQuotaRequestBoundary(t *testing.T) {
	for _, tc := range []struct {
		op                     quotaEndpoint
		workspace, url, method string
	}{
		{cursorPeriod, "", "https://api2.cursor.sh/aiserver.v1.DashboardService/GetCurrentPeriodUsage", "POST"},
		{codexUsageEndpoint, "account", "https://chatgpt.com/backend-api/wham/usage", "GET"},
		{codexCards, "account", "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits", "GET"},
	} {
		called := 0
		rt := quotaTrip(func(r *http.Request) (*http.Response, error) {
			called++
			if r.Method != tc.method || r.URL.String() != tc.url || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "Bearer mock-login" || r.Header.Get("ChatGPT-Account-Id") != tc.workspace {
				t.Error("request outside fixed origin or wrong bearer scope")
			}
			if tc.op == cursorPeriod {
				data, _ := io.ReadAll(r.Body)
				if string(data) != "{}" || r.Header.Get("connect-protocol-version") != "1" {
					t.Error("wrong dashboard query")
				}
			}
			return quotaResponse(200, "{}"), nil
		})
		if data, err := new(quotaTransport).read(context.Background(), rt, tc.op, "mock-login", tc.workspace); err != nil || string(data) != "{}" || called != 1 {
			t.Error("request failed", err)
		}
	}
}
func TestQuotaRequestFailsClosed(t *testing.T) {
	for _, code := range []int{0, 307, 401, 403, 429, 500, 200} {
		called := 0
		rt := quotaTrip(func(*http.Request) (*http.Response, error) {
			called++
			if code == 0 {
				return nil, errors.New("private")
			}
			r := quotaResponse(code, strings.Repeat("private", 200000))
			r.Header.Set("Location", "https://other.invalid")
			return r, nil
		})
		data, err := new(quotaTransport).read(context.Background(), rt, cursorPeriod, "test", "")
		if len(data) != 0 || called != 1 || err == nil || strings.Contains(err.Error(), "private") || (err == errQuotaLogin) != (code == 401 || code == 403) {
			t.Fatal("unexpected redirection, rejection or error leak")
		}
	}
	rt := quotaTrip(func(*http.Request) (*http.Response, error) { t.Fatal("invalid request sent"); return nil, nil })
	for _, tc := range []struct {
		op              quotaEndpoint
		auth, workspace string
	}{{100, "ok", ""}, {codexUsageEndpoint, "ok", ""}, {cursorPeriod, "ok", "wrong"}, {codexCards, "", "known"}, {cursorPeriod, "a\nb", ""}} {
		if _, err := quotaRead(context.Background(), rt, tc.op, tc.auth, tc.workspace); err == nil {
			t.Error("invalid input accepted")
		}
	}
}

func TestQuotaDenialScope(t *testing.T) {
	for _, status := range []int{401, 403} {
		var q quotaTransport
		calls := 0
		rt := quotaTrip(func(*http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				return quotaResponse(status, "denied"), nil
			}
			return quotaResponse(200, "{}"), nil
		})
		for i, e := range []struct {
			op     quotaEndpoint
			access string
			want   int
		}{
			{codexCards, "old", 1}, {codexCards, "old", 1}, {codexUsageEndpoint, "old", 2}, {codexCards, "new", 3},
		} {
			_, err := q.read(context.Background(), rt, e.op, e.access, "workspace")
			if calls != e.want || (err == errQuotaLogin) != (i < 2) {
				t.Fatal("incorrect denial scope", status, i, calls)
			}
		}
	}
}
