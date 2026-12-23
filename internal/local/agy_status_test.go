package local

import (
	"context"
	"encoding/json"
	"errors"
	"leftcue/internal/collect"
	"slices"
	"testing"
	"time"
)

func verifiedGoogle(now time.Time, name string) collect.Quota {
	v := memberFixture(name, now)
	v.ID = "agy-" + collect.Hash("email", v.Email)
	v.Tier, v.TierAt = "ultra", v.At
	v.Limits = []collect.Limit{{Name: "Gemini · 每周", Left: 72, Reset: now.Add(24 * time.Hour).Unix()}}
	v.LimitsAt, v.LimitsSource = v.At, "agy-session"
	return v
}
func observedGoogle(now time.Time, owner string) collect.Quota {
	v := verifiedGoogle(now, owner)
	v.Email = ""
	v.Limits[0].Left = 0
	v.LimitsSource = "agy-passive"
	return v
}
func TestAgyPassivePreferredAndExpiry(t *testing.T) {
	b := testBridge(t)
	a := verifiedGoogle(b.now, "one")
	credits := 9.0
	a.Credits = &credits
	a.Subscription = &collect.SubscriptionDate{Source: "play", Tier: a.Tier, Date: "2041-02-03", Renewal: "auto", At: a.At}
	saveMemberFixture(t, b.store, a)
	scheduled, requested := 0, 0
	b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: func(context.Context) (collect.Quota, error) { scheduled++; return a, nil }, ReadGoogle: func(ctx context.Context, email string) (collect.Quota, error) {
		requested++
		if email != a.Email {
			t.Error("untargeted session")
		}
		v := verifiedGoogle(b.now, "one")
		return v, nil
	}})
	b.now = b.now.Add(time.Minute)
	observed := observedGoogle(b.now, "one")
	b.live.ApplyAgyStatus(observed)
	check := func(want int64) {
		t.Helper()
		v := quotaByID(t, b.store, a.ID, b.now)
		if v.At != want || v.LimitsAt != want || v.TierAt != want || v.LimitsSource != "agy-passive" || v.Limits[0].Left != 0 || v.Subscription == nil || v.Credits == nil || *v.Credits != 9 {
			t.Fatal("lost or altered unified observation")
		}
	}
	check(b.now.Unix())
	b.now = b.now.Add(time.Second)
	b.live.ApplyAgyStatus(observed)
	dup := observed
	dup.At++
	dup.LimitsAt++
	dup.TierAt++
	b.live.ApplyAgyStatus(dup)
	check(observed.At)
	b.refreshOne(a.ID, "recent")
	if b.live.startAntigravity() != "recent" {
		t.Fatal("new session despite fresh callback")
	}
	b.restart()
	b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: bTestNoSession(t), ReadGoogle: func(ctx context.Context, email string) (collect.Quota, error) {
		requested++
		if email != a.Email {
			t.Error("unscoped read")
		}
		return verifiedGoogle(b.now, "one"), nil
	}})
	b.now = b.now.Add(4 * time.Minute)
	b.refreshOne(a.ID, "recent")
	b.now = b.now.Add(time.Minute)
	b.refreshOne(a.ID, "")
	b.live.Wait()
	v := quotaByID(t, b.store, a.ID, b.now)
	if requested != 1 || scheduled != 0 || v.LimitsSource != "agy-session" || v.Limits[0].Left != 72 || v.Credits == nil || v.Subscription == nil {
		t.Fatal("incorrect fallback, loss of old fields or duplicate query")
	}
}
func bTestNoSession(t *testing.T) func(context.Context) (collect.Quota, error) {
	return func(context.Context) (collect.Quota, error) {
		t.Error("unexpected client execution")
		return collect.Quota{}, errors.New("unexpected")
	}
}
func TestAgyPassiveRejectsUnverified(t *testing.T) {
	b := testBridge(t)
	a := verifiedGoogle(b.now, "one")
	other := verifiedGoogle(b.now, "two")
	saveMemberFixture(t, b.store, other)
	saveMemberFixture(t, b.store, a)
	b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: bTestNoSession(t)})
	b.now = b.now.Add(10 * time.Minute)
	for _, scenario := range []string{"older", "delayed", "future", "unknown", "different", "no tier", "no limits", "expired", "not a status"} {
		f := observedGoogle(b.now, "one")
		switch scenario {
		case "older":
			f = observedGoogle(b.now.Add(-11*time.Minute), "one")
		case "delayed":
			f = observedGoogle(b.now.Add(-time.Minute), "one")
		case "future":
			f = observedGoogle(b.now.Add(time.Minute), "one")
		case "different":
			f.ID = other.ID
		case "unknown":
			f.ID = "agy-" + collect.Hash("unknown")
		case "no tier":
			f.Tier = ""
		case "no limits":
			f.Limits = nil
		case "expired":
			f.Limits[0].Reset = b.now.Unix()
		case "not a status":
			f.LimitsSource = "agy-session"
		}
		b.live.ApplyAgyStatus(f)
		v := quotaByID(t, b.store, a.ID, b.now)
		if v.At != a.At || !slices.Equal(v.Limits, a.Limits) || !quotaByID(t, b.store, other.ID, b.now).Inactive {
			t.Fatal(scenario)
		}
	}
	f := observedGoogle(b.now, "one")
	b.store.UseCacheOnly()
	b.live.ApplyAgyStatus(f)
	if quotaByID(t, b.store, a.ID, b.now).At != a.At {
		t.Fatal("cache-only write")
	}
}
func TestAgyLegacyButtonSingleFlight(t *testing.T) {
	b := testBridge(t)
	a := verifiedGoogle(b.now, "one")
	saveMemberFixture(t, b.store, a)
	b.now = b.now.Add(6 * time.Minute)
	started, finish := make(chan struct{}), make(chan struct{})
	b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: bTestNoSession(t), ReadGoogle: func(ctx context.Context, email string) (collect.Quota, error) {
		close(started)
		<-finish
		return verifiedGoogle(b.now, "one"), nil
	}})
	var result accountRefreshResult
	raw := b.call("POST", "/api/refresh-membership", grokTestOrigin, `{"id":"`+a.ID+`"}`, 200)
	if json.Unmarshal(raw, &result) != nil || !result.Started {
		t.Fatal("old client request did not join new flow")
	}
	<-started
	b.refreshOne(a.ID, "busy")
	b.live.ApplyAgyStatus(observedGoogle(b.now.Add(-time.Second), "one"))
	close(finish)
	b.live.Wait()
	got := quotaByID(t, b.store, a.ID, b.now)
	if got.LimitsSource != "agy-session" || got.Limits[0].Left != 72 {
		t.Fatal("late observation replaced new reading")
	}
	b.refreshOne(a.ID, "cooldown")
}

