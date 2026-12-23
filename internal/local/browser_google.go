package local

import (
	"context"
	"slices"
	"strings"

	"leftcue/internal/collect"
)

// Match a particular Gemini card to a confirmed LeftCue Play session.
// The email is an identity check, never permission to visit another site.
// The caller holds b.mu and either supplies a selected card ID on first use
// or a binding digest for all subsequent checks.
func (b *browserBridge) googleCard(ctx context.Context, id, binding string) (Account, string) {
	play := b.links["play"]
	state := b.sources["play"].State
	if play.synced == 0 || play.identity == "" || (state != "ok" && state != "skipped") || id == "" && binding == "" {
		return Account{}, ""
	}
	p, err := b.store.preferences(ctx)
	if err != nil {
		return Account{}, ""
	}
	for _, a := range p.Accounts {
		if a.Provider != "Gemini" || a.Type != "api" || !collect.ValidEmail(a.Email) || strings.Contains(a.Email, "*") || a.Wallet != nil && (a.Wallet.Source != "gemini" || a.Wallet.EmailState != "") {
			continue
		}
		digest := collect.Hash("gemini-play", play.identity, a.ID)
		if id != "" && a.ID != id || binding != "" && binding != digest {
			continue
		}
		owner, err := b.store.snapshotOwner(ctx, b.store.db, "agy", a.Email)
		if err != nil || owner == "" || play.identity != collect.Hash("play", owner, strings.ToLower(a.Email)) {
			break
		}
		rows, err := b.store.quotasAt(ctx, b.live.now().Unix())
		if err != nil {
			break
		}
		for _, q := range rows {
			if q.ID == owner && q.Source == "agy" && !q.Inactive && !q.Unidentified && !q.Failed && !slices.Contains(q.Previous, "email") && (binding != "" || !q.Stale) && strings.EqualFold(q.Email, a.Email) {
				return a, digest
			}
		}
		break
	}
	return Account{}, ""
}

// Only the Gemini permission is removed here. The Play session has its
// own logout action. Cancel queued or in-flight reads before they can commit.
func (b *browserBridge) detachGemini(ctx context.Context) error {
	if _, err := b.store.db.ExecContext(ctx, "DELETE FROM browser_sources WHERE source='gemini'"); err != nil {
		return err
	}
	delete(b.links, "gemini")
	delete(b.sources, "gemini")
	for i, job := range b.queue {
		if job.source == "gemini" {
			if i == 0 {
				b.queue[i].mode = "detached"
				if b.cancel != nil {
					b.cancel()
				}
			} else {
				b.queue = slices.Delete(b.queue, i, i+1)
			}
			break
		}
	}
	return nil
}
