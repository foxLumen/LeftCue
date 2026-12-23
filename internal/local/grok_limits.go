package local

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"leftcue/internal/collect"
)

// A silent system login was unavailable. This is neither a weekly API
// failure nor an authorization to prompt during a routine refresh.
var errCursorLoginUnavailable = errors.New("无法静默读取 Cursor 登录")

var errGrokLimits = errors.New("请检查 Grok 额度窗口、剩余比例和重置时间")

func grokResetInstant(l collect.Limit) time.Time {
	if l.ResetAtMs != 0 {
		return time.UnixMilli(l.ResetAtMs)
	}
	return time.Unix(l.Reset, 0)
}

func validGrokPrecision(l collect.Limit) bool {
	if l.ResetAtMs != 0 {
		return l.ResetAtMs > 0 && l.Reset > 0 && l.ResetAtMs/1000 == l.Reset && l.ResetPrecision == ""
	}
	return l.ResetPrecision == "" || l.ResetPrecision == "minute" && l.Reset > 0 && l.Reset%60 == 0
}

func validGrokLimits(limits []collect.Limit, at int64) bool {
	if len(limits) != 1 || at <= 0 {
		return false
	}
	l := limits[0]
	if l.Name != "每周共享" || l.ResetManual || math.IsNaN(l.Left) || l.Left < 0 || l.Left > 100 {
		return false
	}
	if !validGrokPrecision(l) {
		return false
	}
	// A UTC calendar date is not a reset instant. Keep it separate rather
	// than projecting a local midnight or a countdown into the payload.
	if l.ResetDayUTC != "" {
		day := time.Unix(at, 0).UTC()
		_, err := time.Parse(time.DateOnly, l.ResetDayUTC)
		return l.Reset == 0 && err == nil && l.ResetDayUTC >= day.Format(time.DateOnly) &&
			l.ResetDayUTC <= day.AddDate(0, 0, 8).Format(time.DateOnly)
	}
	// Stored LimitsAt only identifies the observation second. The exact
	// eight-day upper bound is checked against the live clock on intake.
	return l.Reset == 0 || l.Reset > 0 && l.Reset <= at+8*86400 && grokResetInstant(l).After(time.Unix(at, 0))
}

func grokPremium(q collect.Quota, now time.Time) bool {
	if q.Source != "cursor" || q.Provider != "Cursor" || q.BillingBrand != "Grok" ||
		!strings.EqualFold(q.Tier, "premium") || slices.Contains(q.Previous, "tier") ||
		!slices.Contains([]string{"", "active", "canceled", "cancelled"}, strings.ToLower(q.SubscriptionStatus)) {
		return false
	}
	if q.Renewal == "end" && q.Until > 0 && q.Until <= now.Unix() {
		return false
	}
	sub := q.Subscription
	if sub == nil || sub.Renewal != "end" {
		return true
	}
	// An imported date without an exact local time remains valid that day.
	if sub.Clock == "" {
		return sub.Date >= now.Format(time.DateOnly)
	}
	local := sub.Date + " " + sub.Clock
	end, err := time.ParseInLocation(time.DateTime, local, now.Location())
	return err == nil && end.Format(time.DateTime) == local && end.After(now)
}

func grokResetDay(l collect.Limit) string {
	if l.Reset > 0 {
		return time.Unix(l.Reset, 0).UTC().Format(time.DateOnly)
	}
	return l.ResetDayUTC
}

// A local supplement is the only stored representation with both fields.
// Validate the original observation and the supplemental UTC time separately.
func storedGrokWindow(q collect.Quota) (collect.Limit, bool) {
	if len(q.Limits) != 1 {
		return collect.Limit{}, false
	}
	l := q.Limits[0]
	raw := l
	if l.ResetManual {
		if !validGrokPrecision(l) || !grokResetInstant(l).After(time.Unix(q.LimitsAt, 0)) || grokResetDay(l) != l.ResetDayUTC {
			return collect.Limit{}, false
		}
		raw.Reset, raw.ResetAtMs, raw.ResetManual, raw.ResetPrecision = 0, 0, false, ""
	}
	return l, validGrokLimits([]collect.Limit{raw}, q.LimitsAt)
}

