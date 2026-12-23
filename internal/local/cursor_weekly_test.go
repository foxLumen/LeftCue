package local

import (
	"context"
	"math"
	"testing"
	"time"

	"leftcue/internal/collect"
)

func cursorAPIFixture(reset time.Time, left float64) collect.Limit {
	return collect.Limit{Name: "每周共享", Left: left, Reset: reset.Unix(), ResetAtMs: reset.UnixMilli()}
}

func TestCursorNativeBeforeBrowser(t *testing.T) {
	b := testBridge(t)
	a := grokPremiumFixture("demo", b.now)
	saveMemberFixture(t, b.store, a)
	reset := b.now.Add(4*time.Hour + 456*time.Millisecond)
	native, site := 0, 0
	success := true
	profile := a
	profile.BillingBrand, profile.Subscription = "", nil
	b.attachReaders(QuotaReader{Source: "cursor", Read: func(context.Context) (collect.Quota, error) { return profile, nil },
		CursorWeekly: func(_ context.Context, q collect.Quota) (collect.Limit, error) {
			native++
			if !success {
				return collect.Limit{}, collect.ErrCursorUsage
			}
			if q.BillingBrand != "Grok" || q.ID != a.ID {
				t.Error("unverified login")
			}
			return cursorAPIFixture(reset, 67.125), nil
		}})
	body := sampleGrok
	b.live.SetBrowserReader(func(context.Context, string, string) ([]byte, error) {
		site++
		return []byte(body), nil
	})
	b.waitForSite(connectGrok)
	if err := b.store.setGrokLimits(b.live.ctx, a.Email, []collect.Limit{cursorAPIFixture(reset, 88)}, b.now); err != nil {
		t.Fatal(err)
	}
	check := func(after int, one bool, wantNative, wantSite int) {
		t.Helper()
		b.now = b.now.Add(time.Duration(after) * time.Second)
		if one {
			b.refreshOne(a.ID, "")
		} else {
			b.live.schedule(demand{page: "accounts", section: "subscription"})
		}
		b.live.Wait()
		if native != wantNative || site != wantSite {
			t.Fatalf("native=%d site=%d", native, site)
		}
	}
	check(300, false, 1, 1)
	check(0, false, 1, 1)
	check(30, true, 2, 1)
	q := quotaByID(t, b.store, a.ID, b.now)
	if q.LimitsSource != "cursor-api" || q.LimitsAt != b.now.Unix() || len(q.Limits) != 1 || q.Limits[0] != cursorAPIFixture(reset, 67.125) {
		t.Fatal("precision or source lost")
	}
	b.waitForSite(refreshGrokSite)
	if site != 2 || quotaByID(t, b.store, a.ID, b.now).LimitsSource != "" {
		t.Fatal("explicit site refresh was suppressed")
	}
	check(300, false, 3, 2)
	success = false
	check(300, false, 4, 3)
	q = quotaByID(t, b.store, a.ID, b.now)
	if q.LimitsSource != "" || q.Limits[0] != cursorAPIFixture(reset, 78) {
		t.Fatal("website fallback failed")
	}
	success = true
	reset = reset.AddDate(0, 0, 1)
	date := b.now.AddDate(0, 0, 10).Format(time.DateOnly)
	body = `{"source":"grok","email":"demo@example.invalid","tier":"premium","used":22,"renewal":"auto","date":"` + date + `"}`
	check(86400, false, 5, 4)
	q = quotaByID(t, b.store, a.ID, b.now)
	if q.Subscription == nil || !q.Subscription.Synced || q.Subscription.Date != date ||
		q.LimitsSource != "cursor-api" || len(q.Limits) != 1 || q.Limits[0] != cursorAPIFixture(reset, 67.125) {
		t.Fatal("daily billing check lost its date or replaced the direct usage")
	}
	check(300, false, 6, 4)
}

