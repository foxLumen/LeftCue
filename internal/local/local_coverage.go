package local

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"leftcue/internal/collect"
)

// A profile-only refresh must not renew a former usage reading or block a
// fallback. Preserve a direct result during the separate daily billing check.
func currentCursorUsage(a collect.Quota, now, interval int64) bool {
	if a.LimitsAt != a.At || a.LimitsAt > now || now-a.LimitsAt >= max(interval, 300) {
		return false
	}
	window, ok := storedGrokWindow(a)
	if !ok || window.Reset > 0 && !grokResetInstant(window).After(time.Unix(now, 0)) {
		return false
	}
	switch a.LimitsSource {
	case "cursor-api":
		return window.ResetAtMs > 0 && !window.ResetManual
	case "cursor-cli":
		// Older snapshots may only identify the UTC day. At rollover
		// they cannot establish the next precise reset.
		return window.Reset > 0 || interval != 0 && window.ResetDayUTC != ""
	}
	return false
}

// Called while holding b.mu. An outdated or unresolvable binding must not
// initiate a visit. Neither a client login nor a local edit renews a web quota.
func (b *browserBridge) localCovers(ctx context.Context, site string, now, interval int64, manual bool) bool {
	// A pending local check must not keep waking the page every five
	// seconds. Let the worker handle real mismatches and recheck at use.
	if binding := b.links[site].viaPlay; binding != "" {
		if _, _, err := b.googleCard(ctx, "", binding); err != nil && !errors.Is(err, errSubscriptionMismatch) {
			return true
		}
	}
	return b.skipVisit(ctx, site, now, interval, manual, false)
}

func (b *browserBridge) skipVisit(ctx context.Context, site string, now, interval int64, manual, explicitSite bool) bool {
	identity := b.links[site].identity
	if identity == "" {
		return true
	}
	if walletProviders[site] != "" {
		prefs, err := b.store.preferences(ctx)
		if err != nil {
			return true
		}
		for _, a := range prefs.Accounts {
			w := a.Wallet
			if a.Type == "api" && w != nil && w.Source == site && w.BrowserKey != "" && identity == collect.Hash(site, w.BrowserKey) {
				if b.live.direct != nil && b.live.direct.connected(a) {
					return true
				}
				return !manual && w.At <= now && now-w.At < walletWebsiteInterval
			}
		}
		return true
	}
	accounts, err := b.store.quotasAt(ctx, now)
	if err != nil {
		return true
	}
	return b.links[site].skipSubscription(accounts, site, now, interval, manual, explicitSite)
}

// Reuse the exact same eligibility and coverage rules with a status snapshot.
// This check performs no queries and cannot enqueue a website visit.
func (link browserLink) skipSubscription(accounts []collect.Quota, site string, now, interval int64, manual, explicitSite bool) bool {
	for _, a := range accounts {
		// Play re-verifies its own previously bound identity. Its daily
		// billing check does not depend on running a compatibility CLI.
		if a.Inactive || a.Stale && site != "play" || a.Failed || a.Unidentified || slices.Contains(a.Previous, "email") || a.Email == "" ||
			a.Source != (subscriptionInput{Source: site}).client() || link.identity != collect.Hash(site, a.ID, strings.ToLower(a.Email)) {
			continue
		}
		if site == "grok" {
			if !grokPremium(a, time.Unix(now, 0)) {
				return true
			}
			// The website's own refresh button explicitly asks for this
			// source. It still requires the exact binding and cooldown.
			if explicitSite {
				return false
			}
			if currentCursorUsage(a, now, interval) {
				// A current client reading covers usage only. Keep the daily
				// billing check for an already connected, matching account.
				return time.Unix(link.synced, 0).Format(time.DateOnly) == time.Unix(now, 0).Format(time.DateOnly)
			}
			window, ok := storedGrokWindow(a)
			return !manual && ok && a.LimitsAt <= now && now-a.LimitsAt < interval && (window.Reset == 0 || grokResetInstant(window).After(time.Unix(now, 0)))
		}
		if a.Until > now && a.Renewal != "" && !slices.Contains(a.Previous, "until") && !slices.Contains(a.Previous, "renewal") {
			return true
		}
		sub := a.Subscription
		return !manual && sub != nil && sub.Synced && sub.Source == site && sub.At <= now && time.Unix(sub.At, 0).Format(time.DateOnly) == time.Unix(now, 0).Format(time.DateOnly)
	}
	return true
}
