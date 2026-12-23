package collect

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

var chatGPTProjectID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,254}$`)

// ChatGPTDirectoryNames returns display names for explicitly linked sync roots.
// A project can also mount another project's directory. Never use that mount
// as evidence of ownership, or visit a path read from the database.
func ChatGPTDirectoryNames(home string) map[string]string {
	dir := filepath.Join(home, ".codex")
	if filepath.Clean(home) != home || !worktreeDirectory(dir) {
		return nil
	}
	path := filepath.Join(dir, "state_5.sqlite")
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return nil
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1&_pragma=trusted_schema(OFF)&_pragma=query_only(ON)&_pragma=temp_store(MEMORY)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil
	}
	defer db.Close()
	var tables int
	if err := db.QueryRow(`SELECT count(*) FROM pragma_table_list
		WHERE schema='main' AND type='table' AND name IN ('projects','project_roots')`).Scan(&tables); err != nil || tables != 2 {
		return nil
	}

	// Both JSON keys must be unique, and the backing is itself a JSON string.
	// Only project IDs with an exact root and one agreed name leave SQLite.
	prefix := filepath.Join(dir, ".chatgpt-projects") + string(filepath.Separator)
	rows, err := db.Query(`
		WITH backing AS (
			SELECT p.id, p.name, b.value
			FROM projects p, json_each(CASE WHEN json_valid(p.metadata) THEN p.metadata END) b
			WHERE b.key='codex.chatGptBacking' AND typeof(p.metadata)='text'
			  AND typeof(p.id)='text' AND p.id<>'' AND typeof(p.name)='text'
			GROUP BY p.id HAVING count(*)=1 AND b.type='text'
		), linked AS (
			SELECT p.id, p.name, j.value AS projectId
			FROM backing p, json_each(CASE WHEN json_valid(p.value) THEN p.value END) j
			WHERE j.key='projectId'
			GROUP BY p.id HAVING count(*)=1 AND j.type='text'
		)
		SELECT l.projectId, min(l.name)
		FROM linked l JOIN project_roots r ON r.project_id COLLATE BINARY=l.id
		WHERE r.path COLLATE BINARY=? || l.projectId
		GROUP BY l.projectId HAVING count(DISTINCT l.name COLLATE BINARY)=1`, prefix)
	if err != nil {
		return nil
	}
	defer rows.Close()
	names := make(map[string]string)
	for rows.Next() {
		var id, name string
		if rows.Scan(&id, &name) != nil {
			return nil
		}
		if !chatGPTProjectID.MatchString(id) || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 255 ||
			strings.ContainsAny(name, `/\`) || strings.IndexFunc(name, func(r rune) bool { return !unicode.IsGraphic(r) }) >= 0 {
			continue
		}
		name = strings.TrimSpace(name)
		if name != "" && name != "." && name != ".." && name != id {
			names[prefix+id] = name
		}
	}
	if rows.Err() != nil {
		return nil
	}
	return names
}
