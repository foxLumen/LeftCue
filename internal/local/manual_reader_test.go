package local

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"leftcue/internal/collect"
)

func TestManualReaderRequiresExplicitLoginOrCard(t *testing.T) {
	b := testBridge(t)
	entered, release := make(chan struct{}), make(chan struct{})
	a := memberFixture("demo", b.now)
	a.Limits[0].Reset = b.now.Add(2 * time.Minute).Unix()
	current := a
	calls := 0
	reader := QuotaReader{Source: "agy", ManualOnly: true, Read: func(ctx context.Context) (collect.Quota, error) {
		calls++
		if calls == 1 {
			close(entered)
			select {
			case <-ctx.Done():
				return collect.Quota{}, ctx.Err()
			case <-release:
			}
		}
		return current, nil
	}}
	const path = "/api/refresh-antigravity"
	start := func(reason string) {
		t.Helper()
		var response accountRefreshResult
		data := b.call("POST", path, grokTestOrigin, "{}", 200)
		if json.Unmarshal(data, &response) != nil || response.Started != (reason == "") || response.Reason != reason {
			t.Fatalf("expected %q, got %+v", reason, response)
		}
	}
	start("unavailable")
	b.attachReaders(reader)
	b.call("POST", path, testChromeOrigin, "{}", 403)
	b.call("POST", path, grokTestOrigin, "{}", 415, func(r *http.Request) { r.Header.Del("Content-Type") })
	for _, body := range []string{"", "null", "[]", "{}{}", `{"id":"agy-current"}`, `{"source":"codex"}`} {
		b.call("POST", path, grokTestOrigin, body, 400)
	}
	passive := func(want int) {
		t.Helper()
		for _, endpoint := range []string{"/api/load-quotas", "/api/refresh-quotas"} {
			raw := b.call("POST", endpoint, grokTestOrigin, "", 200)
			if !strings.Contains(string(raw), `"started":false`) {
				t.Fatalf("bulk read launched a CLI via %s", endpoint)
			}
		}
		for _, body := range []string{
			`{"page":"accounts","section":"subscription","mode":"auto"}`,
			`{"page":"accounts","section":"both","mode":"manual"}`,
			`{"page":"usage","section":"both","mode":"auto"}`,
		} {
			if raw := b.call("POST", "/api/check-accounts", grokTestOrigin, body, 200); !strings.Contains(string(raw), `"running":false`) {
				t.Fatal("page check ran a compatibility reader")
			}
		}
		if b.live.schedule(demand{active: map[string]bool{"agy": true}, section: "both"}).Running {
			t.Fatal("activity started a compatibility reader")
		}
		b.live.Wait()
		var payload struct {
			Sync    QuotaStatus
			ResetIn int64
		}
		raw := b.call("GET", "/api/quotas", grokTestOrigin, "", 200)
		if json.Unmarshal(raw, &payload) != nil || len(payload.Sync.Sources) != 1 || !payload.Sync.Sources[0].ManualOnly ||
			payload.ResetIn != 0 || calls != want {
			t.Fatal("manual reader missing from status or included in scheduled work")
		}
	}
	passive(0)
	start("")
	<-entered
	start("busy")
	close(release)
	b.live.Wait()
	passive(1)
	b.refreshOne(a.ID, "cooldown")
	b.restart()
	b.attachReaders(reader)
	b.now = b.now.Add(29 * time.Second)
	start("cooldown")
	b.now = b.now.Add(time.Second)
	b.refreshOne(a.ID, "")
	b.live.Wait()
	got := quotaByID(t, b.store, a.ID, b.now)
	if calls != 2 || got.At != b.now.Unix() || got.Failed {
		t.Fatal("explicit card failed to update the existing login")
	}
	start("cooldown")
	b.now = b.now.Add(6 * time.Minute)
	passive(2)
	current = memberFixture("other", b.now)
	b.refreshOne(a.ID, "")
	b.live.Wait()
	after := quotaByID(t, b.store, a.ID, b.now)
	if calls != 3 || !after.Failed || after.At != got.At || after.Email != got.Email {
		t.Fatal("a different login replaced the requested card")
	}
	b.now = b.now.Add(59 * time.Second)
	start("cooldown")
	b.now = b.now.Add(time.Second)
	start("")
	b.live.Wait()
	if calls != 4 || !quotaByID(t, b.store, a.ID, b.now).Inactive || quotaByID(t, b.store, current.ID, b.now).Failed {
		t.Fatal("explicit discovery did not isolate the newly selected login")
	}
	b.store.UseCacheOnly()
	start("unavailable")
}

