package local

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"leftcue/internal/collect"
)

// Only normalized observations cross the bridge. An unlinked wallet stays
// in memory for up to 15 minutes while its owner chooses a local account.
type browserObservation struct {
	Source         string          `json:"source"`
	Email          string          `json:"email"`
	OwnerKey       string          `json:"ownerKey"`
	Unbound        bool            `json:"unbound"`
	Balances       []WalletBalance `json:"balances"`
	Tier           string          `json:"tier"`
	Date           string          `json:"date"`
	Renewal        string          `json:"renewal"`
	Used           *float64        `json:"used"`
	ResetDayUTC    string          `json:"resetDayUTC"`
	ResetAt        *int64          `json:"resetAt,omitempty"`
	ResetAtMs      json.RawMessage `json:"resetAtMs,omitempty"`
	ResetPrecision json.RawMessage `json:"resetPrecision,omitempty"`
	Clock          *string         `json:"clock,omitempty"`
}

type browserStatus struct {
	At           int64  `json:"at"`
	State        string `json:"state"`
	Ticket       string `json:"ticket,omitempty"`
	Email        string `json:"email,omitempty"`
	SharedGoogle bool   `json:"sharedGoogle,omitempty"`
	ForAccount   string `json:"forAccount,omitempty"`
	viaPlay      string
	identity     string // Local-only fingerprint of the verified account.
	pending      *browserObservation
}

// The reader only returns a small JSON projection of one known source.
// Reject mismatched origins, partial snapshots and data for other providers.
func (b *browserBridge) observe(ctx context.Context, job browserJob, body []byte, now time.Time) browserStatus {
	p := browserStatus{At: now.Unix(), State: "skipped"}
	source, expected := job.source, ""
	if job.mode == "refresh" {
		expected = b.links[source].identity
		if expected == "" {
			return p
		}
	}
	var v browserObservation
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if len(body) > 4096 || dec.Decode(&v) != nil || dec.Decode(&struct{}{}) != io.EOF || v.Source != source ||
		v.ResetAt != nil && source != "grok" ||
		v.ResetAtMs != nil && (v.ResetAt == nil || v.ResetPrecision != nil) ||
		v.ResetPrecision != nil && (v.ResetAt == nil || string(v.ResetPrecision) != `"minute"`) ||
		v.Clock != nil && source != "grok" && source != "play" && source != "chatgpt" {
		return p
	}
	var err error
	switch source {
	case "grok", "play", "chatgpt":
		if v.Email == "" || !collect.ValidEmail(v.Email) || strings.Contains(v.Email, "*") || v.OwnerKey != "" || v.Balances != nil || v.Unbound {
			return p
		}
		var id string
		client := subscriptionInput{Source: source}.client()
		id, err = b.store.snapshotOwner(ctx, b.store.db, client, v.Email)
		p.identity = collect.Hash(source, id, strings.ToLower(v.Email))
		if expected != "" && p.identity != expected {
			p.State = "paused"
			return p
		}
		if err == nil {
			err = b.subscription(ctx, v, now, id, job)
		}
	case "gemini", "deepseek", "bigmodel":
		probe := Wallet{Source: source, Owner: "browser", At: now.Unix(), Balances: v.Balances, BrowserKey: v.OwnerKey}
		identity := v.Unbound && source == "bigmodel" && v.Email == "" || !v.Unbound && matchesBrowserEmail(source, "", v.Email)
		if v.Used != nil || v.Tier != "" || v.Date != "" || v.Renewal != "" || v.ResetDayUTC != "" || !identity ||
			v.OwnerKey == "" || !probe.valid(walletProviders[source]) {
			return p
		}
		p.identity = collect.Hash(source, v.OwnerKey)
		if expected != "" && p.identity != expected {
			p.State = "paused"
			return p
		}
		if job.viaPlay != "" {
			if source != "gemini" || !strings.EqualFold(job.google.email, v.Email) ||
				job.google.key != "" && job.google.key != v.OwnerKey {
				p.State = "paused"
				return p
			}
			a, digest, checkErr := b.googleCard(ctx, "", job.viaPlay)
			if checkErr != nil && !errors.Is(checkErr, errSubscriptionMismatch) {
				return p // Unverified read. Retain the prior balance and normal retry policy.
			}
			if checkErr != nil || a.googleTarget() != job.google {
				p.State = "paused"
				return p
			}
			p.viaPlay = digest
			if job.google.key == "" {
				if expected != "" {
					p.State = "paused"
					return p
				}
				p.State, p.Email, p.Ticket, p.pending, p.ForAccount = "confirm", v.Email, rand.Text(), &v, a.ID
				return p
			}
		}
		// An observation can only update the unique, already stored billing
		// key. Only the explicit ticket confirmation may create a binding.
		err = b.commitWallet(ctx, source, v.Email, v.OwnerKey, v.Unbound, v.Balances, now, "")
		if errors.Is(err, errBrowserWalletMismatch) {
			if expected != "" || job.viaPlay != "" {
				p.State = "paused"
				return p
			}
			p.State, p.Email, p.Ticket, p.pending = "confirm", v.Email, rand.Text(), &v
			return p
		}
	default:
		return p
	}
	if err == nil {
		p.State = "ok"
	}
	return p
}

