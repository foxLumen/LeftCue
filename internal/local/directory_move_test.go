package local

import (
	"database/sql"
	"path/filepath"
	"testing"

	"leftcue/internal/collect"
)

func TestDirectoryRenameUpgrade(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "leftcue.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	cutoff := historyStart().Unix() + 100
	_, err = db.Exec(`CREATE TABLE directory_moves(old_id TEXT PRIMARY KEY,new_id TEXT NOT NULL,before_ts INTEGER NOT NULL);
		INSERT INTO directory_moves VALUES(?,?,?)`, collect.Hash("/old/kept"), collect.Hash("/new/kept"), cutoff)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	const old, current = "/first/old", "/second/current"
	if err = insertEvents(ctx, tx, "journal", []collect.Event{
		{ID: "a", Agent: "Pi", Dir: old, At: cutoff - 1, Input: 1},
		{ID: "b", Agent: "Pi", Dir: current, At: cutoff, Input: 2},
		{ID: "c", Agent: "Pi", Dir: old, At: cutoff, Input: 4},
		{ID: "d", Agent: "Pi", Dir: "/old/kept", At: cutoff - 1, Input: 8},
		{ID: "e", Agent: "Pi", Dir: "/new/kept", At: cutoff, Input: 16},
	}); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err = s.RecordDirectoryMove(ctx, old, current, cutoff); err == nil {
		t.Fatal("rename requires explicit opt-in")
	}
	before, err := s.usage(ctx)
	if err != nil || len(before.rows) != 3 {
		t.Fatal(err, before)
	}
	for range 2 {
		if err = s.RecordDirectoryRename(ctx, old, current, cutoff); err != nil {
			t.Fatal(err)
		}
	}
	after, err := s.usage(ctx)
	if err != nil || len(after.rows) != 3 || after.key.revision != before.key.revision+1 {
		t.Fatal(err, after)
	}
	want := map[string]int64{"old": 4, "current": 3, "kept": 24}
	for _, r := range after.rows {
		if r.Total != want[r.Dir] || r.Dir == "current" && (r.Calls != 2 || r.dirID != collect.Hash(current)) {
			t.Fatal(r)
		}
		delete(want, r.Dir)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
}

func TestRecordDirectoryMove(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	const old, current, third = "/old/repo", "/current/repo", "/third/repo"
	at := historyStart().Unix() + 3600
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := insertEvents(ctx, tx, "journal", []collect.Event{
		{ID: "old", Dir: old, At: at - 1, Input: 1},
		{ID: "current", Dir: current, At: at, Input: 2},
		{ID: "third", Dir: third, At: at, Input: 4},
		{ID: "other", Dir: "/current/other", At: at, Input: 8},
		{ID: "activity", Dir: "/empty/repo", At: at, Users: 1},
		{ID: "unknown", At: at - 1, Input: 16},
		{ID: "literal", Dir: "/未识别/ ", At: at - 1, Input: 32},
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	reject := func(from, to string, before int64) {
		t.Helper()
		if err := s.RecordDirectoryMove(ctx, from, to, before); err == nil {
			t.Fatalf("accepted %s -> %s before %d", from, to, before)
		}
	}
	reject(old, current, at-1)
	reject(old, old, at)
	reject(old, "/current/other", at)
	reject(old, "/unknown/repo", at)
	reject("/missing/repo", current, at)
	reject(old, "/empty/repo", at)
	reject("old/repo", current, at)
	reject("/old/../old/repo", current, at)
	reject(old, "/current/repo\x00", at)
	reject("/ ", "/未识别/ ", at)
	reject("/未识别/ ", "/ ", at)

	for _, source := range []string{old + "/", old} {
		s.paths.Store(nil) // Also recover from an unchanged mapping without a live journal.
		if err := s.RecordDirectoryMove(ctx, source, current, at); err != nil {
			t.Fatal(err)
		}
		usage, err := s.usage(ctx)
		if err != nil || usage.directoryPaths["current/repo"] != current {
			t.Fatal("verified destination missing", err)
		}
	}
	reject(old, current, at+1)
	reject(old, third, at+1)
	reject(current, old, at+1)
	reject(current, third, at+1)
	reject(third, old, at+1)

	var src, dst string
	var cutoff, revision, count int64
	err = s.db.QueryRow(`SELECT old_id,new_id,before_ts,revision,
		(SELECT COUNT(*) FROM directory_moves) FROM directory_moves CROSS JOIN usage_revision`).Scan(
		&src, &dst, &cutoff, &revision, &count)
	if err != nil || src != collect.Hash(old) || dst != collect.Hash(current) || cutoff != at || revision != 1 || count != 1 {
		t.Fatalf("unexpected stored rule: %q %q %d, revision %d count %d: %v", src, dst, cutoff, revision, count, err)
	}
}