func TestManualReaderDoesNotBlockDirectSources(t *testing.T) {
	b := testBridge(t)
	calls := 0
	b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: func(context.Context) (collect.Quota, error) {
		t.Error("compatibility reader ran during batch")
		return collect.Quota{}, nil
	}}, QuotaReader{Source: "codex", Read: func(context.Context) (collect.Quota, error) {
		calls++
		return testSnapshot("auto"), nil
	}})
	b.live.schedule(demand{page: "accounts", section: "both"})
	b.live.Wait()
	b.now = b.now.Add(30 * time.Second)
	if !b.live.Start(true) {
		t.Fatal("direct source was not due")
	}
	b.live.Wait()
	if calls != 2 || b.live.Status().Sources[0].Checked != 0 {
		t.Fatal("manual source masked direct source or changed its clock")
	}
}

func TestPlayBoundBillingIndependentOfManualQuota(t *testing.T) {
	b := testBridge(t)
	a := memberFixture("demo", b.now)
	a.Tier, a.TierAt = "ultra", b.now.Unix()
	saveMemberFixture(t, b.store, a)
	const summary = `{"source":"play","email":"demo@example.invalid","tier":"ultra","date":"2027-05-08","renewal":"auto"}`
	b.submit(summary, "ok")
	b.restart()
	b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: func(context.Context) (collect.Quota, error) {
		t.Error("website read started the CLI")
		return collect.Quota{}, nil
	}})
	calls := 0
	body := strings.Replace(summary, "05-08", "05-09", 1)
	b.live.SetBrowserReader(func(_ context.Context, site, mode string) ([]byte, error) {
		if site != "play" || mode != "refresh" {
			t.Error("unexpected website or interactive visit")
		}
		calls++
		return []byte(body), nil
	})
	run := func(days int) {
		b.now = b.now.AddDate(0, 0, days)
		b.live.schedule(demand{page: "accounts", section: "subscription"})
		b.live.Wait()
	}
	run(1)
	run(0)
	after := quotaByID(t, b.store, a.ID, b.now)
	if calls != 1 || !after.Stale || after.At != a.At || after.TierAt != a.TierAt ||
		after.Subscription == nil || after.Subscription.At != b.now.Unix() || after.Subscription.Date != "2027-05-09" {
		t.Fatal("daily website read was blocked or incorrectly renewed the local snapshot")
	}
	body = strings.Replace(summary, "demo@", "other@", 1)
	run(1)
	run(1)
	got := quotaByID(t, b.store, a.ID, b.now)
	if calls != 2 || b.status().Sources["play"].State != "paused" || got.Subscription == nil || *got.Subscription != *after.Subscription {
		t.Fatal("changed website identity did not pause or overwrote the verified date")
	}
}

func TestStalePlaySnapshotCannotStartNewBindingOrManualImport(t *testing.T) {
	b := testBridge(t)
	a := memberFixture("demo", b.now)
	a.Tier, a.TierAt = "ultra", b.now.Unix()
	saveMemberFixture(t, b.store, a)
	b.now = b.now.AddDate(0, 0, 1)
	const summary = `{"source":"play","email":"demo@example.invalid","tier":"ultra","date":"2027-05-08","renewal":"auto"}`
	b.submit(summary, "skipped")
	manual := strings.Replace(summary, "{", `{"id":"`+a.ID+`","manual":true,`, 1)
	b.call("POST", "/api/import/subscription", grokTestOrigin, manual, 409)
	for _, field := range []string{"boundPlay", "synced"} {
		b.call("POST", "/api/import/subscription", grokTestOrigin, strings.Replace(manual, "{", `{"`+field+`":true,`, 1), 400)
	}
	if len(b.status().Enabled) != 0 || quotaByID(t, b.store, a.ID, b.now).Subscription != nil {
		t.Fatal("stale identity established a new binding")
	}
}
