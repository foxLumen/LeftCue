package collect

import (
	"context"
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func agyProfileFixture(key, email, name string) string {
	user := antiFixture(3, name, 7, email, 13, antiFixture(4, 123456), 36, antiFixture(1, "free-tier", 3, "Upgrade to Ultra"))
	return base64.StdEncoding.EncodeToString(antiFixture(1, antiFixture(1, key, 2, antiFixture(1, base64.StdEncoding.EncodeToString(user)))))
}
func TestSupplementAgyProfileReadOnly(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "Library", "Application Support", "Antigravity", "User", "globalStorage")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "state.vscdb")
	db, err := sql.Open("sqlite", f)
	if err != nil {
		t.Fatal(err)
	}
	val := agyProfileFixture("userStatusSentinelKey", "demo@example.invalid", "Demo")
	if _, err = db.Exec("CREATE TABLE ItemTable (key TEXT PRIMARY KEY,value BLOB)"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO ItemTable VALUES('antigravityUnifiedStateSync.userStatus',?)", val); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-35 * 24 * time.Hour)
	if err = os.Chtimes(f, old, old); err != nil {
		t.Fatal(err)
	}
	original := Quota{Source: "agy", ID: "agy-" + Hash("demo"), Email: "Demo@example.invalid", Tier: "pro"}
	q := original
	SupplementAntigravity(context.Background(), home, &q)
	if q.DisplayName != "Demo" || q.ProfileAt != old.Unix() || q.ProfileSource != "Antigravity 桌面" || q.Tier != "pro" || q.Until != 0 || q.Renewal != "" {
		t.Fatal("cached name must not imply tier, expiry, or renewal")
	}
	for _, edit := range []func(*Quota){
		func(q *Quota) { q.Unidentified = true },
		func(q *Quota) { q.Email = "other@example.invalid" },
		func(q *Quota) { q.Email = "" },
		func(q *Quota) { q.Source = "codex" },
		func(q *Quota) { q.DisplayName = "newer" },
	} {
		q = original
		edit(&q)
		name := q.DisplayName
		SupplementAntigravity(context.Background(), home, &q)
		if q.DisplayName != name || q.ProfileAt != 0 {
			t.Fatal("mixed identity or overwrote a live profile")
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatal("created sidecar")
	}
	if fi, err := os.Stat(f); err != nil || fi.ModTime().Unix() != old.Unix() {
		t.Fatal("modified source")
	}
}
func TestAgyProfileRejectsInvalidFields(t *testing.T) {
	const email = "test@example.invalid"
	for _, v := range []string{"%%%", "AA==", agyProfileFixture("other", email, "valid"), agyProfileFixture("userStatusSentinelKey", email, "bad\nname"), agyProfileFixture("userStatusSentinelKey", email, strings.Repeat("a", 129))} {
		if matchingAgyName(v, email) != "" {
			t.Fatal("invalid metadata accepted")
		}
	}
}
