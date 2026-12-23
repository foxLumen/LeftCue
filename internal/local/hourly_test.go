package local

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"leftcue/internal/collect"
)

func TestHourlyDependencies(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	epoch := historyStart().Unix()
	check := func() {
		t.Helper()
		full, err := queryRows(ctx, s.reader)
		if err != nil {
			t.Fatal(err)
		}
		checkHours(t, s, full)
	}
	add := func(key string, events ...collect.Event) {
		t.Helper()
		tx, n, err := s.beginUsage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err = insertEvents(ctx, tx, key, events); err != nil {
			t.Fatal(err)
		}
		if err = commitUsage(ctx, tx, n); err != nil {
			t.Fatal(err)
		}
		check()
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
		check()
	}
	check()
	// A request can hide a far older summary, then disappear.
	add("work", collect.Event{ID: "summary", Session: "thread", Agent: "ChatGPT Work", At: epoch + 1, Unsplit: 80})
	add("journal", collect.Event{ID: "detail", Session: "thread", Agent: "ChatGPT Work", At: epoch + 72000, Input: 15})
	exec("DELETE FROM events WHERE file='journal'")
	// Native API calls take precedence, even across hours. The earliest
	// surviving receipt can also gain timing and cache evidence elsewhere.
	api := collect.Event{ID: "shared", At: epoch + 20, Model: "grok", Agent: "Grok CLI", Provider: "Grok API", Input: 12, Output: 3}
	add("export", api)
	api.Session, api.Agent, api.Caller, api.At, api.TTFTms = "session", "Pi", "Orca", epoch+12000, 99
	add("native", api)
	exec("DELETE FROM events WHERE file='native'")
	exec("DELETE FROM event_timings WHERE file='native'")
	exec("UPDATE event_cache SET read_known=1, cache_write=0 WHERE id='shared'")
	// The CSV is one second before an hour boundary. A second potential
	// match on the other side of the boundary makes the pair ambiguous.
	cursor := collect.Event{ID: "csv", At: epoch + 3599, Input: 128, Output: 4, Model: "model", Provider: "未识别", Agent: "Cursor"}
	add("csv", cursor)
	cursor.Agent, cursor.Bridge = "Pi", "cursor-agent"
	cursor.Session, cursor.ID, cursor.At = "local", "first", epoch+3602
	add("pi", cursor)
	cursor.ID, cursor.At = "second", epoch+3603
	add("pi", cursor)
	exec("DELETE FROM events WHERE id='second'")
	exec("UPDATE cursor_switch SET cutoff=?,build_cutoff=?,at_text='2026-04-01',build_at='2026-04-02'", epoch+3500, epoch+3601)
	// Attribution and directory changes must also invalidate old buckets.
	g := collect.Event{ID: "gem", At: epoch + 86400, Session: "gem", Model: "m", Agent: "Gemini CLI", Provider: "未识别", Input: 21, Dir: "/example/work"}
	add("gem", g)
	if err := s.ConfirmGeminiAPI(ctx, []string{g.ID}); err != nil {
		t.Fatal(err)
	}
	check()
	exec("UPDATE gemini_provider_evidence SET confirmed=0 WHERE id='gem'")
	exec("INSERT INTO files(file,stamp,agent) VALUES('gem',?,'Gemini CLI')", workspaceVersion)
	if err := s.SetOrcaWorktrees(ctx, map[string]string{"/example/work": "/example/project"}); err != nil {
		t.Fatal(err)
	}
	check()
	exec("INSERT INTO directory_moves VALUES(?,?,?,?)", collect.Hash(g.Dir), collect.Hash("/new/project"), epoch+180000, "moved")
	exec("UPDATE events SET ts=? WHERE id='gem'", epoch+180001)
	exec("DELETE FROM directory_moves")
	// A failed rebuild must preserve the marker and allow a retry.
	if _, err := s.db.Exec("UPDATE events SET input=199 WHERE id='gem'; CREATE TRIGGER reject BEFORE INSERT ON hourly_rows BEGIN SELECT raise(ABORT,'fail'); END"); err != nil {
		t.Fatal(err)
	}
	if err := s.rebuildHours(ctx); err == nil {
		t.Fatal("expected failed rebuild")
	}
	exec("DROP TRIGGER reject")
}

func TestHourlyOnlyChangedHours(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "export.csv")
	src := collect.Source{Agent: "Cursor", Parse: collect.ParseCursorCSV}
	header := "Date,Model,Input Tokens,Output Tokens,Request ID\n"
	line := "2026-05-01T00:23:11Z,a,6,4,1\n"
	for i, body := range []string{line, line + "2026-06-01T02:23:11Z,b,8,5,2\n"} {
		if err := os.WriteFile(path, []byte(header+body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.importFile(ctx, src, path); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			var dirty int
			if err := s.db.QueryRow("SELECT count(*) FROM hourly_dirty").Scan(&dirty); err != nil || dirty != 1 {
				t.Fatal("unrelated hour dirtied", err, dirty)
			}
		}
		compareJournal(t, s, src, path)
		if i == 0 {
			if _, err := s.db.Exec("CREATE TRIGGER protect BEFORE DELETE ON hourly_rows BEGIN SELECT raise(ABORT,'rewrote stable hour'); END"); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestIncrementalWorkSnapshots(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state_5.sqlite")
	src := collect.Codex(dir)[1]
	s := openTest(t)
	for _, q := range []string{
		`CREATE TABLE threads (id TEXT, originator TEXT, updated_at INTEGER, tokens_used INTEGER, model_provider TEXT, model TEXT, cwd TEXT, reasoning_effort TEXT);
		INSERT INTO threads VALUES('a','codex_work_desktop',1780000000,20,'openai','test','/project','low')`,
		"UPDATE threads SET tokens_used=22, model='other'",
		"INSERT INTO threads VALUES('b','codex_work_desktop',1779000000,5,'openai','test','/project','high')",
		"UPDATE threads SET updated_at=1780010000 WHERE id='a'",
		"DELETE FROM threads WHERE id='a'",
		"UPDATE threads SET tokens_used=0",
	} {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
		db.Close()
		if changed, err := s.importFile(t.Context(), src, path); err != nil || !changed {
			t.Fatal(err, changed)
		}
		compareJournal(t, s, src, path)
	}
}

func TestHourlyRollbackDoesNotPublish(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	if err := s.rebuildHours(ctx); err != nil {
		t.Fatal(err)
	}
	tx, _, err := s.beginUsage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = insertEvents(ctx, tx, "p", []collect.Event{{At: historyStart().Unix(), Input: 1, ID: "one"}}); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = s.reader.QueryRow("SELECT count(*) FROM hourly_dirty").Scan(&n); err != nil || n != 0 {
		t.Fatal(err, n)
	}
}
