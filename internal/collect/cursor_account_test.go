package collect

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	cursorDesktopTest = "Library/Application Support/Cursor/User/globalStorage/state.vscdb"
	cursorCLITest     = ".cursor/cli-config.json"
	cursorTestTime    = int64(1781000000)
)

func writeTestCursorConfig(t *testing.T, home, text string) string {
	t.Helper()
	path := filepath.Join(home, cursorCLITest)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(cursorTestTime+3600, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeTestCursorDesktop(t *testing.T, home, profile, membership, email string) string {
	t.Helper()
	path := filepath.Join(home, cursorDesktopTest)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS ItemTable(key TEXT PRIMARY KEY, value BLOB)"); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"cachedEmail": email, "cachedScopedProfile": profile,
		"stripeMembershipAuthId": membership, "stripeMembershipType": "premium",
		"stripeSubscriptionStatus": "active", "other": "unexpected-data",
	} {
		if _, err := db.Exec("INSERT OR REPLACE INTO ItemTable VALUES(?,?)", "cursorAuth/"+key, []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(cursorTestTime, 0)
	if err = os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCursorAccountReadOnlyMerged(t *testing.T) {
	home := t.TempDir()
	if CursorAccountAvailable(home) {
		t.Fatal("empty home should not register a reader")
	}
	desktop := writeTestCursorDesktop(t, home, `{"authId":"id-A","displayName":"Desk","username":"unexpected"}`, "id-A", "a@example.invalid")
	cli := writeTestCursorConfig(t, home, `{"email":"ignored@example.invalid","authInfo":{"authId":"id-A","email":"a@example.invalid","displayName":"CLI","nested":{"authId":"unexpected"}}}`)
	before := map[string][]byte{}
	for _, path := range []string{desktop, cli} {
		if err := os.Chmod(path, 0400); err != nil {
			t.Fatal(err)
		}
		var err error
		if before[path], err = os.ReadFile(path); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := CursorAccount(context.Background(), home)
	if !CursorAccountAvailable(home) || err != nil || len(rows) != 1 {
		t.Fatal("expected a merged account")
	}
	q := rows[0]
	if q.ID != "cursor-"+Hash("cursor-account", "id-A") || q.Provider != "Cursor" || q.Source != "" ||
		q.Email != "a@example.invalid" || q.DisplayName != "CLI" ||
		q.Tier != "premium" || q.SubscriptionStatus != "active" || q.Until != 0 || q.Renewal != "" ||
		q.ProfileAt != cursorTestTime || q.ProfileSource != "Cursor 桌面 + CLI" ||
		q.Credits != nil || q.CardCount != nil || len(q.Limits) != 0 || !q.Partial || q.Unidentified {
		t.Fatal("wrong fields or inferred subscription details")
	}
	if q.ProviderAccountID != "id-A" {
		t.Fatal("missing verified account identifier")
	}
	q.ProviderAccountID = "" // No copies outside this one editor field.
	b, err := json.Marshal(q)
	if err != nil || strings.Contains(string(b), "id-A") || strings.Contains(string(b), "unexpected") ||
		strings.Contains(string(b), "ignored") {
		t.Fatal("unapproved profile fields escaped")
	}
	for path, previous := range before {
		raw, err := os.ReadFile(path)
		files, listErr := os.ReadDir(filepath.Dir(path))
		if err != nil || listErr != nil || len(files) != 1 || !bytes.Equal(raw, previous) {
			t.Fatal("modified source or created sidecar")
		}
	}
}

func TestCursorAccountSwitch(t *testing.T) {
	home := t.TempDir()
	ctx := context.Background()
	writeTestCursorDesktop(t, home, `{"authId":"id-A","displayName":"A"}`, "id-A", "a@example.invalid")
	rows, err := CursorAccount(ctx, home)
	if err != nil || len(rows) != 1 || rows[0].Email != "a@example.invalid" || rows[0].Tier != "premium" {
		t.Fatal("missing desktop account")
	}
	idA := rows[0].ID
	writeTestCursorConfig(t, home, `{"authInfo":{"authId":"id-B","email":"b@example.invalid","displayName":"B","stripeMembershipType":"unexpected"}}`)
	rows, err = CursorAccount(ctx, home)
	if err != nil || len(rows) != 2 || rows[0].ID != idA || rows[0].Email != "a@example.invalid" ||
		rows[1].ID == idA || rows[1].Email != "b@example.invalid" || rows[1].Tier != "" || rows[1].SubscriptionStatus != "" {
		t.Fatal("different auth IDs must stay separate")
	}
	idB := rows[1].ID
	// The desktop profile changes first. An old cached email and plan
	// must not migrate even though both clients now refer to B.
	writeTestCursorDesktop(t, home, `{"authId":"id-B","displayName":"B"}`, "id-A", "a@example.invalid")
	rows, err = CursorAccount(ctx, home)
	if err != nil || len(rows) != 1 || rows[0].ID != idB || rows[0].Tier != "" ||
		rows[0].SubscriptionStatus != "" || rows[0].Email != "b@example.invalid" {
		t.Fatal("stale account metadata crossed a login change")
	}
	writeTestCursorConfig(t, home, `{}`)
	rows, err = CursorAccount(ctx, home)
	if err != nil || len(rows) != 1 || rows[0].ID != idB || rows[0].DisplayName != "B" ||
		rows[0].Email != "" || rows[0].Tier != "" || rows[0].ProfileSource != "Cursor 桌面" {
		t.Fatal("unscoped fields attached to wrong desktop owner")
	}
}

func TestCursorAccountPendingSwitch(t *testing.T) {
	home := t.TempDir()
	ctx := context.Background()
	db := writeTestCursorDesktop(t, home, `{"authId":"id-A","displayName":"A"}`, "id-A", "b@example.invalid")
	writeTestCursorConfig(t, home, `{"authInfo":{"authId":"id-B","email":"b@example.invalid"}}`)
	rows, err := CursorAccount(ctx, home)
	if err != nil || len(rows) != 2 || rows[0].Email != "" || rows[1].Email != "b@example.invalid" || rows[1].Tier != "" {
		t.Fatal("unscoped email was shared across different IDs")
	}
	for _, suffix := range []string{"-wal", "-journal"} {
		path := db + suffix
		if err := os.WriteFile(path, []byte("pending"), 0600); err != nil {
			t.Fatal(err)
		}
		changed := time.Unix(cursorTestTime+60, 0)
		if err := os.Chtimes(path, changed, changed); err != nil {
			t.Fatal(err)
		}
		rows, err = CursorAccount(ctx, home)
		if err != nil || len(rows) != 1 || rows[0].Email != "b@example.invalid" || rows[0].Tier != "" {
			t.Fatal("uncheckpointed desktop account treated as current")
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCursorAccountRejectsInvalidProfiles(t *testing.T) {
	home := t.TempDir()
	ctx := context.Background()
	for _, data := range []string{
		`{"authInfo":`, `{"authInfo":{"email":"test@example.invalid"}}`,
		`{"other":{"authInfo":{"authId":"a","displayName":"A"}}}`,
		`{"AuthInfo":{"authId":"a","displayName":"A"}}`,
		`{"authInfo":{"authId":"a","displayName":"A"},"authInfo":{"authId":"b"}}`,
		`{"authInfo":{"authId":"a","authId":"b","displayName":"A"}}`,
		`{"authInfo":{"authId":"a","email":"bad","displayName":"bad\nname"}}`,
		`{"authInfo":{"authId":"a","displayName":"A"}}{}`,
		`{"authInfo":{"authId":"unknown","displayName":"A"}}`,
		`{"authInfo":{"authId":"` + strings.Repeat("a", 257) + `","displayName":"A"}}`,
		`{"authInfo":{"authId":"a","displayName":"` + strings.Repeat("a", 129) + `"}}`,
		`{"authInfo":{"authId":"a","displayName":"A"},"other":"` + strings.Repeat("x", cursorConfigLimit) + `"}`,
	} {
		writeTestCursorConfig(t, home, data)
		rows, err := CursorAccount(ctx, home)
		if !errors.Is(err, errCursorAccount) || len(rows) != 0 {
			t.Fatal("malformed or unscoped profile accepted")
		}
	}
	for _, profile := range []string{
		`{"authId":`, `{"displayName":"A"}`, `{"authId":"a","authId":"b","displayName":"A"}`,
		`{"authId":"a","displayName":"A","padding":"` + strings.Repeat("x", 65536) + `"}`,
	} {
		writeTestCursorDesktop(t, home, profile, "a", "a@example.invalid")
		rows, err := CursorAccount(ctx, home)
		if !errors.Is(err, errCursorAccount) || len(rows) != 0 {
			t.Fatal("invalid scoped data must not be paired with a plan")
		}
	}
}

func TestCursorAccountFallbackAndSymlink(t *testing.T) {
	home := t.TempDir()
	ctx := context.Background()
	cli := writeTestCursorConfig(t, home, `{"authInfo":{"authId":"id-B","email":"b@example.invalid","displayName":"B"}}`)
	desktop := filepath.Join(home, cursorDesktopTest)
	if err := os.MkdirAll(filepath.Dir(desktop), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(desktop, []byte("bad database"), 0600); err != nil {
		t.Fatal(err)
	}
	rows, err := CursorAccount(ctx, home)
	if err != nil || len(rows) != 1 || rows[0].Email != "b@example.invalid" || rows[0].ProfileAt != cursorTestTime+3600 ||
		rows[0].ProfileSource != "Cursor CLI" || rows[0].Tier != "" {
		t.Fatal("corrupt desktop data hid or changed the CLI profile")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = CursorAccount(cancelled, home); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation")
	}
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, ".cursor"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cli, filepath.Join(other, cursorCLITest)); err != nil {
		t.Fatal(err)
	}
	if CursorAccountAvailable(other) {
		t.Fatal("followed a symlink")
	}
	if rows, err = CursorAccount(ctx, other); err == nil || len(rows) != 0 {
		t.Fatal("read a symlink target")
	}
}