func TestCursorNativeScopedToVerifiedPersonalLogin(t *testing.T) {
	for _, scenario := range []string{"unbound", "new-id", "new-email", "two", "inactive", "ended", "failed", "historical", "valid"} {
		t.Run(scenario, func(t *testing.T) {
			b := testBridge(t)
			a := grokPremiumFixture("demo", b.now)
			if scenario == "unbound" {
				a.BillingBrand = ""
				a.Subscription = nil
			}
			if scenario == "ended" {
				a.Subscription.Renewal = "end"
				a.Subscription.Date = b.now.AddDate(0, 0, -1).Format(time.DateOnly)
			}
			if scenario == "failed" {
				a.LimitsAt = a.At
				a.Limits = []collect.Limit{{Name: "每周共享", Left: 27}}
			}
			if scenario == "historical" {
				other := grokPremiumFixture("second", b.now)
				other.Email = a.Email
				saveMemberFixture(t, b.store, other)
			}
			saveMemberFixture(t, b.store, a)
			c := a
			c.BillingBrand, c.Subscription, c.Limits, c.LimitsAt = "", nil, nil, 0
			switch scenario {
			case "new-id":
				c.ID = "cursor-" + collect.Hash("next")
			case "new-email":
				c.Email = "other@example.invalid"
			case "inactive":
				c.SubscriptionStatus = "inactive"
			}
			rows := []collect.Quota{c}
			if scenario == "two" {
				rows = append(rows, grokPremiumFixture("second", b.now))
			}
			calls := 0
			b.attachReaders(QuotaReader{Source: "cursor", ReadAll: func(context.Context) ([]collect.Quota, error) { return rows, nil },
				CursorWeekly: func(context.Context, collect.Quota) (collect.Limit, error) {
					calls++
					if scenario == "failed" {
						return collect.Limit{}, collect.ErrCursorUsage
					}
					return cursorAPIFixture(b.now.Add(24*time.Hour), 70), nil
				}})
			b.now = b.now.Add(5 * time.Minute)
			b.live.schedule(demand{page: "accounts", section: "both"})
			b.live.Wait()
			if (calls != 0) != (scenario == "valid" || scenario == "failed") {
				t.Fatal("wrong login queried", calls)
			}
			if scenario == "valid" || scenario == "failed" {
				q := quotaByID(t, b.store, a.ID, b.now)
				if scenario == "valid" && (q.LimitsSource != "cursor-api" || len(q.Limits) != 1 || q.Limits[0] != cursorAPIFixture(b.now.Add(24*time.Hour), 70)) {
					t.Fatal("missing native reading without web connection")
				}
				if scenario == "failed" && (q.LimitsAt != a.LimitsAt || len(q.Limits) != 1 || q.Limits[0].Left != 27) {
					t.Fatal("failed attempt replaced old observation")
				}
			}
		})
	}
}
func TestCursorQueryBoundaries(t *testing.T) {
	for _, scenario := range []string{"switch", "backoff", "new-week", "manual-week"} {
		t.Run(scenario, func(t *testing.T) {
			b := testBridge(t)
			a := grokPremiumFixture("demo", b.now)
			saveMemberFixture(t, b.store, a)
			attempts, site := 0, 0
			reset := b.now.Add(7*24*time.Hour + 90*time.Second + 803*time.Millisecond)
			reader := QuotaReader{Source: "cursor", Read: func(context.Context) (collect.Quota, error) { return a, nil },
				CursorWeekly: func(context.Context, collect.Quota) (collect.Limit, error) {
					attempts++
					switch scenario {
					case "switch":
						return collect.Limit{}, collect.ErrCursorIdentity
					case "backoff":
						return collect.Limit{}, collect.ErrCursorUsage
					}
					return cursorAPIFixture(reset, 95.625), nil
				}}
			b.attachReaders(reader)
			web := func(context.Context, string, string) ([]byte, error) { site++; return []byte(sampleGrok), nil }
			b.live.SetBrowserReader(web)
			b.waitForSite(connectGrok)
			run := func(seconds int, one bool) {
				b.now = b.now.Add(time.Duration(seconds) * time.Second)
				if one {
					b.refreshOne(a.ID, "")
				} else {
					b.live.schedule(demand{page: "accounts", section: "subscription"})
				}
				b.live.Wait()
			}
			switch scenario {
			case "switch":
				before := quotaByID(t, b.store, a.ID, b.now)
				run(310, false)
				after := quotaByID(t, b.store, a.ID, b.now)
				if !after.Failed || after.At != before.At || attempts != 1 || site != 1 {
					t.Fatal("invalid identity advanced the profile or allowed a website visit", site, attempts)
				}
			case "backoff":
				run(310, false)
				b.restart()
				b.attachReaders(reader)
				b.live.SetBrowserReader(web)
				run(30, true)
				if attempts != 1 {
					t.Fatal("restart bypassed client backoff")
				}
				run(30, true)
				run(60, true)
				if attempts != 2 {
					t.Fatal("second backoff should last 120s", attempts)
				}
			case "new-week", "manual-week":
				if err := b.store.setGrokLimits(b.live.ctx, a.Email, []collect.Limit{{Name: "每周共享", Left: 17, Reset: b.now.Unix() + 90}}, b.now); err != nil {
					t.Fatal(err)
				}
				run(100, scenario == "manual-week")
				run(300, false)
				got := quotaByID(t, b.store, a.ID, b.now)
				if attempts != 2 || site != 1 || got.LimitsSource != "cursor-api" || len(got.Limits) != 1 || got.Limits[0] != cursorAPIFixture(reset, 95.625) {
					t.Fatal("precise new week must not need a second website check", attempts, site)
				}
			}
		})
	}
}

