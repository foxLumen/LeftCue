package collect

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Resolve only an existing, verified personal login. An optional desktop
// profile must agree with the local account, including ownership of the plan.
func cursorLoginMatches(ctx context.Context, home string, q Quota) bool {
	path, cliPath := cursorAccountPaths(home)
	desktop := cursorLocalProfile(ctx, path, true)
	cli := cursorLocalProfile(ctx, cliPath, false)
	if desktop.shared || cli.shared || ctx.Err() != nil {
		return false
	}
	if desktop.ID != "" && (desktop.ID != q.ID || !strings.EqualFold(q.Email, desktop.Email) ||
		!strings.EqualFold(desktop.Tier, q.Tier) || desktop.SubscriptionStatus != q.SubscriptionStatus) {
		return false
	}
	if cli.ID != "" && (cli.ID != q.ID || !strings.EqualFold(q.Email, cli.Email)) {
		return false
	}
	return desktop.ID == q.ID || cli.ID == q.ID
}

// The subject must match the same account whose profile was checked.
// No API key, refresh credential or browser session is used.
func validCursorSession(login, id string) bool {
	var subject string
	var exp int64
	var shared cursorShared
	return quotaClaims(login, map[string]any{"sub": &subject, "exp": &exp, "teamId": &shared, "team_id": &shared, "organization_id": &shared}) &&
		subject != "" && exp > time.Now().Unix() && !bool(shared) && "cursor-"+Hash("cursor-account", subject) == id
}

// The OS dialog is synchronous and cannot be cancelled by a Go context.
// Limit it to one outstanding lookup. Release the scheduler on timeout,
// discard a late result and never queue another prompt behind it.
type cursorLoginGate struct{ busy atomic.Bool }

var systemLoginGate cursorLoginGate

func (g *cursorLoginGate) lookup(ctx context.Context, read func(bool) string, interactive bool) (string, bool) {
	if ctx.Err() != nil || !g.busy.CompareAndSwap(false, true) {
		return "", false
	}
	result := make(chan string)
	go func() {
		var value string
		if ctx.Err() == nil {
			value = read(interactive)
		}
		g.busy.Store(false)
		select {
		case result <- value:
		case <-ctx.Done():
		}
	}()
	select {
	case <-ctx.Done():
		return "", false
	case s := <-result:
		return s, ctx.Err() == nil
	}
}

func CursorWeeklyUsage(ctx context.Context, home string, q Quota) (Limit, error) {
	return cursorWeekly(ctx, home, q, nil, cursorSystemLogin, false)
}

// AuthorizeCursorWeekly is only registered for an explicit macOS action.
func AuthorizeCursorWeekly(ctx context.Context, home string, q Quota) (Limit, error) {
	return cursorWeekly(ctx, home, q, nil, cursorSystemLogin, true)
}

func cursorWeekly(ctx context.Context, home string, q Quota, rt http.RoundTripper, current func(bool) string, interactive bool) (Limit, error) {
	if ctx.Err() != nil || !filepath.IsAbs(home) || q.Source != "cursor" || q.Provider != "Cursor" || q.BillingBrand != "Grok" ||
		!strings.EqualFold(q.Tier, "premium") || !ValidEmail(q.Email) || q.Inactive || q.Unidentified {
		return Limit{}, ErrCursorIdentity
	}
	if !cursorLoginMatches(ctx, home, q) {
		return Limit{}, ErrCursorIdentity
	}
	// A settings view can be stale. Ask macOS only after a fresh silent
	// check, and only on the explicit action for this verified account.
	login, ok := systemLoginGate.lookup(ctx, current, false)
	prompted := ok && login == "" && interactive
	if prompted && cursorLoginMatches(ctx, home, q) {
		login, ok = systemLoginGate.lookup(ctx, current, true)
	}
	if !ok {
		return Limit{}, ErrCursorUsage
	}
	if login == "" {
		if interactive {
			return Limit{}, ErrCursorUsage
		}
		return Limit{}, nil
	}
	if ctx.Err() != nil || !validCursorSession(login, q.ID) || (interactive && !cursorLoginMatches(ctx, home, q)) {
		return Limit{}, ErrCursorIdentity
	}
	data, readErr := quotaRead(ctx, rt, cursorPeriod, login, "")
	defer clear(data)
	// An Allow Once decision need not apply to a second lookup. The fixed
	// request uses the previously verified subject. Recheck both local profiles
	// after the response even if silent access is still unavailable.
	after, ok := systemLoginGate.lookup(ctx, current, false)
	if !ok {
		return Limit{}, ErrCursorUsage
	}
	if (after != login && !(prompted && after == "")) || !validCursorSession(login, q.ID) || !cursorLoginMatches(ctx, home, q) || readErr == errQuotaLogin || ctx.Err() != nil {
		return Limit{}, ErrCursorIdentity
	}
	if readErr != nil {
		return Limit{}, ErrCursorUsage
	}
	return parseCursorPeriod(data, time.Now())
}

func parseCursorPeriod(data []byte, now time.Time) (Limit, error) {
	var start, end json.Number
	var plan json.RawMessage
	var shared cursorShared
	if !quotaFields(data, map[string]any{"billingCycleStart": &start, "billingCycleEnd": &end, "planUsage": &plan, "teamId": &shared, "isTeam": &shared}) || bool(shared) {
		return Limit{}, ErrCursorUsage
	}
	from, e1 := start.Int64()
	until, e2 := end.Int64()
	if e1 != nil || e2 != nil || from <= 0 || from > now.UnixMilli() || until <= now.UnixMilli() || until-from != (7*24*time.Hour).Milliseconds() {
		return Limit{}, ErrCursorUsage
	}
	var used *float64
	var enabled *bool
	if !quotaFields(plan, map[string]any{"totalPercentUsed": &used, "enabled": &enabled}) || enabled != nil && !*enabled || used == nil || *used < 0 || *used > 100 {
		return Limit{}, ErrCursorUsage
	}
	return Limit{Name: "每周共享", Left: 100 - *used, Reset: until / 1000, ResetAtMs: until}, nil
}
