package collect

import (
	"strings"
	"time"
)

// Keep the existing projection for both HTTP reads and the original account
// snapshots. Durations here are minutes, absolute times are Unix seconds.
type liveCodexReply struct {
	AccountID             string
	RateLimits            liveCodexBucket
	RateLimitsByLimitID   map[string]liveCodexBucket
	RateLimitResetCredits *liveCodexResetCredits
}

type liveCodexResetCredits struct {
	AvailableCount *int
	Credits        []liveCodexResetCredit
}

type liveCodexResetCredit struct {
	ID, Status, ResetType string
	ExpiresAt             int64
}

type codexHTTPWindow struct {
	UsedPercent *float64 `json:"used_percent"`
	Seconds     int32    `json:"limit_window_seconds"`
	Reset       int64    `json:"reset_at"`
}

func (w *codexHTTPWindow) window() *liveCodexWindow {
	if w == nil || w.UsedPercent == nil || *w.UsedPercent < 0 || *w.UsedPercent > 100 {
		return nil
	}
	// A weekly limit can occupy the primary slot. Preserve the reported
	// duration and use the backend client's ceiling conversion to minutes.
	minutes := (int64(max(0, w.Seconds)) + 59) / 60
	reset := w.Reset
	if reset > 253402300799 {
		reset = 0
	}
	return &liveCodexWindow{UsedPercent: w.UsedPercent, WindowDurationMins: int(minutes), ResetsAt: reset}
}

type codexHTTPLimits struct {
	Primary   *codexHTTPWindow `json:"primary_window"`
	Secondary *codexHTTPWindow `json:"secondary_window"`
}

func (l codexHTTPLimits) bucket() liveCodexBucket {
	return liveCodexBucket{Primary: l.Primary.window(), Secondary: l.Secondary.window()}
}

func validCodexHTTPIdentity(id string) bool {
	switch strings.ToLower(id) {
	case "", "unknown", "default", "current", "null", "none":
		return false
	}
	return ValidProviderAccountID(id)
}

// parseCodexHTTP accepts only a usage response identifying the exact workspace
// AND member. Reset details alone do not prove which account is active.
func parseCodexHTTP(usage, details []byte, workspace, user string, now time.Time) (Quota, error) {
	var owner, member string
	var failure *struct{}
	var limits codexHTTPLimits
	var resets struct {
		Count *int `json:"available_count"`
	}
	var additional []struct {
		Feature string          `json:"metered_feature"`
		Limits  codexHTTPLimits `json:"rate_limit"`
	}
	var main liveCodexBucket
	if !validCodexHTTPIdentity(workspace) || !validCodexHTTPIdentity(user) || !quotaFields(usage, map[string]any{
		"account_id": &owner, "user_id": &member, "error": &failure, "plan_type": &main.PlanType,
		"rate_limit": &limits, "credits": &main.Credits, "rate_limit_reset_credits": &resets,
		"additional_rate_limits": &additional,
	}) || failure != nil || owner != workspace || member != user {
		return Quota{}, errCodexQuota
	}

	main.Primary, main.Secondary = limits.Primary.window(), limits.Secondary.window()
	extras := make(map[string]liveCodexBucket)
	for _, item := range additional {
		if item.Feature != "codex" && codexSafeLabel.MatchString(item.Feature) {
			extras[item.Feature] = item.Limits.bucket()
		}
	}
	q, err := projectCodexQuota(liveCodexReply{
		AccountID:             workspace,
		RateLimits:            main,
		RateLimitsByLimitID:   extras,
		RateLimitResetCredits: codexHTTPResets(details, workspace, user, resets.Count),
	}, now.Unix())
	if err != nil {
		return Quota{}, errCodexQuota
	}
	q.ID = "codex-" + Hash("codex-account", workspace, user)
	q.ProviderAccountID = workspace
	return q, nil
}

// The list can be capped or omitted. Use the reported count, never len(credits).
// Ignore stale details when totals differ or optional ownership fields disagree.
func codexHTTPResets(raw []byte, workspace, user string, count *int) *liveCodexResetCredits {
	summary := &liveCodexResetCredits{AvailableCount: count}
	var owner, member *string
	var failure *struct{}
	var available *int
	var credits []struct {
		ID, Status string
		ResetType  string `json:"reset_type"`
		ExpiresAt  string `json:"expires_at"`
	}
	if len(raw) == 0 || !quotaFields(raw, map[string]any{
		"account_id": &owner, "user_id": &member, "error": &failure,
		"available_count": &available, "credits": &credits,
	}) || failure != nil || available == nil || *available < 0 ||
		(count != nil && *count != *available) ||
		(owner != nil && *owner != workspace) || (member != nil && *member != user) {
		return summary
	}
	summary.AvailableCount = available
	for _, item := range credits {
		if item.ID == "" || item.ResetType != "codex_rate_limits" || item.Status != "available" {
			continue
		}
		if expiry, err := time.Parse(time.RFC3339, item.ExpiresAt); err == nil {
			summary.Credits = append(summary.Credits, liveCodexResetCredit{
				ID: item.ID, Status: item.Status, ResetType: "codexRateLimits", ExpiresAt: expiry.Unix(),
			})
		}
	}
	return summary
}
