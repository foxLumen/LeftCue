package local

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"leftcue/internal/collect"
)

func grokPremiumFixture(name string, now time.Time) collect.Quota {
	return collect.Quota{
		ID: "cursor-" + collect.Hash(name), Source: "cursor", Provider: "Cursor",
		Email: name + "@example.invalid", BillingBrand: "Grok", Tier: "premium",
		SubscriptionStatus: "active", At: now.Unix() - 60, ProfileAt: now.Unix() - 1000,
		Subscription: &collect.SubscriptionDate{
			Source: "grok", Tier: "premium", Renewal: "auto", Date: now.AddDate(0, 0, 7).Format(time.DateOnly),
		},
	}
}

func quotaByID(t *testing.T, s *Store, id string, at time.Time) collect.Quota {
	t.Helper()
	rows, err := s.quotasAt(context.Background(), at.Unix())
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range rows {
		if q.ID == id {
			return q
		}
	}
	t.Fatal("missing quota")
	return collect.Quota{}
}

func TestSetGrokLimitsTransactional(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	now := time.Date(2030, 1, 20, 12, 34, 0, 0, time.Local)
	first, q := grokPremiumFixture("first", now), grokPremiumFixture("second", now)
	if err := s.saveSnapshots(ctx, Poll{Source: "cursor", Checked: q.At}, []collect.Quota{first, q}); err != nil {
		t.Fatal(err)
	}
	first.Suffix = quotaByID(t, s, first.ID, now).Suffix
	q.Suffix = quotaByID(t, s, q.ID, now).Suffix
	limits := []collect.Limit{{Name: "每周共享", Left: 0, ResetDayUTC: now.UTC().AddDate(0, 0, 3).Format(time.DateOnly)}}
	if err := s.setGrokLimits(ctx, strings.ToUpper(q.Email), limits, now); err != nil {
		t.Fatal(err)
	}
	q.Limits, q.LimitsAt = limits, now.Unix()
	unchanged := func() {
		t.Helper()
		if !reflect.DeepEqual(quotaByID(t, s, q.ID, now), q) || !reflect.DeepEqual(quotaByID(t, s, first.ID, now), first) {
			t.Fatal("changed a different profile, original timestamp or saved snapshot")
		}
	}
	unchanged()
	for _, invalid := range [][]collect.Limit{
		nil, {limits[0], limits[0]}, {{Name: "arbitrary label", Left: 10}},
		{{Name: limits[0].Name, Left: -1}}, {{Name: limits[0].Name, Left: 100.1}},
		{{Name: limits[0].Name, Left: math.NaN()}}, {{Name: limits[0].Name, Left: math.Inf(1)}},
		{{Name: limits[0].Name, Reset: -1}}, {{Name: limits[0].Name, Reset: 60}},
		{{Name: limits[0].Name, Reset: now.Unix()}}, {{Name: limits[0].Name, Reset: now.UnixMilli()}},
	} {
		if !errors.Is(s.setGrokLimits(ctx, q.Email, invalid, now), errGrokLimits) {
			t.Fatal("accepted invalid quota window")
		}
	}
	for _, bad := range []string{"", "bad address", "missing@example.invalid", "Name <second@example.invalid>"} {
		if !errors.Is(s.setGrokLimits(ctx, bad, limits, now), errSubscriptionMismatch) {
			t.Fatal("accepted wrong profile")
		}
	}
	updated := []collect.Limit{{Name: limits[0].Name, Left: 42.5}}
	if err := s.setGrokLimits(ctx, q.Email, updated, now.Add(-time.Second)); err == nil {
		t.Fatal("older observation replaced newer quota")
	}
	if _, err := s.db.Exec(`CREATE TRIGGER fail_limit BEFORE UPDATE ON account_snapshots BEGIN SELECT RAISE(ABORT,'test'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.setGrokLimits(ctx, q.Email, updated, now.Add(time.Second)); err == nil {
		t.Fatal("transaction failure not reported")
	}
	unchanged()
	if _, err := s.db.Exec("DROP TRIGGER fail_limit"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if err := s.setGrokLimits(ctx, q.Email, updated, now); err != nil {
		t.Fatal(err)
	}
	// The percentage changed without a new window. Keep the verified day.
	q.Limits = []collect.Limit{{Name: updated[0].Name, Left: updated[0].Left, ResetDayUTC: limits[0].ResetDayUTC}}
	q.LimitsAt = now.Unix()
	unchanged()
	s.UseCacheOnly()
	if err := s.setGrokLimits(ctx, q.Email, limits, now); err == nil {
		t.Fatal("cache-only accepted an import")
	}
	unchanged()
}

func TestGrokLimitsRequireCurrentVerifiedSubscriber(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2030, 1, 20, 12, 0, 0, 0, time.Local)
	limits := []collect.Limit{{Name: "每周共享", Left: 35}}
	for _, change := range []func(*collect.Quota){
		func(q *collect.Quota) { q.BillingBrand = "" },
		func(q *collect.Quota) { q.Tier = "free" },
		func(q *collect.Quota) { q.Tier = "" },
		func(q *collect.Quota) { q.SubscriptionStatus = "expired" },
		func(q *collect.Quota) { q.Previous = []string{"tier"} },
		func(q *collect.Quota) { q.At = now.Add(-2 * quotaInterval).Unix() },
		func(q *collect.Quota) { q.At = now.Unix() + 1 },
		func(q *collect.Quota) { q.Unidentified = true },
		func(q *collect.Quota) { q.Until, q.Renewal = now.Unix(), "end" },
		func(q *collect.Quota) { q.Subscription.Renewal, q.Subscription.Date = "end", "2030-01-19" },
	} {
		s := openTest(t)
		q := grokPremiumFixture("primary", now)
		change(&q)
		saveMemberFixture(t, s, q)
		if !errors.Is(s.setGrokLimits(ctx, q.Email, limits, now), errSubscriptionMismatch) {
			t.Fatal("unverified, inactive, stale or expired plan accepted")
		}
	}
	s := openTest(t)
	a, b := grokPremiumFixture("first", now), grokPremiumFixture("second", now)
	saveMemberFixture(t, s, a)
	saveMemberFixture(t, s, b)
	if err := s.setGrokLimits(ctx, a.Email, limits, now); err == nil {
		t.Fatal("accepted inactive account")
	}
	b.Email = strings.ToUpper(a.Email)
	if err := s.saveSnapshots(ctx, Poll{Source: "cursor", Checked: a.At}, []collect.Quota{a, b}); err == nil {
		t.Fatal("changed verified owner under the same ID")
	}
	b = grokPremiumFixture("third", now)
	b.Email = strings.ToUpper(a.Email)
	if err := s.saveSnapshots(ctx, Poll{Source: "cursor", Checked: a.At}, []collect.Quota{a, b}); err != nil {
		t.Fatal(err)
	}
	if err := s.setGrokLimits(ctx, a.Email, limits, now); err == nil {
		t.Fatal("accepted ambiguous login")
	}
	saveMemberFixture(t, s, a)
	if err := s.setGrokLimits(ctx, a.Email, limits, now); err == nil {
		t.Fatal("accepted ambiguous historical identity")
	}
}

func TestGrokLimitsIndependentOfCursorPolls(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	now := time.Date(2030, 1, 20, 12, 0, 0, 0, time.Local)
	q := grokPremiumFixture("current", now)
	q.SubscriptionStatus, q.Subscription.Renewal, q.Subscription.Date = "canceled", "end", "2030-01-20"
	saveMemberFixture(t, s, q)
	limits := []collect.Limit{{Name: "每周共享", Left: 100, Reset: now.Unix() + 1900}}
	if err := s.setGrokLimits(ctx, q.Email, limits, now); err != nil {
		t.Fatal(err)
	}
	failure := Poll{Source: q.Source, Checked: now.Unix() + 2, Failures: 1}
	if err := s.saveQuota(ctx, failure, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.setGrokLimits(ctx, q.Email, limits, now.Add(time.Minute)); err == nil {
		t.Fatal("accepted a failed current profile")
	}
	old := quotaByID(t, s, q.ID, now.Add(time.Minute))
	if !old.Failed || !old.Stale || old.LimitsAt != now.Unix() || !reflect.DeepEqual(old.Limits, limits) {
		t.Fatal("failed profile poll erased successful observation")
	}
	fresh := q
	fresh.Email, fresh.Tier, fresh.SubscriptionStatus = strings.ToUpper(q.Email), "Premium", ""
	fresh.BillingBrand, fresh.Subscription, fresh.At = "", nil, now.Add(quotaInterval).Unix()
	saveMemberFixture(t, s, fresh)
	restored := quotaByID(t, s, q.ID, now.Add(quotaInterval))
	if restored.Failed || restored.Stale || restored.At != fresh.At || restored.LimitsAt != now.Unix() ||
		!reflect.DeepEqual(restored.Limits, limits) || restored.BillingBrand != "Grok" {
		t.Fatal("profile refresh lost quotas or changed the independent timestamp")
	}
	for _, change := range []func(*collect.Quota){
		func(v *collect.Quota) { v.ID = "cursor-" + collect.Hash("other") },
		func(v *collect.Quota) { v.Email = "other@example.invalid" },
		func(v *collect.Quota) { v.Email = "" },
		func(v *collect.Quota) { v.Tier = "team" },
		func(v *collect.Quota) { v.Tier = "" },
		func(v *collect.Quota) { v.SubscriptionStatus = "expired" },
		func(v *collect.Quota) { v.At = now.AddDate(0, 0, 1).Unix() },
	} {
		v := fresh
		change(&v)
		preserveQuota(&v, restored)
		if v.LimitsAt != 0 || len(v.Limits) != 0 {
			t.Fatal("window crossed account, plan, or expiry")
		}
	}
	fresh.At = now.Unix() + 1900
	saveMemberFixture(t, s, fresh)
	after := quotaByID(t, s, q.ID, time.Unix(fresh.At, 0))
	if after.LimitsAt != now.Unix() || !reflect.DeepEqual(after.Limits, limits) {
		t.Fatal("same-day refresh dropped the exact expired reset instant")
	}
}

func TestGrokLimitsUTCDateOnly(t *testing.T) {
	now := time.Date(2032, 3, 1, 1, 30, 0, 0, time.FixedZone("E", 8*60*60))
	// UTC is still February 29; both edges of the eight-day interval are valid.
	for _, date := range []string{"2032-02-29", "2032-03-08"} {
		window := []collect.Limit{{Name: "每周共享", Left: 42, ResetDayUTC: date}}
		if !validGrokLimits(window, now.Unix()) {
			t.Fatal("valid UTC window rejected")
		}
		window[0].Reset = now.Unix() + 3600
		if validGrokLimits(window, now.Unix()) {
			t.Fatal("mixed date-only and exact reset time")
		}
	}
	for _, date := range []string{"2032-02-28", "2032-02-30", "2032-03-09", "2032-3-1", "2032-03-01T00:00:00Z"} {
		if validGrokLimits([]collect.Limit{{Name: "每周共享", Left: 42, ResetDayUTC: date}}, now.Unix()) {
			t.Fatal("invalid date accepted")
		}
	}
	q := grokPremiumFixture("day", now)
	q.LimitsAt, q.Limits = now.Unix(), []collect.Limit{{Name: "每周共享", Left: 42, ResetDayUTC: "2032-02-29"}}
	fresh := grokPremiumFixture("day", now)
	fresh.BillingBrand, fresh.Subscription, fresh.At = "", nil, now.Add(time.Hour).Unix()
	preserveQuota(&fresh, q)
	if fresh.LimitsAt != q.LimitsAt || !reflect.DeepEqual(fresh.Limits, q.Limits) {
		t.Fatal("local date discarded a still-current UTC window or invented a time")
	}
	next := grokPremiumFixture("day", now)
	next.BillingBrand, next.Subscription, next.At = "", nil, now.Add(7*time.Hour).Unix()
	preserveQuota(&next, q)
	if next.LimitsAt != 0 || len(next.Limits) != 0 {
		t.Fatal("quota crossed its UTC reset day")
	}
}
