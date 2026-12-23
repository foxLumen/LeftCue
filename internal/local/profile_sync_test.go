package local

import (
	"context"
	"testing"
	"time"

	"leftcue/internal/collect"
)

func TestCurrentCursorAccountsAndLinks(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Unix(1800000000, 0)
	a := collect.Quota{Source: "cursor", Provider: "Cursor", ID: "cursor-" + collect.Hash("a"), Tier: "premium", Email: "a@example.invalid", SubscriptionStatus: "active", ProfileAt: now.Add(-24 * time.Hour).Unix()}
	b := collect.Quota{Source: "cursor", Provider: "Cursor", ID: "cursor-" + collect.Hash("b"), DisplayName: "Second"}
	current := []collect.Quota{a, b}
	sync, err := NewQuotaSync(ctx, s, []QuotaReader{{Source: "cursor", ReadAll: func(context.Context) ([]collect.Quota, error) { return current, nil }}})
	if err != nil {
		t.Fatal(err)
	}
	sync.now = func() time.Time { return now }
	run := func() map[string]collect.Quota {
		t.Helper()
		if !sync.Start(false) {
			t.Fatal("not due")
		}
		sync.Wait()
		rows, err := s.quotasAt(ctx, now.Unix())
		if err != nil || len(rows) != 2 {
			t.Fatal("expected two stable accounts", err, len(rows))
		}
		now = now.Add(quotaInterval)
		byID := map[string]collect.Quota{}
		for _, q := range rows {
			byID[q.ID] = q
		}
		return byID
	}
	both := run()
	if both[a.ID].Inactive || both[b.ID].Inactive || both[b.ID].Tier != "" || both[a.ID].DisplayName != "" || both[a.ID].Renewal != "" || both[a.ID].Until != 0 || both[a.ID].ProfileAt != a.ProfileAt {
		t.Fatal("cross-account data or inferred term")
	}
	a.Tier = ""
	a.SubscriptionStatus = ""
	current = []collect.Quota{a}
	next := run()
	if next[a.ID].Tier != "" || next[a.ID].Inactive || !next[b.ID].Inactive || !next[b.ID].Stale {
		t.Fatal("stale desktop membership or wrong client marked current")
	}
	current = []collect.Quota{b, b}
	failed := run()
	if !failed[a.ID].Failed || failed[a.ID].Inactive || !failed[b.ID].Inactive || failed[a.ID].At != next[a.ID].At {
		t.Fatal("invalid batch changed last successful login")
	}
	account := Account{ID: "manual", Alias: "work", Provider: "Cursor", Type: "subscription", LinkedID: a.ID}
	pref := Preferences{Accounts: []Account{account}}
	if !pref.valid() {
		t.Fatal("Cursor should accept its own link")
	}
	pref.Accounts[0].Provider = "ChatGPT"
	if pref.valid() {
		t.Fatal("cross-provider link accepted")
	}
}
