package local

import (
	"context"
	"regexp"
	"testing"
	"time"
)

func TestStableAccountSuffix(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	saveMemberFixture(t, s, memberFixture("seed", time.Now()))
	read := func(s *Store) string {
		rows, err := s.Quotas(context.Background())
		if err != nil || len(rows) != 1 || !regexp.MustCompile("^[A-HJ-NP-Z2-9]{3}$").MatchString(rows[0].Suffix) {
			t.Fatal("missing short alias", err)
		}
		return rows[0].Suffix
	}
	first := read(s)
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if read(s) != first {
		t.Fatal("alias changed across restarts")
	}
}

func TestAccountIdentifiersAndCycle(t *testing.T) {
	a := Account{ID: "demo", Type: "subscription", Provider: "Provider", Alias: "trial", ProviderAccountID: "abc-123", Renewal: "auto", UntilDay: "2026-01-31", Cycle: "monthly"}
	valid := func() bool { return (Preferences{Accounts: []Account{a}}).valid() }
	if !valid() {
		t.Fatal("rejected ordinary account")
	}
	a.Cycle = "daily"
	if valid() {
		t.Fatal("accepted unknown cycle")
	}
	a.Cycle = "yearly"
	a.Renewal = "end"
	if valid() {
		t.Fatal("accepted repeat on expiry")
	}
	a.Cycle = ""
	a.ProviderAccountID = "sk-private"
	if valid() {
		t.Fatal("accepted key-like ID")
	}
}