func (b *browserBridge) subscription(ctx context.Context, v browserObservation, now time.Time, id string, job browserJob) error {
	var limits []collect.Limit
	if v.Used != nil {
		limits = []collect.Limit{{Name: "每周共享", Left: 100 - *v.Used, ResetDayUTC: v.ResetDayUTC}}
		if v.ResetAt != nil {
			if *v.ResetAt <= 0 || v.ResetDayUTC != "" {
				return errGrokLimits
			}
			limits[0].Reset = *v.ResetAt
			if v.ResetAtMs != nil && (json.Unmarshal(v.ResetAtMs, &limits[0].ResetAtMs) != nil || limits[0].ResetAtMs <= 0) {
				return errGrokLimits
			}
			if v.ResetPrecision != nil {
				limits[0].ResetPrecision = "minute"
			}
		}
		if v.Source != "grok" || !strings.EqualFold(v.Tier, "premium") || !validGrokLimits(limits, now.Unix()) {
			return errGrokLimits
		}
	} else if v.ResetDayUTC != "" || v.ResetAt != nil || v.Date == "" {
		return errSubscriptionMismatch
	}
	// The daily billing page may also include the usage meter. An explicit
	// visit can replace it, but a background check preserves fresh API data.
	var preferCursorFor int64
	if job.mode == "refresh" && !job.explicitSite && v.Source == "grok" {
		preferCursorFor = max(job.interval, 300)
	}
	if v.Date != "" {
		if _, err := time.Parse(time.DateOnly, v.Date); err != nil || !strings.HasPrefix(v.Date, "20") || v.Renewal != "auto" && v.Renewal != "end" {
			return errSubscriptionMismatch
		}
		update := subscriptionInput{ID: id, Source: v.Source, Email: v.Email, Date: v.Date, Renewal: v.Renewal, Tier: v.Tier, WorkspaceConfirmed: true}
		if v.Clock != nil {
			if *v.Clock == "" {
				return errSubscriptionMismatch
			}
			update.Clock = *v.Clock
		}
		update.browserLimits = limits
		update.preferCursorFor = preferCursorFor
		update.boundPlay = job.mode == "refresh" && v.Source == "play"
		update.synced = true
		return b.store.setSubscription(ctx, update, now)
	} else if v.Renewal != "" || v.Clock != nil {
		return errSubscriptionMismatch
	}
	if limits != nil {
		return b.store.editGrokQuota(ctx, v.Email, now, func(q *collect.Quota) error {
			if q.ID != id {
				return errSubscriptionMismatch
			}
			return applyBrowserLimits(q, limits, now, preferCursorFor)
		})
	}
	return nil
}
