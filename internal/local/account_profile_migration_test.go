package local

import (
	"strings"
	"testing"
)

func TestUpgradeProtectedProfile(t *testing.T) {
	dir := t.TempDir()
	oldAccountDB(t, dir).Close()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate the intermediate format where the first two fields were sealed.
	oldVerifier := s.accountCipher.Seal(nil, nil, nil, []byte(verifierContext))
	if _, err = s.db.Exec("UPDATE account_protection SET verifier=?", oldVerifier); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`UPDATE account_snapshots SET payload=json_set(payload,'$.displayName','demo@example.invalid')`); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var raw string
	if err = s.db.QueryRow("SELECT payload FROM account_snapshots").Scan(&raw); err != nil || strings.Contains(raw, "demo@example.invalid") {
		t.Fatal("old protected database did not migrate")
	}
	rows, err := s.Quotas(t.Context())
	if err != nil || len(rows) != 2 || rows[0].DisplayName != "demo@example.invalid" || rows[0].Email != rows[0].DisplayName {
		t.Fatal("profile did not round trip", err)
	}
}
