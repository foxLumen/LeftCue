package local

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"leftcue/internal/collect"
)

// The browser extracts one date from a deliberately selected plan summary.
// The server does not accept arbitrary text, URLs, payment details or HTML.
type subscriptionInput struct {
	ID, Email, Source, Tier, Date, Renewal string
	Clear, WorkspaceConfirmed              bool
	Manual                                 bool
	Clock, Cycle                           string
	synced                                 bool
	browserLimits                          []collect.Limit
	boundPlay                              bool
	preferCursorFor                        int64
}

func (v subscriptionInput) client() string {
	switch v.Source {
	case "play":
		return "agy"
	case "chatgpt":
		return "codex"
	case "grok":
		return "cursor"
	}
	return ""
}

func (v *subscriptionInput) decode(r io.Reader) bool {
	fields := map[string]any{
		"id": &v.ID, "email": &v.Email, "source": &v.Source, "tier": &v.Tier,
		"date": &v.Date, "renewal": &v.Renewal, "clear": &v.Clear, "workspaceConfirmed": &v.WorkspaceConfirmed,
		"manual": &v.Manual, "clock": &v.Clock, "cycle": &v.Cycle,
	}
	d := json.NewDecoder(r)
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] == nil || d.Decode(fields[name]) != nil {
			return false
		}
		delete(fields, name)
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') || d.Decode(&struct{}{}) != io.EOF {
		return false
	}
	if !detectedID.MatchString(v.ID) || v.Email == "" || !collect.ValidEmail(v.Email) {
		return false
	}
	if v.client() == "" || !strings.HasPrefix(v.ID, v.client()+"-") {
		return false
	}
	if v.Cycle != "" && (!v.Manual || v.Renewal != "auto" || v.Cycle != "monthly" && v.Cycle != "yearly") {
		return false
	}
	if v.Clear {
		return v.Date == "" && v.Renewal == "" && v.Tier == "" && !v.Manual && v.Clock == ""
	}
	if v.Clock != "" {
		tm, err := time.Parse(time.TimeOnly, v.Clock)
		if !v.Manual || err != nil || tm.Format(time.TimeOnly) != v.Clock {
			return false
		}
	}
	_, err := time.Parse(time.DateOnly, v.Date)
	return err == nil && strings.HasPrefix(v.Date, "20") && v.Tier != "" && (v.Renewal == "auto" || v.Renewal == "end") && (v.Manual || v.Source == "play" || v.WorkspaceConfirmed)
}

func (q *QuotaSync) importSubscription(w http.ResponseWriter, r *http.Request) {
	if q == nil || q.ctx.Err() != nil || q.store.Status().CacheOnly {
		http.Error(w, "当前无法核对账号", http.StatusConflict)
		return
	}
	if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "application/json" {
		http.Error(w, "需要 JSON", http.StatusUnsupportedMediaType)
		return
	}
	var v subscriptionInput
	if !v.decode(http.MaxBytesReader(w, r.Body, 2048)) {
		http.Error(w, "请检查订阅日期与账号", http.StatusBadRequest)
		return
	}
	err := q.store.setSubscription(r.Context(), v, q.now())
	if errors.Is(err, errSubscriptionMismatch) {
		http.Error(w, "请刷新账号并核对工作区、套餐与日期", http.StatusConflict)
		return
	}
	reply(w, map[string]bool{"ok": err == nil}, err)
}

var errSubscriptionMismatch = errors.New("无法匹配当前订阅")