func TestAgyLegacyIdentity(t *testing.T) {
	for _, mode := range []string{"target", "discover", "passive", "ambiguous", "ambiguous-passive"} {
		t.Run(mode, func(t *testing.T) {
			b := testBridge(t)
			old := verifiedGoogle(b.now, "old")
			old.ID = "agy-" + collect.Hash("legacy-account")
			old.Email = "Old@example.invalid"
			old.ProviderAccountID = "legacy-account"
			credits := 7.0
			old.Credits = &credits
			old.Subscription = &collect.SubscriptionDate{Source: "play", Tier: old.Tier, Date: "2040-01-02", Manual: true, Renewal: "auto", At: old.At}
			ambiguous := mode == "ambiguous" || mode == "ambiguous-passive"
			if ambiguous {
				sibling := old
				sibling.ID = "agy-" + collect.Hash("second-account")
				saveMemberFixture(t, b.store, sibling)
			}
			saveMemberFixture(t, b.store, old)
			b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: func(context.Context) (collect.Quota, error) {
				return verifiedGoogle(b.now, "old"), nil
			}})
			b.now = b.now.Add(time.Minute)
			switch mode {
			case "target":
				b.refreshOne(old.ID, "")
			case "passive", "ambiguous-passive":
				b.live.ApplyAgyStatus(observedGoogle(b.now, "old"))
			default:
				if r := b.live.startAntigravity(); r != "" {
					t.Fatal(r)
				}
			}
			b.live.Wait()
			got := quotaByID(t, b.store, old.ID, b.now)
			rows, err := b.store.quotasAt(t.Context(), b.now.Unix())
			if err != nil || got.Inactive || got.ProviderAccountID != old.ProviderAccountID || got.Credits == nil || *got.Credits != credits || got.Subscription == nil || !got.Subscription.Manual {
				t.Fatal("lost existing account or binding")
			}
			if ambiguous {
				if got.At != old.At || len(rows) != 2 {
					t.Fatal("ambiguous owner was updated")
				}
			} else if got.At != b.now.Unix() || got.Failed || len(rows) != 1 {
				t.Fatal("legacy ID lost")
			}
		})
	}
}

