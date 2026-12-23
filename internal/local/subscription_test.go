package local

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"leftcue/internal/collect"
)

func TestSubscriptionImport(t *testing.T) {
	for _, source := range []string{"play", "chatgpt", "grok"} {
		t.Run(source, func(t *testing.T) {
			ctx := context.Background()
			db := openTest(t)
			now := time.Date(2032, 2, 29, 0, 5, 0, 0, time.FixedZone("E", 8*60*60))
			q := memberFixture("member", now)
			q.Tier, q.TierAt = "ultra", now.Unix()
			if source == "chatgpt" {
				q.ID, q.Provider, q.Source = "codex-"+collect.Hash("ws", "member"), "ChatGPT", "codex"
				q.Tier, q.TierAt = "proLite", 0
			}
			if source == "grok" {
				q.ID, q.Provider, q.Source = "cursor-"+collect.Hash("member"), "Cursor", "cursor"
				q.Tier, q.TierAt, q.SubscriptionStatus = "premium", 0, "active"
			}
			saveMemberFixture(t, db, q)
			syncer := memberSync(t, ctx, db, &now, QuotaReader{Source: q.Source})
			h := db.Handler(grokTestHost, fstest.MapFS{}, func() bool { return false }, syncer)
			send := func(body string, want int) {
				t.Helper()
				r := httptest.NewRequest("POST", grokTestOrigin+"/api/import/subscription", strings.NewReader(body))
				r.Header.Set("Origin", grokTestOrigin)
				r.Header.Set("X-LeftCue", "1")
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != want || strings.Contains(w.Body.String(), q.Email) {
					t.Fatalf("import got %d want %d", w.Code, want)
				}
			}
			view := func() *collect.SubscriptionDate {
				t.Helper()
				r := httptest.NewRequest("GET", grokTestOrigin+"/api/quotas", nil)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				var res struct{ Quotas []collect.Quota }
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
					t.Fatal("invalid quotas")
				}
				for _, row := range res.Quotas {
					if row.ID == q.ID {
						if row.Email != q.Email || row.Tier != q.Tier || row.Until != 0 || row.Renewal != "" || len(row.Limits) != 1 {
							t.Fatal("import changed automatic snapshot")
						}
						if row.Provider != q.Provider || (row.BillingBrand == "Grok") != (source == "grok") {
							t.Fatal("wrong billing brand or account migration")
						}
						return row.Subscription
					}
				}
				t.Fatal("missing account")
				return nil
			}
			body := func(extra string) string {
				return `{"id":"` + q.ID + `","email":"` + strings.ToUpper(q.Email) + `","source":"` + source + `",` + extra + `}`
			}
			clear := body(`"clear":true`)
			fields := `"date":"2032-02-29","tier":"` + q.Tier + `","renewal":"auto"`
			if source != "play" {
				send(body(fields), 400)
				fields += `,"workspaceConfirmed":true`
			}
			send(body(fields), 200)
			send(body(fields), 200)
			saved := view()
			if saved == nil || saved.Source != source || saved.Date != "2032-02-29" || saved.Renewal != "auto" || saved.At != now.Unix() || saved.Tier != q.Tier {
				t.Fatal("bad calendar date")
			}
			for _, bad := range []string{
				strings.Replace(body(fields), "2032-02-29", "2031-02-29", 1),
				strings.Replace(body(fields), "auto", "reset", 1),
				body(fields + `,"html":"discard"`), body(fields + `,"email":"other@example.invalid"`),
				body(fields + `,"id":"codex-current"`), body(fields + `,"clear":true`),
				body(fields) + "{}", body(fields) + strings.Repeat(" ", 2048),
			} {
				send(bad, 400)
			}
			for _, bad := range []string{
				strings.Replace(body(fields), "2032-02-29", "2032-02-28", 1),
				strings.Replace(body(fields), strings.ToUpper(q.Email), "other@example.invalid", 1),
				strings.Replace(body(fields), q.Tier, "plus", 1),
			} {
				send(bad, 409)
			}
			if got := view(); got == nil || *got != *saved {
				t.Fatal("invalid summary erased a verified date")
			}
			fresh := q
			if source == "play" {
				fresh.Tier = ""
				fresh.TierAt = 0
			}
			fresh.Limits = []collect.Limit{{Name: "weekly", Left: 42}}
			saveMemberFixture(t, db, fresh)
			if got := view(); got == nil || *got != *saved {
				t.Fatal("ordinary poll lost date")
			}
			send(body(strings.Replace(fields, "auto", "end", 1)), 200)
			if got := view(); got == nil || got.Renewal != "end" {
				t.Fatal("explicit end missing")
			}
			send(clear, 200)
			if view() != nil {
				t.Fatal("clear failed")
			}
			send(body(fields), 200)
			if source != "play" {
				other := q
				other.ID = q.Source + "-" + collect.Hash("other", "member")
				saveMemberFixture(t, db, other)
				send(body(fields), 409)
				saveMemberFixture(t, db, q)
				send(body(fields), 409)
				send(clear, 200)
			} else {
				q.Tier = "pro"
				saveMemberFixture(t, db, q)
				if view() != nil {
					t.Fatal("old tier date still shown")
				}
				send(body(fields), 409)
			}
			now = now.Add(time.Hour)
			send(body(fields), 409)
		})
	}
}

