package collect

import (
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var orcaRepositoryID = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// OrcaWorktrees recovers removed checkouts from Orca's workspace history.
// The local session index must independently confirm the full main key.
func OrcaWorktrees(home string) map[string]string {
	dir := sessionDir(home, "Library", "Application Support", "orca")
	base := sessionDir(home, "orca", "workspaces")
	if dir == "" || base == "" || !worktreeDirectory(home) {
		return nil
	}
	var history struct {
		SchemaVersion int
		Worktrees     [][]*string
	}
	if readCatalogJSON(filepath.Join(dir, "orca-usage-worktree-history.json"), &history) != nil || history.SchemaVersion != 1 {
		return nil
	}

	// Version 1 stores [repositoryUUID::absolutePath, label] pairs. Keep
	// conflicting claims blocked regardless of their order in the history.
	roots := make(map[string]string)
	owners := make(map[string]string)
	trees := make(map[string]string)
	claim := func(index map[string]string, key, value string) {
		if prev, found := index[key]; found && prev != value {
			value = ""
		}
		index[key] = value
	}
	for _, pair := range history.Worktrees {
		if len(pair) != 2 || pair[0] == nil || pair[1] == nil {
			return nil
		}
		id, path, ok := strings.Cut(*pair[0], "::")
		if !ok || !orcaRepositoryID.MatchString(id) || !filepath.IsAbs(path) || filepath.Clean(path) != path {
			continue
		}
		claim(owners, path, id)
		if *pair[1] == "" {
			claim(roots, id, path)
		} else if strings.TrimSpace(*pair[1]) != "" {
			trees[path] = id
		}
	}
	local := make(map[string]bool)
	if !readOrcaIndex(home, `
		SELECT DISTINCT json_extract(record_json,'$.location.workspaceId')
		FROM agent_session_records
		WHERE json_valid(record_json)
		  AND json_extract(record_json,'$.location.executionHostId')='local'
		  AND json_extract(record_json,'$.location.workspaceKind')='git-worktree'
		  AND json_type(record_json,'$.location.workspaceId')='text'`, func(row *sql.Rows) error {
		var key string
		if err := row.Scan(&key); err != nil {
			return err
		}
		if id, path, ok := strings.Cut(key, "::"); ok && orcaRepositoryID.MatchString(id) && filepath.IsAbs(path) {
			claim(owners, filepath.Clean(path), id)
		}
		local[key] = true
		return nil
	}) {
		return nil
	}

	out := make(map[string]string)
	for tree, id := range trees {
		root := roots[id]
		if root == "" || owners[tree] != id || owners[root] != id || !local[id+"::"+root] {
			continue
		}
		parent := filepath.Dir(tree)
		if parent != filepath.Join(base, filepath.Base(root)) || !worktreeDirectory(parent) ||
			!worktreeDirectory(filepath.Join(root, ".git")) {
			continue
		}
		if _, err := os.Lstat(tree); os.IsNotExist(err) {
			out[tree] = root
		}
	}
	return out
}