func TestCursorLegacySnapshotUpgradesOnlyAfterSuccess(t *testing.T) {
	b := testBridge(t)
	a := grokPremiumFixture("demo", b.now)
	a.Subscription.Manual, a.Subscription.Cycle, a.Subscription.Clock = true, "yearly", "08:15:30"
	end := b.now.Add(120*time.Hour + 481*time.Millisecond)
	legacy := collect.Limit{Name: "每周共享", Left: 72, ResetDayUTC: end.UTC().Format(time.DateOnly)}
	a.Limits, a.LimitsAt, a.LimitsSource = []collect.Limit{legacy}, a.At, "cursor-cli"
	saveMemberFixture(t, b.store, a)
	b.restart()
	profile := a
	profile.Limits, profile.LimitsAt, profile.LimitsSource = nil, 0, ""
	profile.BillingBrand, profile.Subscription = "", nil
	calls := 0
	b.attachReaders(QuotaReader{Source: "cursor", Read: func(context.Context) (collect.Quota, error) { return profile, nil },
		CursorWeekly: func(context.Context, collect.Quota) (collect.Limit, error) {
			calls++
			if calls == 1 {
				return collect.Limit{}, collect.ErrCursorUsage
			}
			return cursorAPIFixture(end, 71.375), nil
		}})
	for i := 0; i < 2; i++ {
		b.now = b.now.Add(5 * time.Minute)
		b.live.schedule(demand{page: "accounts", section: "both"})
		b.live.Wait()
		q := quotaByID(t, b.store, a.ID, b.now)
		if calls != i+1 || q.Failed || q.Subscription == nil || *q.Subscription != *a.Subscription || len(q.Limits) != 1 {
			t.Fatal("quota update changed the independent manual billing details or profile state")
		}
		if i == 0 && (q.LimitsSource != "cursor-cli" || q.LimitsAt != a.LimitsAt || q.Limits[0] != legacy) {
			t.Fatal("failed API read renewed or removed legacy data")
		}
		if i == 1 && (q.LimitsSource != "cursor-api" || q.LimitsAt != b.now.Unix() || q.Limits[0] != cursorAPIFixture(end, 71.375)) {
			t.Fatal("direct reading did not supersede the legacy estimate")
		}
	}
}

func TestCursorWeeklyInvalidReadingsBackOff(t *testing.T) {
	b := testBridge(t)
	b.now = b.now.Add(578 * time.Millisecond)
	valid := cursorAPIFixture(b.now.Add(7*24*time.Hour), 0)
	for name, change := range map[string]func(*collect.Limit){
		"missing name":               func(l *collect.Limit) { l.Name = "" },
		"past in observation second": func(l *collect.Limit) { *l = cursorAPIFixture(b.now.Add(-time.Millisecond), 12) },
		"expired":                    func(l *collect.Limit) { *l = cursorAPIFixture(b.now, 20) },
		"over one week":              func(l *collect.Limit) { l.ResetAtMs++ },
		"missing milliseconds":       func(l *collect.Limit) { l.ResetAtMs = 0 },
		"date only":                  func(l *collect.Limit) { l.Reset, l.ResetAtMs, l.ResetDayUTC = 0, 0, b.now.UTC().Format(time.DateOnly) },
		"conflicting seconds":        func(l *collect.Limit) { l.Reset++ },
		"invalid percent":            func(l *collect.Limit) { l.Left = math.NaN() },
	} {
		t.Run(name, func(t *testing.T) {
			item := valid
			change(&item)
			profile := grokPremiumFixture(name, b.now)
			calls := 0
			reader := QuotaReader{CursorWeekly: func(context.Context, collect.Quota) (collect.Limit, error) {
				calls++
				return item, nil
			}}
			for i := 0; i < 2; i++ {
				got, err := b.live.pollCursorWeekly(t.Context(), reader, profile)
				if err != nil || got != nil || calls != 1 {
					t.Fatal("invalid reading accepted or independently retried too early")
				}
			}
		})
	}
}
