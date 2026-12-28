package local

import (
	"context"
	"errors"
	"slices"
	"strings"

	"leftcue/internal/collect"
)

// Hold only the expected identity for the lifetime of a shared read.
// Empty billing keys require a new-card confirmation, never a silent bind.
type googleTarget struct {
	email, key string
}

func (a Account) googleTarget() googleTarget {
	target := googleTarget{email: strings.ToLower(a.Email)}
	if a.Wallet != nil {
		target.key = a.Wallet.BrowserKey
	}
	return target
}

// Match a particular Gemini card to a confirmed LeftCue Play session.
// The email is an identity check, never permission to visit another site.
// The caller holds b.mu and either supplies a selected card ID on first use
// or a binding digest for all subsequent checks. Only a confirmed mismatch
// should pause a binding. An unavailable local snapshot can be checked later.
func (b *browserBridge) googleCard(ctx context.Context, id, binding string) (Account, string, error) {
	play := b.links["play"]
	state := b.sources["play"].State
	// A normal Play refresh can queue alongside Gemini. The serial
	// worker rechecks after any preceding Play read, and before any
	// following one. Never extend this to re-login or sign-out.
	if state == "running" && id == "" && binding != "" {
		for _, job := range b.queue {
			if job.source == "play" && job.mode == "refresh" {
				state = job.previous.State
				break
			}
		}
	}
	if play.synced == 0 || play.identity == "" || (state != "ok" && state != "skipped") || id == "" && binding == "" {
		return Account{}, "", errSubscriptionMismatch
	}
	p, err := b.store.preferences(ctx)
	if err != nil {
		return Account{}, "", err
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
		if err != nil {
			return Account{}, "", err
		}
		if owner == "" || play.identity != collect.Hash("play", owner, strings.ToLower(a.Email)) {
			break
		}
		rows, err := b.store.quotasAt(ctx, b.live.now().Unix())
		if err != nil {
			return Account{}, "", err
		}
		for _, q := range rows {
			if q.ID != owner || q.Source != "agy" || q.Inactive || q.Unidentified ||
				slices.Contains(q.Previous, "email") || !strings.EqualFold(q.Email, a.Email) {
				continue
			}
			if q.Failed {
				return Account{}, "", errors.New("Google 账号暂时无法核实")
			}
			// A previous billing key allows explicit reconnection even when
			// the manual CLI reading has aged out. observe still requires the
			// same live email and billing key before restoring authorization.
			if q.Stale && binding == "" && (a.Wallet == nil || a.Wallet.BrowserKey == "") {
				break
			}
			return a, digest, nil
		}
		break
	}
	return Account{}, "", errSubscriptionMismatch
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
