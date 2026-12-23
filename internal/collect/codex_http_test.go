package collect

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCodexHTTPVerifiedQuota(t *testing.T) {
	now := time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC)
	const usage = `{
		"account_id":"workspace-1","user_id":"private-member","plan_type":"prolite",
		"rate_limit":{"primary_window":{"used_percent":20.5,"limit_window_seconds":18000,"reset_at":1925010000},
			"secondary_window":{"used_percent":100,"limit_window_seconds":604800,"reset_at":1925100000}},
		"credits":{"has_credits":true,"unlimited":false,"balance":"12.50"},
		"additional_rate_limits":[
			{"metered_feature":"codex_spark","limit_name":"private label","rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":1799}}},
			{"metered_feature":"codex_spark","rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":1799}}},
			{"metered_feature":"codex","rate_limit":{"primary_window":{"used_percent":90}}},
			{"metered_feature":"private@example.invalid","rate_limit":{"primary_window":{"used_percent":10}}}],
		"rate_limit_reset_credits":{"available_count":3}} `
	const details = `{"available_count":3,"credits":[
		{"id":"private-a","status":"available","reset_type":"codex_rate_limits","expires_at":"2031-01-03T00:00:00Z"},
		{"id":"private-b","status":"available","reset_type":"codex_rate_limits","expires_at":"2031-01-02T08:00:00.250+08:00"},
		{"id":"private-b","status":"available","reset_type":"codex_rate_limits","expires_at":"2031-01-02T08:00:00.250+08:00"},
		{"id":"private-c","status":"available","reset_type":"codex_rate_limits","expires_at":"2031-01-03T00:00:00Z"}]}`
	q, err := parseCodexHTTP([]byte(usage), []byte(details), "workspace-1", "private-member", now)
	if err != nil || q.Source != "codex" || q.Provider != "ChatGPT" || q.Tier != "prolite" || q.At != now.Unix() ||
		q.ID != "codex-"+Hash("codex-account", "workspace-1", "private-member") || q.ProviderAccountID != "workspace-1" ||
		q.Unidentified || q.Partial || q.Credits == nil || *q.Credits != 12.5 || q.Until != 0 || q.Renewal != "" {
		t.Fatal("incorrect verified subscription snapshot")
	}
	want := []Limit{{Name: "5 小时", Left: 79.5, Reset: 1925010000}, {Name: "7 天", Left: 0, Reset: 1925100000}, {Name: "codex_spark · 30 分钟", Left: 100}}
	if !reflect.DeepEqual(q.Limits, want) {
		t.Fatal("windows were duplicated or misclassified")
	}
	if q.CardCount == nil || *q.CardCount != 3 || !reflect.DeepEqual(q.Cards, []ResetBatch{
		{Count: 1, Expires: now.Add(24 * time.Hour).Unix()}, {Count: 2, Expires: now.Add(48 * time.Hour).Unix()},
	}) {
		t.Fatal("incorrect reset credit timestamps or batches")
	}
	data, err := json.Marshal(q)
	if err != nil || strings.Contains(string(data), "private") {
		t.Fatal("exposed member, label or card identifier")
	}
}

func TestCodexHTTPRequiresBothIdentities(t *testing.T) {
	const usage = `{"account_id":"org","user_id":"member","plan_type":"plus"}`
	for _, tc := range []struct{ raw, workspace, user string }{
		{usage, "other", "member"}, {usage, "org", "Member"}, {usage, "org", ""},
		{`{"account_id":"org","plan_type":"plus"}`, "org", "member"},
		{`{"user_id":"member","plan_type":"plus"}`, "org", "member"},
		{`{"account_id":"org","user_id":"unknown","plan_type":"plus"}`, "org", "unknown"},
		{`{"account_id":"org","user_id":"a\u0000b","plan_type":"plus"}`, "org", "a\x00b"},
		{`{"account_id":"other","account_id":"org","user_id":"member","plan_type":"plus"}`, "org", "member"},
		{`{"account_id":"org","user_id":"another","user_id":"member","plan_type":"plus"}`, "org", "member"},
		{`{"account_id":"org","USER_ID":"member","plan_type":"plus"}`, "org", "member"},
		{`{"account_id":"org","user_id":"member","plan_type":"plus","error":"private"}`, "org", "member"},
		{`{"error":"private"`, "org", "member"},
	} {
		q, err := parseCodexHTTP([]byte(tc.raw), nil, tc.workspace, tc.user, time.Now())
		if err != errCodexQuota || !reflect.DeepEqual(q, Quota{}) {
			t.Fatal("accepted invalid owner/response or exposed server details")
		}
	}
}

