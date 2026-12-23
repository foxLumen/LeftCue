package local

import (
	"context"
	"leftcue/internal/collect"
	"testing"
	"time"
)

func TestPreciseManualDate(t *testing.T) {
	b := testBridge(t)
	q := memberFixture("demo", b.now)
	q.ID, q.Source, q.Provider, q.Tier = "codex-"+collect.Hash("demo"), "codex", "ChatGPT", "prolite"
	saveMemberFixture(t, b.store, q)
	send := func(extra string, code int) {
		b.call("POST", "/api/import/subscription", grokTestOrigin, `{"id":"`+q.ID+`","source":"chatgpt","email":"`+q.Email+`","tier":"prolite","renewal":"auto","date":"`+b.now.Format(time.DateOnly)+`",`+extra+`}`, code)
	}
	check := func(clock string, manual, synced bool) {
		row, err := b.store.activeSubscriber(context.Background(), b.store.db, q.Source, q.ID, b.now.Unix())
		if err != nil || row.Subscription == nil || row.Subscription.Clock != clock || row.Subscription.Manual != manual || row.Subscription.Synced != synced {
			t.Fatal("clock or source mismatch", err)
		}
	}
	send(`"manual":true`, 200)
	check("", true, false)
	send(`"manual":true,"cycle":"weekly"`, 400)
	send(`"manual":true,"cycle":"monthly"`, 200)
	old, err := b.store.activeSubscriber(context.Background(), b.store.db, q.Source, q.ID, b.now.Unix())
	if err != nil || old.Subscription == nil || old.Subscription.Cycle != "monthly" {
		t.Fatal("lost billing period", err)
	}
	send(`"manual":true,"clock":"23:01:55"`, 200)
	send(`"manual":true,"clock":"23:59:60"`, 400)
	send(`"manual":true,"clock":"00:00:00"`, 409)
	send(`"workspaceConfirmed":true,"clock":"23:30:00"`, 400)
	check("23:01:55", true, false)
	browser := func(date string) {
		b.submit(`{"email":"`+q.Email+`","source":"chatgpt","tier":"prolite","renewal":"auto","date":"`+date+`"}`, "ok")
	}
	browser(b.now.Format(time.DateOnly))
	check("23:01:55", false, true)
	browser(b.now.AddDate(0, 0, 1).Format(time.DateOnly))
	check("", false, true)
}

func TestDisablePastRenewalForecast(t *testing.T) {
	b := testBridge(t)
	q := memberFixture("demo", b.now)
	q.ID, q.Source, q.Provider, q.Tier = "codex-"+collect.Hash("demo"), "codex", "ChatGPT", "prolite"
	q.Subscription = &collect.SubscriptionDate{Source: "chatgpt", Tier: q.Tier, Renewal: "auto", Date: "2020-01-31", Clock: "10:15:27", ClockVerified: true, Synced: true, Cycle: "monthly", At: 12345}
	saveMemberFixture(t, b.store, q)
	send := func(date string, code int) {
		b.call("POST", "/api/import/subscription", grokTestOrigin, `{"id":"`+q.ID+`","source":"chatgpt","email":"`+q.Email+`","tier":"prolite","manual":true,"renewal":"auto","clock":"10:15:27","date":"`+date+`"}`, code)
	}
	send("2020-01-30", 409)
	send("2020-01-31", 200)
	after, err := b.store.activeSubscriber(context.Background(), b.store.db, q.Source, q.ID, b.now.Unix())
	if err != nil || after.Subscription == nil {
		t.Fatal("lost date", err)
	}
	want := *q.Subscription
	want.Cycle = ""
	if *after.Subscription != want {
		t.Fatal("disabling an estimate must preserve official terms")
	}
}