func TestAgyDelayedDelivery(t *testing.T) {
	for _, mode := range []string{"slow", "failed", "expired", "reset"} {
		t.Run(mode, func(t *testing.T) {
			b := testBridge(t)
			a := verifiedGoogle(b.now, "old")
			saveMemberFixture(t, b.store, a)
			b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: bTestNoSession(t)})
			b.now = b.now.Add(time.Minute)
			v := observedGoogle(b.now, "old")
			if mode == "reset" {
				v.Limits[0].Reset = v.At + 18
			}
			b.live.status.Running = true
			b.live.ApplyAgyStatus(v)
			if b.live.pendingGoogle == nil {
				t.Fatal("timely observation not queued")
			}
			b.now = b.now.Add(20 * time.Second)
			if mode == "failed" {
				p := &b.live.status.Sources[0]
				p.Checked, p.Next, p.Failures = v.At+2, v.At+62, 1
				if err := b.store.saveAccountPoll(t.Context(), *p, a, nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "expired" {
				b.now = b.now.Add(5 * time.Minute)
			}
			b.live.finishReads()
			got := quotaByID(t, b.store, a.ID, b.now)
			if mode == "failed" || mode == "slow" {
				b.restart()
				b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: bTestNoSession(t)})
				clock := b.live.Status().Sources[0]
				if mode == "failed" && (clock.Checked != v.At+2 || clock.Next != v.At+62 || !got.Failed) ||
					mode == "slow" && clock.Checked != a.At {
					t.Fatal("passive callback moved the manual retry clock")
				}
			}
			if (got.At == v.At) != (mode == "slow") || mode == "failed" && b.live.Status().Sources[0].Failures != 1 {
				t.Fatal("incorrect queued frame timing")
			}
		})
	}
}

func TestAgyDifferentCallbackAllowsDiscovery(t *testing.T) {
	b := testBridge(t)
	a := verifiedGoogle(b.now, "one")
	saveMemberFixture(t, b.store, a)
	b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: func(context.Context) (collect.Quota, error) { return verifiedGoogle(b.now, "two"), nil }})
	b.now = b.now.Add(time.Minute)
	b.live.ApplyAgyStatus(observedGoogle(b.now, "one"))
	b.live.ApplyAgyStatus(observedGoogle(b.now, "two"))
	b.now = b.now.Add(time.Second)
	frame := observedGoogle(b.now, "one")
	frame.Limits[0].Left = 22
	b.live.ApplyAgyStatus(frame)
	b.refreshOne(a.ID, "recent")
	if r := b.live.startAntigravity(); r != "" {
		t.Fatal(r)
	}
	b.live.Wait()
	if !quotaByID(t, b.store, a.ID, b.now).Inactive {
		t.Fatal("requested verification did not discover new login")
	}
}

func TestAgyNewFrameAfterFailedManualCheck(t *testing.T) {
	b := testBridge(t)
	a := verifiedGoogle(b.now, "one")
	saveMemberFixture(t, b.store, a)
	b.now = b.now.Add(time.Minute)
	b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: func(context.Context) (collect.Quota, error) { return collect.Quota{}, errors.New("unavailable") }})
	b.refreshOne(a.ID, "")
	b.live.Wait()
	if !quotaByID(t, b.store, a.ID, b.now).Failed {
		t.Fatal("failure not recorded")
	}
	b.now = b.now.Add(time.Second)
	b.live.ApplyAgyStatus(observedGoogle(b.now, "one"))
	b.restart()
	b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: bTestNoSession(t)})
	got := quotaByID(t, b.store, a.ID, b.now)
	if got.Failed || got.Stale || b.live.Status().Sources[0].Failures != 1 {
		t.Fatal("manual cooldown and current observation must be independent")
	}
	body := `{"id":"` + a.ID + `","email":"` + a.Email + `","source":"play","tier":"ultra","date":"` + b.now.AddDate(0, 0, 3).Format(time.DateOnly) + `","renewal":"auto"}`
	b.call("POST", "/api/import/subscription", grokTestOrigin, body, 200)
	if quotaByID(t, b.store, a.ID, b.now).Subscription == nil {
		t.Fatal("verified login did not recover for Play")
	}
	b.now = b.now.Add(time.Minute)
	b.refreshOne(a.ID, "recent")
}
