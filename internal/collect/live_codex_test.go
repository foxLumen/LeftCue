package collect

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCodexQuotaSnapshot(t *testing.T) {
	const raw = `{
		"accountId":"private-account",
		"rateLimits":{"limitId":"codex","planType":"plus","primary":{"usedPercent":15,"windowDurationMins":300,"resetsAt":1200},"credits":{"balance":"12.50","unlimited":false}},
		"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":15,"windowDurationMins":300,"resetsAt":1200},"secondary":{"usedPercent":100,"windowDurationMins":10080,"resetsAt":650000}},"codex_spark":{"primary":{"usedPercent":0,"windowDurationMins":30}}},
		"rateLimitResetCredits":{"availableCount":5,"credits":[
			{"id":"private-1","resetType":"codexRateLimits","status":"available","expiresAt":3000},
			{"id":"private-1","resetType":"codexRateLimits","status":"available","expiresAt":3000},
			{"id":"private-2","status":"available","expiresAt":2000},
			{"id":"private-3","status":"available","expiresAt":3000},
			{"id":"private-4","status":"redeemed","expiresAt":4000},
			{"id":"private-5","status":"available","expiresAt":null},
			{"id":"private-6","status":"available","expiresAt":500}
		]}
	}`
	q, err := parseCodexQuota([]byte(raw), 1000)
	if err != nil || q.ID != "codex-"+Hash("codex-account", "private-account") || q.Source != "codex" || q.Provider != "ChatGPT" ||
		q.Unidentified || q.Tier != "plus" || q.At != 1000 || q.Credits == nil || *q.Credits != 12.5 || q.Until != 0 || q.Renewal != "" {
		t.Fatal("incorrect account projection")
	}
	if !reflect.DeepEqual(q.Limits, []Limit{{Name: "5 小时", Left: 85, Reset: 1200}, {Name: "7 天", Left: 0, Reset: 650000}, {Name: "codex_spark · 30 分钟", Left: 100}}) {
		t.Fatalf("bad windows %+v", q.Limits)
	}
	if q.CardCount == nil || *q.CardCount != 5 || !q.Partial || !reflect.DeepEqual(q.Cards, []ResetBatch{{Count: 1, Expires: 2000}, {Count: 2, Expires: 3000}}) {
		t.Fatalf("bad card batches %+v", q.Cards)
	}
	data, err := json.Marshal(q)
	if err != nil || strings.Contains(string(data), "private") {
		t.Fatal("leaked account or card identity")
	}
}

func TestCodexQuotaCountAndBalance(t *testing.T) {
	tierOnly, err := parseCodexQuota([]byte(`{"rateLimits":{"planType":"plus"}}`), 100)
	if err != nil || tierOnly.Tier != "plus" || !tierOnly.Partial || tierOnly.CardCount != nil || tierOnly.Credits != nil {
		t.Fatal("lost available plan or invented missing quota data")
	}
	for _, tc := range []struct {
		cards   string
		want    int
		partial bool
	}{
		{`{"availableCount":0,"credits":[]}`, 0, false},
		{`{"availableCount":2,"credits":null}`, 2, true},
		{`{"availableCount":1,"credits":[{"status":"available","expiresAt":200}]}`, 1, false},
		{`null`, -1, true},
	} {
		raw := `{"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":0},"credits":{"balance":"0"}}},"rateLimitResetCredits":` + tc.cards + `}`
		q, err := parseCodexQuota([]byte(raw), 100)
		if err != nil || q.ID != "codex-current" || !q.Unidentified || q.Partial != tc.partial || q.Credits == nil || *q.Credits != 0 ||
			(tc.want < 0) != (q.CardCount == nil) || q.CardCount != nil && *q.CardCount != tc.want {
			t.Fatalf("count-only or zero balance not preserved %+v", q)
		}
	}
	for _, balance := range []string{`{"balance":null}`, `{"balance":"NaN"}`, `{"balance":"2","unlimited":true}`} {
		raw := `{"rateLimits":{"primary":{"usedPercent":8},"credits":` + balance + `}}`
		q, err := parseCodexQuota([]byte(raw), 100)
		if err != nil || q.Credits != nil {
			t.Fatal("invented a balance")
		}
	}
}