func TestCodexHTTPPartialResetCredits(t *testing.T) {
	now := time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC)
	const usage = `{"account_id":"org","user_id":"member","rate_limit_reset_credits":{"available_count":4},
		"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":604800}},"credits":{"balance":0}}`
	const valid = `{"id":"a","reset_type":"codex_rate_limits","status":"available","expires_at":"2031-01-02T00:00:00Z"}`
	for _, details := range []string{
		"", "null", "invalid", `{"available_count":4,"credits":null}`,
		`{"available_count":1,"credits":[` + valid + `]}`,
		`{"error":{"message":"private"},"available_count":4,"credits":[` + valid + `]}`,
		`{"available_count":4,"account_id":"other","credits":[` + valid + `]}`,
		`{"available_count":4,"user_id":"other","credits":[` + valid + `]}`,
		`{"available_count":3,"available_count":4,"credits":[` + valid + `]}`,
	} {
		q, err := parseCodexHTTP([]byte(usage), []byte(details), "org", "member", now)
		if err != nil || q.CardCount == nil || *q.CardCount != 4 || !q.Partial || len(q.Cards) != 0 ||
			q.Credits == nil || *q.Credits != 0 || len(q.Limits) != 1 || q.Limits[0].Name != "7 天" || q.Limits[0].Left != 100 {
			t.Fatal("stale/missing details must not replace the usage summary or lose explicit zeros")
		}
	}
	const details = `{"available_count":4,"credits":[` + valid + `,
		{"id":"b","reset_type":"codex_rate_limits","status":"redeemed","expires_at":"2031-01-03T00:00:00Z"},
		{"id":"c","reset_type":"codex_rate_limits","status":"available","expires_at":null},
		{"id":"d","reset_type":"codex_rate_limits","status":"available","expires_at":"2031-01-01T00:00:00Z"},
		{"id":"e","reset_type":"codex_rate_limits","status":"available","expires_at":"bad"},
		{"id":"f","reset_type":"other","status":"available","expires_at":"2031-01-03T00:00:00Z"}]}`
	q, err := parseCodexHTTP([]byte(usage), []byte(details), "org", "member", now)
	if err != nil || q.CardCount == nil || *q.CardCount != 4 || !q.Partial || !reflect.DeepEqual(q.Cards, []ResetBatch{{Count: 1, Expires: now.Add(24 * time.Hour).Unix()}}) {
		t.Fatal("mixed available, expired and undated reset credits were miscounted")
	}
}

func TestCodexHTTPMissingAndZero(t *testing.T) {
	const usage = `{"account_id":"org","user_id":"member","plan_type":"plus","credits":{"unlimited":true,"balance":"4"}}`
	for _, details := range []string{"", `{"available_count":0,"credits":[]}`} {
		q, err := parseCodexHTTP([]byte(usage), []byte(details), "org", "member", time.Now())
		if err != nil || q.Credits != nil || len(q.Limits) != 0 || q.Tier != "plus" || !q.Partial ||
			(details == "") != (q.CardCount == nil) || q.CardCount != nil && *q.CardCount != 0 {
			t.Fatal("missing, unlimited and explicit zero must stay distinct")
		}
	}
}