func applyBrowserLimits(q *collect.Quota, limits []collect.Limit, now time.Time, preferCursorFor int64) error {
	if preferCursorFor > 0 && q.LimitsSource == "cursor-api" && currentCursorUsage(*q, now.Unix(), preferCursorFor) {
		return nil
	}
	return updateGrokLimits(q, limits, now)
}

func updateGrokLimits(q *collect.Quota, limits []collect.Limit, now time.Time) error {
	at := now.Unix()
	if !grokPremium(*q, now) || q.LimitsAt > at || !validGrokLimits(limits, at) {
		return errGrokLimits
	}
	l := limits[0]
	if l.ResetAtMs != 0 {
		end := grokResetInstant(l)
		if !end.After(now) || end.After(now.Add(8*24*time.Hour)) {
			return errGrokLimits
		}
	}
	if old, ok := storedGrokWindow(*q); ok {
		day := grokResetDay(old)
		// A percentage alone does not indicate a new window. Carry a
		// known date or instant up to and including its UTC reset day.
		usedOnly := l.Reset == 0 && l.ResetDayUTC == "" && day >= now.UTC().Format(time.DateOnly)
		sameDay := old.Reset > 0 && l.ResetDayUTC == day
		// A manual fraction is supplementary only while the official
		// clock still agrees at the precision it actually reports.
		sameMinute := l.ResetPrecision == "minute" && !old.ResetManual && old.Reset/60 == l.Reset/60
		agrees := old.Reset == l.Reset || l.ResetPrecision == "minute" && old.Reset/60 == l.Reset/60
		coarser := old.ResetAtMs != 0 && l.ResetAtMs == 0 && day == grokResetDay(l) && (!old.ResetManual || agrees)
		if usedOnly || sameDay || sameMinute || coarser {
			// A less specific reading must not make an expired balance current.
			if old.Reset > 0 && !grokResetInstant(old).After(now) {
				return errGrokLimits
			}
			old.Left = l.Left
			l = old
		}
	}
	q.Limits, q.LimitsAt, q.LimitsSource = []collect.Limit{l}, at, ""
	return nil
}

func preserveGrokLimits(v *collect.Quota, old collect.Quota) {
	l, ok := storedGrokWindow(old)
	if len(v.Limits) != 0 || v.LimitsAt != 0 || !ok {
		return
	}
	now := time.Unix(v.At, 0)
	if !grokPremium(*v, now) || !grokPremium(old, now) {
		return
	}
	// Retain an elapsed instant through its UTC day so the UI can show
	// "pending refresh" and another date-only poll cannot revive the balance.
	if day := grokResetDay(l); day != "" && day < now.UTC().Format(time.DateOnly) {
		return
	}
	v.Limits, v.LimitsAt, v.LimitsSource = []collect.Limit{l}, old.LimitsAt, old.LimitsSource
}

// A local Premium label alone does not identify the billing product.
// Match the existing confirmed identity before issuing a request.
func (q *QuotaSync) cursorWeekly(ctx context.Context, reader QuotaReader, profile collect.Quota) (*collect.Limit, error) {
	now := q.now()
	if !validQuota("cursor", profile) || !collect.ValidEmail(profile.Email) {
		return nil, nil
	}
	rows, err := q.store.quotasAt(ctx, now.Unix())
	if err != nil {
		return nil, err
	}
	for _, old := range rows {
		if old.Inactive || old.ID != profile.ID || !strings.EqualFold(old.Email, profile.Email) || !grokPremium(old, now) {
			continue
		}
		profile.At = now.Unix()
		preserveQuota(&profile, old)
		if grokPremium(profile, now) {
			owner, err := q.store.snapshotOwner(ctx, q.store.db, "cursor", profile.Email)
			if err != nil || owner != profile.ID {
				return nil, collect.ErrCursorIdentity
			}
			return q.pollCursorWeekly(ctx, reader, profile)
		}
		break
	}
	return nil, nil
}

func (s *Store) cursorWeeklyRetry(ctx context.Context, id string) (next int64, failures int, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT next_check,failures FROM account_polls WHERE source='cursor-weekly' AND id=?", id).Scan(&next, &failures)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return
}