func TestCodexDirect(t *testing.T) {
	for _, scenario := range []string{"ok", "no cards", "no details", "rotated", "mismatch", "different member", "wrong workspace", "expired", "mode", "symlink", "perms", "denied", "cancelled"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "auth.json")
			stamp := time.Now().Unix() + 3600
			if scenario == "expired" {
				stamp = 1
			}
			mode := "chatgpt"
			if scenario == "mode" {
				mode = "apikey"
			}
			workspace := "work"
			if scenario == "wrong workspace" {
				workspace = "mismatch"
			}
			subject := "member"
			write := func() {
				claims, _ := json.Marshal(map[string]any{"https://api.openai.com/auth": map[string]any{"chatgpt_user_id": subject, "chatgpt_account_id": workspace}, "exp": stamp, "test": scenario, "instance": time.Now().UnixNano(), "https://api.openai.com/profile": map[string]any{"email": "test@example.invalid"}})
				data, _ := json.Marshal(map[string]any{"auth_mode": mode, "tokens": map[string]any{"account_id": "work", "access_token": "mock." + base64.RawURLEncoding.EncodeToString(claims) + ".dummy", "refresh_token": "never"}, "OPENAI_API_KEY": "never"})
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			write()
			switch scenario {
			case "symlink":
				if os.Rename(path, path+"-other") != nil || os.Symlink(path+"-other", path) != nil {
					t.Fatal("fixture")
				}
			case "perms":
				if os.Chmod(path, 0644) != nil {
					t.Fatal("fixture")
				}
			}
			calls := 0
			rt := quotaTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Header.Get("ChatGPT-Account-Id") != "work" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer mock.") {
					t.Error("wrong login")
				}
				if calls == 2 {
					if !strings.HasSuffix(r.URL.Path, "rate-limit-reset-credits") {
						t.Error("unexpected request")
					}
					if scenario == "no details" {
						return quotaResponse(503, "never"), nil
					}
					return quotaResponse(200, `{"available_count":1,"credits":[{"id":"c","reset_type":"codex_rate_limits","status":"available","expires_at":"2098-01-01T00:00:00Z"}]}`), nil
				}
				if scenario == "rotated" {
					subject = "new"
					write()
				}
				if scenario == "denied" {
					return quotaResponse(401, "never"), nil
				}
				raw := `{"account_id":"work","user_id":"member","plan_type":"plus","rate_limit_reset_credits":{"available_count":1}}`
				if scenario == "different member" {
					raw = strings.Replace(raw, "member", "other", 1)
				}
				if scenario == "mismatch" {
					raw = strings.Replace(raw, "work", "other", 1)
				}
				if scenario == "no cards" {
					raw = strings.Replace(raw, "1", "0", 1)
				}
				return quotaResponse(200, raw), nil
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if scenario == "cancelled" {
				cancel()
			}
			q, err := codexQuotaHTTP(ctx, dir, rt)
			switch scenario {
			case "ok", "no cards", "no details":
				if err != nil || q.Email != "test@example.invalid" || q.CardCount == nil || q.ID != "codex-"+Hash("codex-account", "work", "member") || (len(q.Cards) == 1) != (scenario == "ok") || (calls == 2) != (scenario != "no cards") {
					t.Fatal("wrong projection", err, calls)
				}
			case "rotated", "mismatch", "different member", "denied":
				if !errors.Is(err, errCodexQuota) || calls != 1 {
					t.Error("identity or status", err, calls)
				}
			default:
				if err == nil || calls != 0 {
					t.Error("invalid login accepted", calls)
				}
			}
		})
	}
}
