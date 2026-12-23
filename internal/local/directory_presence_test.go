package local

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"leftcue/internal/collect"
)

func TestDirectoryPresenceRefresh(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	home := t.TempDir()
	t.Setenv("HOME", home)
	cwd := filepath.Join(home, "project")
	log := filepath.Join(home, "log")
	if err := os.WriteFile(log, []byte("journal"), 0600); err != nil {
		t.Fatal(err)
	}
	mkdir := func() {
		t.Helper()
		if err := os.Mkdir(cwd, 0700); err != nil {
			t.Fatal(err)
		}
	}
	mkdir()
	parses := 0
	src := collect.Source{Agent: "Pi", Files: []string{log}, Workspace: func(e collect.Event) string { return e.Dir },
		Parse: func(_ string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
			parses++
			emit(collect.Event{ID: "one", Dir: cwd, At: historyStart().Unix(), Input: 13, Output: 5})
			return nil
		}}
	scan := func(label, path string) *usageRollup {
		t.Helper()
		if !s.begin() {
			t.Fatal("scan in progress")
		}
		s.scan(ctx, []collect.Source{src})
		u, err := s.usage(ctx)
		if err != nil || len(u.rows) != 1 || u.rows[0].Dir != label || u.directoryPaths[label] != path || u.rows[0].dirID != collect.Hash(cwd) || u.rows[0].Total != 18 || parses != 1 {
			t.Fatal(err, u, parses)
		}
		return u
	}
	start := scan("project", cwd)
	if err := os.Remove(cwd); err != nil {
		t.Fatal(err)
	}
	// A GET before a scan must not probe the filesystem.
	if still, err := s.usage(ctx); err != nil || still != start {
		t.Fatal(err, still)
	}
	gone := scan(deletedDir, "")
	if len(gone.directoryPaths) != 0 || gone == start || gone.key.revision != start.key.revision || gone != scan(deletedDir, "") {
		t.Fatal("expected a reusable display-only snapshot")
	}
	mkdir()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	s.refreshMissingDirectories(cancelled)
	if still, err := s.usage(ctx); err != nil || still != gone {
		t.Fatal("cancelled scan replaced the snapshot")
	}
	restored := scan("project", cwd)
	if restored.key.revision != start.key.revision || start.rows[0].Dir != "project" || gone.rows[0].Dir != deletedDir {
		t.Fatal("receipt or published snapshot changed")
	}
}

func TestPresenceUsesEffectiveDirectory(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	home := t.TempDir()
	t.Setenv("HOME", home)
	current := filepath.Join(home, "current", "chat")
	old := filepath.Join(home, "old", "chat")
	syncRoot := filepath.Join(home, ".codex", ".chatgpt-projects", "abc")
	if err := os.MkdirAll(current, 0700); err != nil {
		t.Fatal(err)
	}
	at := historyStart().Unix() + 300
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = insertEvents(ctx, tx, "journal", []collect.Event{
		{ID: "one", Dir: old, At: at - 1, Input: 1},
		{ID: "two", Dir: syncRoot, At: at - 1, Input: 2},
		{ID: "three", Dir: current, At: at, Input: 4},
		{ID: "reuse", Dir: old, At: at, Input: 8},
	}); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err = s.RecordDirectoryMove(ctx, old, current, at); err != nil {
		t.Fatal(err)
	}
	if err = s.RecordDirectoryRename(ctx, syncRoot, current, at); err != nil {
		t.Fatal(err)
	}
	s.refreshMissingDirectories(ctx)
	u, err := s.usage(ctx)
	if err != nil || len(u.rows) != 2 || len(u.directoryPaths) != 1 || u.directoryPaths["chat"] != current {
		t.Fatal(err, u)
	}
	want := map[string]int64{"chat": 7, deletedDir: 8}
	for _, r := range u.rows {
		if want[r.Dir] != r.Total {
			t.Fatal(r)
		}
		delete(want, r.Dir)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
	var n int
	if err = s.db.QueryRow("SELECT count(*) FROM events WHERE dir_id=?", collect.Hash(old)).Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
}

func TestDirectoryMissingNeedsLocalEvidence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	roots := []string{home}
	if err := os.Symlink(filepath.Join(home, "unavailable"), filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{home, home + "-other/gone", filepath.Join(home, "link", "x"), filepath.Join(home, "Library", "CloudStorage", "offline"), filepath.Join(home, "Library", "Mobile Documents", "offline"), filepath.Join("/", "Volumes", "leftcue-fixture", "project")} {
		if directoryMissing(path, roots) {
			t.Fatal(path)
		}
	}
	if directoryMissing(filepath.Join(home, "offline", "project"), []string{filepath.Join(home, "offline")}) {
		t.Fatal("missing root")
	}
	s := openTest(t)
	path := filepath.Join(home, "missing", "child")
	id := collect.Hash(path)
	s.rememberJournal("import", "1", []collect.Event{{Agent: "Codex", Dir: path, Input: 1}}, false)
	s.refreshMissingDirectories(t.Context())
	if s.missing.Load() != nil {
		t.Fatal("import triggered a probe")
	}
	s.rememberPaths(path)
	s.rememberJournal("import", "2", []collect.Event{{Dir: path, Input: 1}}, false)
	s.refreshMissingDirectories(t.Context())
	if s.missing.Load() == nil || !(*s.missing.Load())[id] {
		t.Fatal("native evidence was lost")
	}
}
