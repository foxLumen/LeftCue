package local

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"leftcue/internal/collect"
)

func TestAuthorizeCursorIsExplicitAndScoped(t *testing.T) {
	for _, mode := range []string{"allowed", "unconfirmed", "unsupported", "changed", "denied"} {
		t.Run(mode, func(t *testing.T) {
			b := testBridge(t)
			a := grokPremiumFixture("demo", b.now)
			if mode == "unconfirmed" {
				a.BillingBrand = ""
				a.Subscription = nil
			}
			saveMemberFixture(t, b.store, a)
			regular, interactive := 0, 0
			profile := a
			profile.BillingBrand = ""
			profile.Subscription = nil
			reader := QuotaReader{Source: "cursor", Read: func(context.Context) (collect.Quota, error) { return profile, nil },
				CursorWeekly: func(context.Context, collect.Quota) (collect.Limit, error) { regular++; return collect.Limit{}, nil }}
			if mode != "unsupported" {
				reader.CursorAuthorize = func(ctx context.Context, v collect.Quota) (collect.Limit, error) {
					interactive++
					if v.ID != a.ID || v.BillingBrand != "Grok" {
						t.Error("wrong target")
					}
					if mode == "denied" {
						return collect.Limit{}, collect.ErrCursorUsage
					}
					return collect.Limit{Name: "每周共享", Left: 62.75, Reset: b.now.Unix() + 7200, ResetAtMs: (b.now.Unix()+7200)*1000 + 555}, nil
				}
			}
			b.attachReaders(reader)
			if reason, _ := b.live.startAccount(b.live.ctx, a.ID, true); reason == "" {
				t.Fatal("authorization without a failed silent check")
			}
			b.now = b.now.Add(5 * time.Minute)
			b.refreshOne(a.ID, "")
			b.live.Wait()
			if interactive != 0 || mode != "unconfirmed" && regular != 1 {
				t.Fatal("regular refresh prompted or skipped", regular)
			}
			b.now = b.now.Add(time.Minute)
			if mode == "changed" {
				profile.Email = "different@example.invalid"
			}
			const path = "/api/authorize-cursor"
			body := `{"id":"` + a.ID + `"}`
			b.call("POST", path, grokTestOrigin, `{"id":"`+a.ID+`","url":"other"}`, 400)
			var r accountRefreshResult
			raw := b.call("POST", path, grokTestOrigin, body, 200)
			b.live.Wait()
			if json.Unmarshal(raw, &r) != nil || r.Started != (mode != "unsupported" && mode != "unconfirmed") {
				t.Fatal(mode, r)
			}
			if interactive > 1 || (interactive == 1) != (mode == "allowed" || mode == "denied") {
				t.Fatal("wrong consent flow", mode, interactive)
			}
			q := quotaByID(t, b.store, a.ID, b.now)
			if (q.LimitsSource == "cursor-api") != (mode == "allowed") {
				t.Error("incorrect source")
			}
			if mode == "denied" {
				b.now = b.now.Add(31 * time.Second)
				raw = b.call("POST", path, grokTestOrigin, body, 200)
				b.live.Wait()
				if json.Unmarshal(raw, &r) != nil || r.Started || r.Reason != "cooldown" || interactive != 1 {
					t.Fatal("weekly retry bypassed")
				}
			}
			if mode == "allowed" {
				if q.Limits[0].Left != 62.75 || q.Limits[0].ResetAtMs%1000 != 555 {
					t.Fatal("lost precision")
				}
				b.call("POST", path, grokTestOrigin, body, 200)
				b.live.Wait()
				if interactive != 1 {
					t.Error("repeated prompt")
				}
			}
		})
	}
}

func TestGrokWaitForCompleteProfile(t *testing.T) {
	for _, single := range []bool{false, true} {
		b := testBridge(t)
		a := grokPremiumFixture("demo", b.now)
		a.Limits = []collect.Limit{cursorAPIFixture(b.now.Add(time.Hour), 61.5)}
		a.LimitsAt, a.LimitsSource = a.At, "cursor-api"
		saveMemberFixture(t, b.store, a)
		v := a
		v.Subscription, v.Limits, v.BillingBrand, v.LimitsAt, v.LimitsSource = nil, nil, "", 0, ""
		v.Tier = "" // CLI-only observation during desktop checkpoint
		reads := 0
		b.attachReaders(QuotaReader{Source: "cursor", Read: func(context.Context) (collect.Quota, error) { return v, nil },
			CursorWeekly: func(context.Context, collect.Quota) (collect.Limit, error) {
				reads++
				return cursorAPIFixture(b.now.Add(time.Hour-7*time.Minute), 50), nil
			}})
		for i := 0; i < 2; i++ {
			b.now = b.now.Add(7 * time.Minute)
			if i == 1 {
				v.Tier = a.Tier
			}
			if single {
				b.refreshOne(a.ID, "")
			} else {
				b.live.Start(false)
			}
			b.live.Wait()
			got := quotaByID(t, b.store, a.ID, b.now)
			if i == 0 && (!got.Failed || got.At != a.At || got.LimitsAt != a.At || got.Tier != a.Tier || got.Subscription == nil || reads != 0) {
				t.Fatal("incomplete profile erased or reused a verified plan", single)
			}
			if i == 1 && (got.Failed || got.LimitsAt != b.now.Unix() || reads != 1) {
				t.Fatal("profile did not recover", single)
			}
		}
	}
}