func (s *Store) setSubscription(ctx context.Context, v subscriptionInput, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	source := v.client()
	// A bound Play reader has just checked the exact login on the website.
	// A new connection or manual edit still needs a fresh local identity.
	q, err := s.subscriber(ctx, tx, source, v.ID, now.Unix(), v.boundPlay)
	if err != nil || !strings.EqualFold(q.Email, v.Email) {
		return errSubscriptionMismatch
	}
	if v.Clear {
		if q.Subscription == nil || q.Subscription.Source != v.Source {
			return errSubscriptionMismatch
		}
		q.Subscription = nil
	} else {
		if !strings.EqualFold(q.Tier, v.Tier) || slices.Contains(q.Previous, "tier") ||
			q.Until != 0 || q.Renewal != "" {
			return errSubscriptionMismatch
		}
		if err = s.verifySubscriptionOwner(ctx, tx, q, now); err != nil {
			return err
		}
		if source == "cursor" && v.Renewal == "auto" && strings.HasPrefix(strings.ToLower(q.SubscriptionStatus), "cancel") {
			return errSubscriptionMismatch
		}
		if v.Manual && source == "cursor" && q.BillingBrand != "Grok" {
			return errSubscriptionMismatch
		}
		// A cadence-only edit can turn off estimation after the last
		// renewal. Do not replace the original observation or its source.
		old := q.Subscription
		samePlan := old != nil && old.Source == v.Source && strings.EqualFold(old.Tier, q.Tier) && old.Renewal == v.Renewal
		if v.Manual && samePlan && v.Renewal == "auto" && old.Date == v.Date && old.Clock == v.Clock {
			old.Cycle = v.Cycle
			return s.saveSubscription(ctx, tx, q)
		}
		if v.Date < now.Format(time.DateOnly) && v.Cycle == "" {
			return errSubscriptionMismatch
		}
		if v.Clock != "" {
			local := v.Date + " " + v.Clock
			at, err := time.ParseInLocation(time.DateTime, local, now.Location())
			if err != nil || at.Format(time.DateTime) != local || !at.After(now) && v.Cycle == "" {
				return errSubscriptionMismatch
			}
		}
		// Re-reading or pasting a date cannot establish the time. Preserve
		// the prior clock and its provenance only for the same plan event.
		verified := v.synced && v.Clock != ""
		if !v.Manual && samePlan {
			if v.Clock == "" && old.Date == v.Date {
				v.Clock, verified = old.Clock, old.ClockVerified
			}
			if v.Renewal == "auto" {
				v.Cycle = old.Cycle
			}
		}
		q.Subscription = &collect.SubscriptionDate{
			Cycle:  v.Cycle,
			Source: v.Source, Tier: q.Tier, Date: v.Date, Renewal: v.Renewal, At: now.Unix(),
			Synced: v.synced, Manual: v.Manual, Clock: v.Clock, ClockVerified: verified,
		}
		if v.Source == "grok" {
			// This one verified account uses Grok billing. Do not rename
			// historical usage, change its ID or migrate other Cursor users.
			q.BillingBrand = "Grok"
			if v.browserLimits != nil {
				if err := applyBrowserLimits(&q, v.browserLimits, now, v.preferCursorFor); err != nil {
					return err
				}
			}
		}
	}
	return s.saveSubscription(ctx, tx, q)
}

func (s *Store) saveSubscription(ctx context.Context, tx *sql.Tx, q collect.Quota) error {
	payload, err := s.encodeQuota(q)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE account_snapshots SET payload=? WHERE source=? AND id=?", string(payload), q.Source, q.ID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) verifySubscriptionOwner(ctx context.Context, tx *sql.Tx, q collect.Quota, now time.Time) error {
	if q.Source == "agy" {
		if q.TierAt <= 0 || q.TierAt > now.Unix() || !slices.Contains([]string{"plus", "pro", "ultra"}, strings.ToLower(q.Tier)) {
			return errSubscriptionMismatch
		}
		var failed bool
		err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM membership_polls WHERE id=? AND failures>0 AND checked>=?)", q.ID, q.TierAt).Scan(&failed)
		if err != nil {
			return err
		}
		if failed && now.Unix()-q.TierAt >= 86400 {
			return errSubscriptionMismatch
		}
		return nil
	}
	if q.Source == "cursor" {
		if !strings.EqualFold(q.Tier, "premium") || !slices.Contains([]string{"", "active", "canceled", "cancelled"}, strings.ToLower(q.SubscriptionStatus)) {
			return errSubscriptionMismatch
		}
	} else if !slices.Contains([]string{"plus", "pro", "prolite", "go"}, strings.ToLower(q.Tier)) {
		return errSubscriptionMismatch
	}
	// No workspace or team ID is present in the pasted personal summary.
	// Never bind the date when this email has multiple known IDs.
	id, err := s.snapshotOwner(ctx, tx, q.Source, q.Email)
	if err != nil || id != q.ID {
		return errSubscriptionMismatch
	}
	return nil
}