// The weekly lookup and the profile have different failure domains. A
// healthy profile must not clear the usage retry delay, even after restart.
func (q *QuotaSync) pollCursorWeekly(ctx context.Context, reader QuotaReader, profile collect.Quota) (*collect.Limit, error) {
	next, failures, err := q.store.cursorWeeklyRetry(ctx, profile.ID)
	if err != nil {
		return nil, err
	}
	if next > q.now().Unix() {
		return nil, nil
	}
	l, err := reader.CursorWeekly(ctx, profile)
	if err != nil && !errors.Is(err, collect.ErrCursorUsage) {
		return nil, err
	}
	observed := q.now()
	now := observed.Unix()
	if err == nil && l == (collect.Limit{}) {
		return nil, errCursorLoginUnavailable
	}
	// A new reading always carries the precise end of the current week.
	// Date-only CLI observations remain valid in history, never as API data.
	if err != nil || l.ResetAtMs <= observed.UnixMilli() || l.ResetAtMs > observed.Add(7*24*time.Hour).UnixMilli() ||
		!validGrokLimits([]collect.Limit{l}, now) {
		failures = min(failures+1, 5)
		next = now + min(60<<(failures-1), int64(900))
		_, err = q.store.db.ExecContext(ctx, "INSERT OR REPLACE INTO account_polls(source,id,checked,next_check,failures) VALUES('cursor-weekly',?,?,?,?)", profile.ID, now, next, failures)
		return nil, err
	}
	if failures > 0 {
		if _, err = q.store.db.ExecContext(ctx, "DELETE FROM account_polls WHERE source='cursor-weekly' AND id=?", profile.ID); err != nil {
			return nil, err
		}
	}
	return &l, nil
}

// Reconcile with the latest row inside the write transaction. The browser
// may have learned the exact reset while the request was in flight.
func mergeProfile(v *collect.Quota, old collect.Quota, weekly *collect.Limit) error {
	// An incomplete profile (e.g. while the desktop WAL is pending) must
	// neither borrow a previous plan for a request nor erase verified usage.
	if old.Source == "cursor" && old.ID == v.ID && old.BillingBrand == "Grok" && old.Email != "" &&
		(!strings.EqualFold(v.Email, old.Email) || old.Tier != "" && v.Tier == "") {
		return collect.ErrCursorIdentity
	}
	preserveQuota(v, old)
	if weekly == nil || old.ID != v.ID || !strings.EqualFold(old.Email, v.Email) {
		return nil
	}
	now := time.Unix(v.At, 0)
	if !grokPremium(old, now) || !grokPremium(*v, now) {
		return nil
	}
	if l, ok := storedGrokWindow(old); ok && l.Reset > 0 && grokResetInstant(l).After(now) && grokResetDay(l) != grokResetDay(*weekly) {
		return nil
	}
	if updateGrokLimits(v, []collect.Limit{*weekly}, now) == nil {
		v.LimitsSource = "cursor-api"
	}
	return nil
}

func (s *Store) setGrokLimits(ctx context.Context, email string, limits []collect.Limit, now time.Time) error {
	if !validGrokLimits(limits, now.Unix()) {
		return errGrokLimits
	}
	return s.editGrokQuota(ctx, email, now, func(q *collect.Quota) error {
		return updateGrokLimits(q, limits, now)
	})
}

func (s *Store) editGrokQuota(ctx context.Context, email string, now time.Time, edit func(*collect.Quota) error) error {
	email = strings.TrimSpace(email)
	if s.Status().CacheOnly || email == "" || !collect.ValidEmail(email) {
		return errSubscriptionMismatch
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id, err := s.snapshotOwner(ctx, tx, "cursor", email)
	if err != nil {
		return err
	}
	q, err := s.activeSubscriber(ctx, tx, "cursor", id, now.Unix())
	if err != nil || !strings.EqualFold(q.Email, email) || !grokPremium(q, now) || q.LimitsAt > now.Unix() {
		return errSubscriptionMismatch
	}
	if err := edit(&q); err != nil {
		return err
	}
	data, err := s.encodeQuota(q)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "UPDATE account_snapshots SET payload=? WHERE source='cursor' AND id=?", string(data), id)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errSubscriptionMismatch
	}
	return tx.Commit()
}