func TestGrokImportIsScopedToCursorProfile(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	now := time.Now()
	q := memberFixture("demo", now)
	q.ID, q.Provider, q.Source, q.Tier = "cursor-"+collect.Hash("personal"), "Cursor", "cursor", "premium"
	input := subscriptionInput{Source: "grok", ID: q.ID, Email: q.Email, Tier: q.Tier, Renewal: "auto", Date: now.Format(time.DateOnly), WorkspaceConfirmed: true}
	for _, status := range []string{"trialing", "inactive", "canceled"} {
		q.SubscriptionStatus = status
		saveMemberFixture(t, db, q)
		if db.setSubscription(ctx, input, now) != errSubscriptionMismatch {
			t.Fatal("conflicting membership accepted")
		}
	}
	q.SubscriptionStatus = "active"
	q.BillingBrand = "Grok"
	q.Subscription = &collect.SubscriptionDate{Source: "grok", Tier: q.Tier, Renewal: "auto", Date: input.Date}
	missing := q
	missing.Tier, missing.BillingBrand, missing.Subscription = "", "", nil
	preserveQuota(&missing, q)
	if missing.Tier != "" || missing.Subscription == nil {
		t.Fatal("partial poll restored a CLI tier or lost the import")
	}
	for _, change := range []func(*collect.Quota){
		func(v *collect.Quota) { v.Email = "other@example.invalid" },
		func(v *collect.Quota) { v.Tier = "team" },
		func(v *collect.Quota) { v.ID = "cursor-" + collect.Hash("other") },
	} {
		fresh := q
		fresh.BillingBrand, fresh.Subscription = "", nil
		change(&fresh)
		preserveQuota(&fresh, q)
		if fresh.BillingBrand != "" || fresh.Subscription != nil {
			t.Fatal("billing data crossed identity or plan")
		}
	}
}

func TestSubscriptionOwnerChanges(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	now := time.Now()
	q := memberFixture("first", now)
	q.Tier = "ultra"
	input := subscriptionInput{Source: "play", ID: q.ID, Email: q.Email, Tier: q.Tier, Renewal: "auto", Date: now.Format(time.DateOnly)}
	reject := func() {
		t.Helper()
		saveMemberFixture(t, db, q)
		if db.setSubscription(ctx, input, now) != errSubscriptionMismatch {
			t.Fatal("unconfirmed or conflicting account accepted")
		}
	}
	reject()
	q.TierAt = now.Unix()
	q.Until = now.Unix() + 86400
	reject()
	q.Until = 0
	q.Renewal = "end"
	reject()
	q.Renewal = ""
	q.Email = "other@example.invalid"
	reject()
	q.Email = input.Email
	q.TierAt = now.Unix() - 86401
	// An unresolved pre-upgrade legacy lookup cannot certify a stale tier.
	if _, err := db.db.ExecContext(ctx, "INSERT INTO membership_polls(id,checked,next_check,failures) VALUES(?,?,?,1)", q.ID, now.Unix(), now.Unix()+60); err != nil {
		t.Fatal(err)
	}
	reject()
}
