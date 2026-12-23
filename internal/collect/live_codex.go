package collect

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

var errCodexQuota = errors.New("未能读取 Codex 额度")

type codexSubscription struct {
	workspace, user, email, session string
}

// Project only the current ChatGPT sign-in. No API key or refresh flow.
func codexLogin(dir string) (codexSubscription, bool) {
	if !filepath.IsAbs(dir) {
		return codexSubscription{}, false
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return codexSubscription{}, false
	}
	path := filepath.Join(dir, "auth.json")
	const max = 128 << 10
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || fi.Size() > max {
		return codexSubscription{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return codexSubscription{}, false
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !os.SameFile(fi, st) || st.Mode().Perm()&0077 != 0 {
		return codexSubscription{}, false
	}
	body, err := io.ReadAll(io.LimitReader(f, max+1))
	defer clear(body)
	var mode string
	var tokens, identity, profile json.RawMessage
	defer func() { clear(tokens); clear(identity); clear(profile) }()
	var login codexSubscription
	var workspace, member string
	var expiry int64
	if err != nil || len(body) > max || !quotaFields(body, map[string]any{"auth_mode": &mode, "tokens": &tokens}) || mode != "chatgpt" ||
		!quotaFields(tokens, map[string]any{"access_token": &login.session, "account_id": &login.workspace}) ||
		!validCodexHTTPIdentity(login.workspace) ||
		!quotaClaims(login.session, map[string]any{"exp": &expiry, "https://api.openai.com/auth": &identity, "https://api.openai.com/profile": &profile}) ||
		expiry <= time.Now().Unix() ||
		!quotaFields(identity, map[string]any{"chatgpt_account_id": &workspace, "chatgpt_user_id": &login.user, "user_id": &member}) ||
		workspace != login.workspace {
		return codexSubscription{}, false
	}
	if login.user == "" {
		login.user = member
	}
	if !validCodexHTTPIdentity(login.user) || (member != "" && member != login.user) {
		return codexSubscription{}, false
	}
	if !quotaFields(profile, map[string]any{"email": &login.email}) || !ValidEmail(login.email) {
		login.email = ""
	}
	return login, true
}

func CodexQuota(ctx context.Context, dir string) (Quota, error) {
	return codexQuotaHTTP(ctx, dir, nil)
}

func codexQuotaHTTP(ctx context.Context, dir string, rt http.RoundTripper) (Quota, error) {
	if ctx.Err() != nil {
		return Quota{}, ctx.Err()
	}
	login, ok := codexLogin(dir)
	if !ok {
		return Quota{}, errCodexQuota
	}
	usage, err := quotaRead(ctx, rt, codexUsageEndpoint, login.session, login.workspace)
	if err != nil {
		return Quota{}, errCodexQuota
	}
	defer clear(usage)
	now := time.Now()
	q, err := parseCodexHTTP(usage, nil, login.workspace, login.user, now)
	if err != nil {
		return Quota{}, err
	}
	// The summary is authoritative. Details are optional and are read only
	// after the provider confirms both the member and their workspace.
	if q.CardCount != nil && *q.CardCount > 0 {
		if current, ok := codexLogin(dir); !ok || current != login {
			return Quota{}, errCodexQuota
		}
		cardCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		details, detailErr := quotaRead(cardCtx, rt, codexCards, login.session, login.workspace)
		cancel()
		defer clear(details)
		if detailErr == nil {
			q, err = parseCodexHTTP(usage, details, login.workspace, login.user, now)
		}
	}
	if current, ok := codexLogin(dir); !ok || current != login || ctx.Err() != nil || err != nil {
		return Quota{}, errCodexQuota
	}
	q.Email = login.email
	return q, nil
}

type liveCodexWindow struct {
	UsedPercent        *float64
	WindowDurationMins int
	ResetsAt           int64
}

func (w *liveCodexWindow) window() *codexWindow {
	if w == nil {
		return nil
	}
	return &codexWindow{Used: w.UsedPercent, Minutes: w.WindowDurationMins, Reset: max(w.ResetsAt, 0)}
}

type liveCodexBucket struct {
	LimitID, PlanType  string
	Primary, Secondary *liveCodexWindow
	Credits            *struct {
		Unlimited bool
		Balance   json.RawMessage
	}
}

var codexSafeLabel = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,46}$`)

func codexPlan(tier string) string {
	if !codexSafeLabel.MatchString(tier) || tier == "unknown" {
		return ""
	}
	return tier
}

func parseCodexQuota(raw []byte, now int64) (Quota, error) {
	var reply liveCodexReply
	if json.Unmarshal(raw, &reply) != nil {
		return Quota{}, errCodexQuota
	}
	return projectCodexQuota(reply, now)
}

func projectCodexQuota(reply liveCodexReply, now int64) (Quota, error) {
	q := Quota{Source: "codex", Provider: "ChatGPT", At: now}
	if id := strings.TrimSpace(reply.AccountID); id != "" {
		q.ID = "codex-" + Hash("codex-account", id)
	} else {
		q.ID, q.Unidentified = "codex-current", true
	}

	// The single bucket mirrors an entry in the map. Do not display that
	// limit twice. Preserve separately metered model windows, if present.
	main := reply.RateLimits
	buckets := reply.RateLimitsByLimitID
	if main.LimitID == "" {
		main.LimitID = "codex"
	}
	if full, ok := buckets[main.LimitID]; ok {
		if full.Primary != nil || full.Secondary != nil {
			main.Primary, main.Secondary = full.Primary, full.Secondary
		}
		if full.Credits != nil {
			main.Credits = full.Credits
		}
		if full.PlanType != "" {
			main.PlanType = full.PlanType
		}
	}
	delete(buckets, main.LimitID)
	add := func(bucket liveCodexBucket, prefix string) {
		windows := codexLimits{Primary: bucket.Primary.window(), Secondary: bucket.Secondary.window()}
		for _, limit := range windows.quota(now).Limits {
			limit.Name = prefix + limit.Name
			q.Limits = append(q.Limits, limit)
		}
	}
	add(main, "")
	for _, name := range slices.Sorted(maps.Keys(buckets)) {
		if codexSafeLabel.MatchString(name) {
			add(buckets[name], name+" · ")
		}
	}
	q.Tier = codexPlan(main.PlanType)
	if c := main.Credits; c != nil && !c.Unlimited && len(c.Balance) > 0 {
		var n json.Number
		if json.Unmarshal(c.Balance, &n) == nil {
			if v, err := n.Float64(); err == nil && v >= 0 {
				q.Credits = &v
			}
		}
	}

	// The backend may cap detail rows. Unavailable, already expired or
	// undated credits never receive a made-up expiration timestamp.
	if c := reply.RateLimitResetCredits; c != nil && c.AvailableCount != nil && *c.AvailableCount >= 0 {
		q.CardCount = c.AvailableCount
		batches := map[int64]int{}
		seen := map[string]bool{}
		for _, item := range c.Credits {
			if item.Status != "available" || item.ExpiresAt <= now || item.ExpiresAt > 253402300799 ||
				(item.ResetType != "" && item.ResetType != "codexRateLimits") || seen[item.ID] {
				continue
			}
			if item.ID != "" {
				seen[item.ID] = true
			}
			batches[item.ExpiresAt]++
		}
		known := 0
		for _, expires := range slices.Sorted(maps.Keys(batches)) {
			known += batches[expires]
			q.Cards = append(q.Cards, ResetBatch{Expires: expires, Count: batches[expires]})
		}
		if known > *q.CardCount {
			q.Cards = nil
		}
		q.Partial = known != *q.CardCount
	}
	if len(q.Limits) == 0 && q.CardCount == nil && q.Credits == nil && q.Tier == "" {
		return Quota{}, errCodexQuota
	}
	q.Partial = q.Partial || len(q.Limits) == 0 || q.CardCount == nil
	// Neither a limit's reset nor a card's expiry is a subscription date.
	return q, nil
}
