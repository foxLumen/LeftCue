package collect

import (
	"database/sql"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func worktreeFixtureDir(t *testing.T) string {
	t.Helper()
	// The OS temporary directory can itself use a symlink on macOS.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLinkedWorktreeRoot(t *testing.T) {
	dir := worktreeFixtureDir(t)
	main := filepath.Join(dir, "main repo")
	tree := filepath.Join(dir, "other", "feature")
	meta := filepath.Join(main, ".git", "worktrees", "feature1")
	for _, d := range []string{meta, filepath.Join(tree, "child")} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(tree, ".git")
	back := filepath.Join(meta, "gitdir")
	common := filepath.Join(meta, "commondir")
	write := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(path, want string) {
		t.Helper()
		if got := linkedWorktreeRoot(path); got != want {
			t.Fatalf("linkedWorktreeRoot(%q) = %q, want %q", path, got, want)
		}
	}
	write(file, "gitdir: "+meta)
	write(back, file)
	write(common, "../..")
	check(tree, main)
	check(main, "")
	check(filepath.Join(tree, "child"), "")
	check("feature", "")
	toMeta, err := filepath.Rel(tree, meta)
	if err != nil {
		t.Fatal(err)
	}
	toFile, err := filepath.Rel(meta, file)
	if err != nil {
		t.Fatal(err)
	}
	write(file, "gitdir: "+toMeta)
	write(back, toFile)
	check(tree, main)
	write(common, "../../../..")
	check(tree, "")
	write(common, "../..")
	write(back, filepath.Join(dir, "unrelated", ".git"))
	check(tree, "")
	write(back, file+"\n"+file)
	check(tree, "")
	write(back, strings.Repeat("a", 8192))
	check(tree, "")
	write(back, file)
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(filepath.Join(main, ".git"), alias); err != nil {
		t.Fatal(err)
	}
	write(file, "gitdir: "+filepath.Join(alias, "worktrees", "feature1"))
	check(tree, "")
	write(file, "gitdir: "+meta)
	for _, path := range []string{back, common, file, filepath.Join(main, ".git"), filepath.Dir(tree)} {
		if err := os.Rename(path, path+".real"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path+".real", path); err != nil {
			t.Fatal(err)
		}
		check(tree, "")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".real", path); err != nil {
			t.Fatal(err)
		}
	}
	check(tree, main)
}

func TestCodexWorktrees(t *testing.T) {
	home := worktreeFixtureDir(t)
	main := filepath.Join(home, "repo")
	parent := filepath.Join(main, ".worktrees")
	deleted := filepath.Join(parent, "feature")
	live := filepath.Join(parent, "existing")
	database := filepath.Join(home, ".codex", "state_5.sqlite")
	for _, path := range []string{filepath.Dir(database), filepath.Join(main, ".git"), live} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(home, "missing"), filepath.Join(parent, "linked")); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE threads (id TEXT, cwd TEXT);
		CREATE TABLE project_roots (path TEXT);
		CREATE TABLE thread_attachments (thread_id TEXT, attachment_type TEXT, payload TEXT)`)
	exec("INSERT INTO threads VALUES ('local', ?), ('other', ?)", main, home)
	exec("INSERT INTO project_roots VALUES (?)", main)
	add := func(thread, host, root, workspace string) {
		t.Helper()
		exec(`INSERT INTO thread_attachments VALUES (?, 'worktree', json_object('hostId', ?, 'root', ?, 'workspaceRoot', ?))`, thread, host, root, workspace)
	}
	for _, path := range []string{deleted, live, filepath.Join(parent, "linked"), filepath.Join(parent, "nested", "child"), filepath.Join(main, "ordinary")} {
		add("local", "local", path, path)
	}
	add("local", "local", filepath.Join(parent, "mismatch"), deleted)
	remote := filepath.Join(parent, "remote")
	add("local", "remote", remote, remote)
	other := filepath.Join(parent, "other")
	add("other", "local", other, other)
	conflict := filepath.Join(parent, "ambiguous")
	add("local", "local", conflict, conflict)
	add("other", "local", conflict, conflict)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if got := codexWorktrees(home); !maps.Equal(got, map[string]string{deleted: main}) {
		t.Fatalf("incorrect history aliases: %v", got)
	}
	if err := os.Rename(parent, parent+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(parent+".real", parent); err != nil {
		t.Fatal(err)
	}
	if got := codexWorktrees(home); len(got) != 0 {
		t.Fatalf("accepted redirected parent: %v", got)
	}
	if err := os.Remove(parent); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(parent+".real", parent); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(main, ".git"), filepath.Join(main, "gone")); err != nil {
		t.Fatal(err)
	}
	if got := codexWorktrees(home); len(got) != 0 {
		t.Fatalf("accepted non-repository: %v", got)
	}
}
