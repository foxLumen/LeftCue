package collect

import (
	"database/sql"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func TestOrcaWorktrees(t *testing.T) {
	home := worktreeFixtureDir(t)
	dir := filepath.Join(home, "Library", "Application Support", "orca")
	history := filepath.Join(dir, "orca-usage-worktree-history.json")
	main := filepath.Join(home, "projects", "demo")
	other := filepath.Join(home, "archive", "demo")
	base := filepath.Join(home, "orca", "workspaces", "demo")
	gone := filepath.Join(base, "gone")
	reused := filepath.Join(base, "live")
	for _, path := range []string{dir, filepath.Join(main, ".git"), filepath.Join(other, ".git"), reused} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	linked := filepath.Join(base, "link")
	if err := os.Symlink(filepath.Join(home, "absent"), linked); err != nil {
		t.Fatal(err)
	}
	const (
		repo   = "00000000-0000-4000-8000-000000000001::"
		second = "00000000-0000-4000-8000-000000000002::"
	)
	write := func(version int, pairs ...[]string) {
		t.Helper()
		b, err := json.Marshal(map[string]any{"schemaVersion": version, "worktrees": pairs})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(history, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want map[string]string) {
		t.Helper()
		if got := OrcaWorktrees(home); !maps.Equal(got, want) {
			t.Fatalf("aliases %v, want %v", got, want)
		}
	}
	root := []string{repo + main, ""}
	tree := []string{repo + gone, "task"}
	write(1, root, tree)
	check(nil)
	db, err := sql.Open("sqlite", filepath.Join(dir, "agent-session-domain.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE agent_session_records(record_json TEXT);
		INSERT INTO agent_session_records VALUES
		(json_object('location',json_object('executionHostId','remote','workspaceKind','git-worktree','workspaceId',?))),
		(json_object('location',json_object('executionHostId','local','workspaceKind','plain','workspaceId',?))),
		(json_object('location',json_object('executionHostId','local','workspaceKind','git-worktree','workspaceId',?))),
		(json_object('location',json_object('executionHostId','local','workspaceKind','git-worktree','workspaceId',?)))`,
		second+main, second+main, repo+main, second+other)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{gone: main}
	check(want)
	write(1, tree, root, tree, []string{repo + reused, "active"}, []string{repo + linked, "dangling"},
		[]string{repo + filepath.Join(base, "nested", "child"), "nested"},
		[]string{repo + filepath.Join(home, "ordinary"), "ordinary"},
		[]string{repo + base + "/../demo/invalid", "traversal"})
	check(want)
	write(2, root, tree)
	check(nil)
	write(1, []string{second + main, ""}, []string{second + gone, "remote"})
	check(nil)
	write(1, root, tree, []string{repo + other, ""})
	check(nil)
	write(1, root, tree, []string{second + other, ""}, []string{second + gone, "conflict"})
	check(nil)
	write(1, root, []string{repo + gone, ""})
	check(nil)
	write(1, root, []string{repo + gone})
	check(nil)
	write(1, root, tree)
	for _, path := range []string{base, filepath.Join(main, ".git"), history} {
		if err := os.Rename(path, path+".real"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path+".real", path); err != nil {
			t.Fatal(err)
		}
		check(nil)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".real", path); err != nil {
			t.Fatal(err)
		}
	}
	check(want)
	// Even if the history file names only one owner, a local session in a
	// different repository proves this checkout path has been reused.
	db, err = sql.Open("sqlite", filepath.Join(dir, "agent-session-domain.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO agent_session_records VALUES
		(json_object('location',json_object('executionHostId','local','workspaceKind','git-worktree','workspaceId',?)))`, second+gone)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	check(nil)
}
