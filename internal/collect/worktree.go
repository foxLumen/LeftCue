package collect

import (
	"database/sql"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

const gitLinkLimit = 4096

// Every component must be a real directory. Checking only the final .git
// entry would still allow a symlink in its parent chain to redirect a read.
func worktreeDirectory(path string) bool {
	if len(path) > gitLinkLimit || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return false
	}
	root := filepath.VolumeName(path) + string(filepath.Separator)
	for _, part := range strings.Split(strings.TrimPrefix(path, root), string(filepath.Separator)) {
		root = filepath.Join(root, part)
		if info, err := os.Lstat(root); err != nil || !info.IsDir() {
			return false
		}
	}
	return true
}

// Git writes one path per file. Relative paths are relative to the directory
// holding that particular file, including the usual "../.." in commondir.
func worktreeLink(dir, name, prefix string) string {
	path := filepath.Join(dir, name)
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() > gitLinkLimit {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if after, err := f.Stat(); err != nil || !os.SameFile(before, after) {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(f, gitLinkLimit+1))
	if err != nil || len(data) > gitLinkLimit {
		return ""
	}
	line := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	target, ok := strings.CutPrefix(line, prefix)
	if !ok || target == "" || strings.ContainsAny(target, "\x00\r\n") || filepath.Clean(target) != target {
		return ""
	}
	if filepath.IsAbs(target) {
		return target
	}
	return filepath.Join(dir, target)
}

// Only a linked checkout root has both a .git pointer to the main repository's
// private worktrees entry and a backlink there to this exact .git file.
func linkedWorktreeRoot(path string) string {
	if !worktreeDirectory(path) {
		return ""
	}
	meta := worktreeLink(path, ".git", "gitdir: ")
	entries := filepath.Dir(meta)
	common := filepath.Dir(entries)
	if filepath.Base(entries) != "worktrees" || filepath.Base(common) != ".git" ||
		!worktreeDirectory(meta) || worktreeLink(meta, "commondir", "") != common ||
		worktreeLink(meta, "gitdir", "") != filepath.Join(path, ".git") {
		return ""
	}
	return filepath.Dir(common)
}

// A deleted checkout has no Git pointers left. Codex's two attachment paths
// both name the checkout, not the original. Require its exact parent repository
// to be both the host thread's cwd and a registered local project root.
func codexWorktrees(home string) map[string]string {
	dir := filepath.Join(home, ".codex")
	if !worktreeDirectory(dir) {
		return nil
	}
	path := filepath.Join(dir, "state_5.sqlite")
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return nil
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1&_pragma=trusted_schema(OFF)&_pragma=temp_store(MEMORY)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.Query(`
		SELECT json_extract(a.payload,'$.root') AS checkout, MIN(t.cwd)
		FROM thread_attachments a JOIN threads t ON t.id=a.thread_id
		WHERE a.attachment_type='worktree' AND json_valid(a.payload)
		  AND json_extract(a.payload,'$.hostId')='local'
		  AND json_extract(a.payload,'$.root')=json_extract(a.payload,'$.workspaceRoot')
		GROUP BY checkout
		HAVING COUNT(DISTINCT t.cwd)=1 AND MIN(t.cwd) IN (SELECT path FROM project_roots)`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	aliases := make(map[string]string)
	for rows.Next() {
		var tree, main string
		if rows.Scan(&tree, &main) != nil {
			return nil
		}
		parent := filepath.Dir(tree)
		if !filepath.IsAbs(main) || filepath.Clean(main) != main || filepath.Clean(tree) != tree ||
			parent != filepath.Join(main, ".worktrees") || !worktreeDirectory(filepath.Join(main, ".git")) {
			continue
		}
		if info, err := os.Lstat(parent); !os.IsNotExist(err) && (err != nil || !info.IsDir()) {
			continue
		}
		if _, err := os.Lstat(tree); os.IsNotExist(err) {
			aliases[tree] = main
		}
	}
	if rows.Err() != nil {
		return nil
	}
	return aliases
}
