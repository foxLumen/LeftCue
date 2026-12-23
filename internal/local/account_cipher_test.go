package local

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Build an earlier database without the encryption marker or any key.
func oldAccountDB(t *testing.T, dir string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "leftcue.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err = db.Exec(schema + quotaSchema + `
		UPDATE preferences SET payload='[{"id":"saved","email":"demo@example.invalid","providerAccountId":"demo-identity","username":"legacy"}]',revision=9;
		INSERT INTO quota_polls VALUES('codex','codex-a',20,40,0);
		INSERT INTO account_snapshots VALUES('codex','codex-a',20,'{"id":"codex-a","source":"codex","email":"demo@example.invalid","providerAccountId":"demo-identity","displayName":"demo@example.invalid","tier":"plus"}');
		INSERT INTO quotas VALUES('test','log',10,'{"id":"log","email":"demo@example.invalid","providerAccountId":"demo-identity"}');`); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestAccountCipherMigration(t *testing.T) {
	dir := t.TempDir()
	oldAccountDB(t, dir).Close()
	var previous string
	for range 2 {
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		s.UseCacheOnly()
		var payload string
		if err = s.db.QueryRow(`SELECT group_concat(payload) FROM (SELECT payload FROM account_snapshots UNION ALL SELECT payload FROM quotas UNION ALL SELECT payload FROM preferences)`).Scan(&payload); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(payload, "demo@example.invalid") || strings.Contains(payload, "demo-identity") || !strings.Contains(payload, "legacy") {
			t.Fatal("plaintext identity left in storage or legacy field lost")
		}
		if previous != "" && payload != previous {
			t.Fatal("reopening re-encrypted account data")
		}
		previous = payload
		p, err := s.preferences(t.Context())
		if err != nil || p.Revision != 9 || len(p.Accounts) != 1 || p.Accounts[0].Email != "demo@example.invalid" || p.Accounts[0].ProviderAccountID != "demo-identity" {
			t.Fatal("lost saved account")
		}
		qs, err := s.Quotas(t.Context())
		if err != nil || len(qs) != 2 || qs[0].Email != "demo@example.invalid" || qs[1].Email != qs[0].Email || qs[0].ProviderAccountID != "demo-identity" || qs[1].ProviderAccountID != qs[0].ProviderAccountID {
			t.Fatal("lost quota identity")
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	key := filepath.Join(dir, "leftcue.sqlite.account-key")
	info, err := os.Stat(key)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("expected private account key")
	}
	for _, file := range []string{"leftcue.sqlite", "leftcue.sqlite-wal"} {
		raw, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("demo@example.invalid")) {
			t.Fatal("fixture email still present after migration")
		}
	}
}

func TestAccountCipherFailure(t *testing.T) {
	dir := t.TempDir()
	old := oldAccountDB(t, dir)
	_, err := old.Exec(`CREATE TRIGGER reject_update BEFORE UPDATE ON account_snapshots BEGIN SELECT RAISE(ABORT,'test'); END`)
	if err != nil {
		t.Fatal(err)
	}
	bad := func() {
		t.Helper()
		if s, err := Open(dir); err == nil {
			s.Close()
			t.Fatal("accepted failed migration or missing private key")
		}
	}
	bad()
	var email string
	if err = old.QueryRow(`SELECT json_extract(payload,'$[0].email') FROM preferences`).Scan(&email); err != nil || email != "demo@example.invalid" {
		t.Fatal("migration did not roll back")
	}
	if _, err = old.Exec(`DROP TRIGGER reject_update`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	open := func() {
		t.Helper()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if p, err := s.preferences(t.Context()); err != nil || p.Accounts[0].Email != "demo@example.invalid" || p.Accounts[0].ProviderAccountID != "demo-identity" {
			t.Fatal("recovery failed")
		}
	}
	open()
	key := filepath.Join(dir, "leftcue.sqlite.account-key")
	saved, err := os.ReadFile(key)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(key); err != nil {
		t.Fatal(err)
	}
	bad()
	if _, err = os.Stat(key); !os.IsNotExist(err) {
		t.Fatal("missing key replaced")
	}
	if err = os.WriteFile(key, make([]byte, len(saved)), 0600); err != nil {
		t.Fatal(err)
	}
	bad()
	if err = os.WriteFile(key, saved, 0600); err != nil {
		t.Fatal(err)
	}
	open()
}

func TestAccountCipherNewDataAndTampering(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	q := testSnapshot("first")
	q.Email = "demo@example.invalid"
	q.DisplayName = q.Email
	q.ProviderAccountID = "new-provider-user"
	if err := s.saveQuota(ctx, Poll{Source: "codex"}, &q); err != nil {
		t.Fatal(err)
	}
	p := Preferences{Accounts: []Account{{ID: "one", Email: q.Email, ProviderAccountID: q.ProviderAccountID}, {ID: "two", Email: q.Email}}}
	raw, err := s.preferencePayload(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	var accounts []Account
	if err = json.Unmarshal(raw, &accounts); err != nil {
		t.Fatal(err)
	}
	if accounts[0].ProviderAccountID == q.ProviderAccountID || accounts[0].Email == q.Email || accounts[0].Email == accounts[1].Email || p.Accounts[0].Email != q.Email {
		t.Fatal("email not independently encrypted or input was mutated")
	}
	accounts[0].Email = accounts[1].Email
	swapped, _ := json.Marshal(accounts)
	if _, err := s.db.Exec("UPDATE preferences SET payload=?", string(swapped)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.preferences(ctx); err == nil {
		t.Fatal("swapped account accepted")
	}
	var address string
	var display string
	if err := s.db.QueryRow(`SELECT json_extract(payload,'$.displayName') FROM account_snapshots`).Scan(&display); err != nil || strings.Contains(display, q.Email) {
		t.Fatal("plaintext email in display name")
	}
	if err := s.db.QueryRow(`SELECT json_extract(payload,'$.email') FROM account_snapshots`).Scan(&address); err != nil || address == q.Email {
		t.Fatal("snapshot contains plaintext email")
	}
	if _, err := s.db.Exec(`UPDATE account_snapshots SET payload=json_set(payload,'$.email',?)`, address+"0"); err != nil {
		t.Fatal(err)
	}
	if err = s.saveQuota(ctx, Poll{Source: "codex"}, &q); err == nil {
		t.Fatal("corrupt snapshot overwritten")
	}
}

func TestAccountCipherMissingKeyWhileRunning(t *testing.T) {
	dir := t.TempDir()
	oldAccountDB(t, dir).Close()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err := s.preferences(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "leftcue.sqlite.account-key")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.preferencePayload(t.Context(), p); err == nil {
		t.Fatal("saved account with missing key")
	}
	q := testSnapshot("with-key")
	q.Email = "demo@example.invalid"
	if err := s.saveQuota(t.Context(), Poll{Source: "codex"}, &q); err == nil {
		t.Fatal("saved snapshot with missing key")
	}
}
