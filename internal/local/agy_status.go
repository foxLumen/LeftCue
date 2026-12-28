package local

import (
	"slices"
	"strings"
	"time"

	"leftcue/internal/collect"
)

const googleFresh = int64(5 * time.Minute / time.Second)

func googleDigest(email string) string {
	return "agy-" + collect.Hash("email", strings.ToLower(email))
}

// Older usage reports keyed snapshots by account ID. Match the login
// digest against all verified emails, including inactive logins. Never
// merge two historical identities just because they share an email.
func googleOwner(rows []collect.Quota, digest string) (owner collect.Quota, unique bool) {
	for _, row := range rows {
		if row.Source != "agy" {
			continue
		}
		if row.Email == "" || !collect.ValidEmail(row.Email) || googleDigest(row.Email) != digest {
			if row.ID == digest {
				return collect.Quota{}, false
			}
			continue
		}
		if owner.ID != "" || row.Provider != "Google" || row.Unidentified ||
			!detectedID.MatchString(row.ID) || !strings.HasPrefix(row.ID, "agy-") {
			return collect.Quota{}, false
		}
		owner = row
	}
	return owner, true
}

// Reuse the persisted row key before the target-ID check and the merge
// that carries over user edits, browser bindings, credits and dates.
func (q *QuotaSync) matchGoogleLogin(values []collect.Quota, now int64) error {
	for i := range values {
		v := &values[i]
		if v.ID != googleDigest(v.Email) {
			if v.LimitsSource == "agy-session" {
				return errSubscriptionMismatch
			}
			continue // legacy reader already supplies the account ID
		}
		if v.Email == "" || !collect.ValidEmail(v.Email) || v.Unidentified {
			return errSubscriptionMismatch
		}
		rows, err := q.store.quotasAt(q.ctx, now)
		if err != nil {
			return err
		}
		old, unique := googleOwner(rows, v.ID)
		if !unique {
			return errSubscriptionMismatch
		}
		if old.ID != "" {
			if old.ProviderAccountID != "" && v.ProviderAccountID != "" && v.ProviderAccountID != old.ProviderAccountID {
				return errSubscriptionMismatch
			}
			v.ID = old.ID
			if v.ProviderAccountID == "" {
				v.ProviderAccountID = old.ProviderAccountID
			}
		}
	}
	return nil
}

// The last eligible callback is persisted as an observation, never a login.
// Reuse it across process restarts until its first window rolls over.
func usableGoogleCallback(a collect.Quota, now int64) bool {
	if a.Source != "agy" || a.Provider != "Google" || a.LimitsSource != "agy-passive" || a.At <= 0 || a.At > now || now-a.At >= googleFresh ||
		a.TierAt != a.At || a.LimitsAt != a.At || a.Inactive || a.Unidentified || a.Failed || a.Stale ||
		!slices.Contains([]string{"free", "plus", "pro", "ultra"}, a.Tier) || len(a.Limits) == 0 || !validQuota("agy", a) {
		return false
	}
	for _, limit := range a.Limits {
		if limit.Reset > 0 && limit.Reset <= now {
			return false
		}
	}
	return true
}

// Caller holds q.mu so that a callback cannot race a decision to launch.
func (q *QuotaSync) recentGoogleLocked(id string) bool {
	now := q.now().Unix()
	if id == "" && now < q.googleRecheckUntil {
		return false
	}
	rows, err := q.store.quotasAt(q.ctx, now)
	if err != nil {
		return false
	}
	for _, a := range rows {
		if (id == "" || a.ID == id) && usableGoogleCallback(a, now) {
			return true
		}
	}
	return false
}

// ApplyAgyStatus accepts only complete, authenticated-by-association status
// projections for the single already confirmed local login. It never enrolls
// an account, opens a site, initiates inference or launches an agent.
func (q *QuotaSync) ApplyAgyStatus(v collect.Quota) {
	if q == nil || q.ctx.Err() != nil || q.store.Status().CacheOnly {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.applyGoogleLocked(v, false)
}

func (q *QuotaSync) finishReads() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.batch = nil
	q.finishLocked()
}

func (q *QuotaSync) finishTarget(id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	delete(q.targets, id)
	q.finishLocked()
}

func (q *QuotaSync) finishLocked() {
	defer q.store.notifyAccounts()
	q.status.Running = q.batch != nil || len(q.targets) != 0
	if q.status.Running {
		return
	}
	if v := q.pendingGoogle; v != nil {
		q.pendingGoogle = nil
		q.applyGoogleLocked(*v, true)
	}
	// Publish any callback before deciding whether the manual request needs a CLI.
	if d := q.pendingAll; d != nil {
		q.pendingAll = nil
		q.scheduleLocked(*d)
	}
}

func (q *QuotaSync) applyGoogleLocked(v collect.Quota, queued bool) {
	now := q.now().Unix()
	if q.ctx.Err() != nil || q.store.Status().CacheOnly || !usableGoogleCallback(v, now) || !queued && now-v.At > 10 {
		return
	}
	i := slices.IndexFunc(q.status.Sources, func(p Poll) bool { return p.Source == "agy" && p.ManualOnly })
	if i < 0 || v.At <= q.status.Sources[i].Checked {
		return
	}
	rows, err := q.store.quotasAt(q.ctx, now)
	if err != nil {
		return
	}
	old, unique := googleOwner(rows, v.ID)
	if !unique || old.ID == "" || old.Inactive {
		// A different session is evidence to recheck on a later explicit
		// discovery request, never authority to switch a card or log in.
		if !queued {
			q.googleRecheckUntil = max(q.googleRecheckUntil, v.At+googleFresh)
		}
		return
	}
	if v.At <= old.At || v.At <= old.TierAt || v.At <= old.LimitsAt {
		return
	}
	if old.LimitsSource == "agy-passive" && !old.Failed && old.Tier == v.Tier && slices.Equal(old.Limits, v.Limits) && v.At-old.At < 60 {
		return
	}
	// Check the ten-second delivery allowance only on arrival. When other
	// readers finish, recheck the active login, reset, age and read clock.
	if q.status.Running {
		if q.pendingGoogle == nil || q.pendingGoogle.At < v.At {
			q.pendingGoogle = &v
		}
		return
	}
	next := collect.Quota{Source: "agy", Provider: "Google", Email: old.Email, ID: old.ID, ProviderAccountID: old.ProviderAccountID,
		Tier: v.Tier, TierAt: v.At, At: v.At, LimitsAt: v.At, LimitsSource: "agy-passive", Limits: v.Limits}
	// Passive observations update the snapshot only. Discovery has its own
	// durable cooldown and backoff, independent of callback frequency.
	p := q.status.Sources[i]
	p.Checked = v.At
	_ = q.store.saveAccountPoll(q.ctx, p, old, &next, nil)
}
