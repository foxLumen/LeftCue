package collect

import (
	"database/sql"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	_ "modernc.org/sqlite"
)

func Codex(home string) []Source {
	cli := codexSource(orcaCodexTurns(home))
	cli.CallerLinks = DiscoverCallerLinks(home)
	// An indexed launcher only selects old files to revisit. Attribution
	// must still come from the original rollout's own session header.
	if sessions := t3Sessions(home); len(sessions) > 0 {
		original := cli.Resolver
		cli.Resolver = func(path string) string {
			key := original(path)
			// A compressed rollover can append a second UUID to the filename.
			for part := range strings.SplitSeq(filepath.Base(path), "_") {
				if sessions[rolloutThread(part)] {
					return key + ":t3-v1"
				}
			}
			return key
		}
	}
	work := Source{Agent: "ChatGPT Work", Parse: parseCodexWork, Incremental: resumeWork}
	if root := sessionDir(home, ".codex"); root != "" {
		for _, sub := range []string{"sessions", "archived_sessions"} {
			cli.Files = append(cli.Files, FilesUnder(filepath.Join(root, sub), func(path string) bool {
				return filepath.Ext(rolloutName(path)) == ".jsonl"
			})...)
		}
		path := filepath.Join(root, "state_5.sqlite")
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
			work.Files = []string{path}
		}
	}
	return []Source{cli, work}
}

func t3Sessions(home string) map[string]bool {
	db := callerDB(sessionDir(home, ".codex"), "state_5.sqlite", "threads")
	if db == nil {
		return nil
	}
	defer db.Close()
	rows, err := db.Query("SELECT id FROM threads WHERE originator='T3 Code'")
	if err != nil {
		return nil
	}
	defer rows.Close()
	sessions := map[string]bool{}
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil && callerUUID.MatchString(id) {
			sessions[id] = true
		}
	}
	return sessions
}

// Work keeps thread totals. Restrict the projection to usage metadata and read
// only the checkpointed file. Never open the agent's WAL or acquire a lock.
func parseCodexWork(path string, _ io.Reader, emit func(Event), _ func(Quota)) error {
	return resumeWork(path, nil, nil, emit, nil)
}

type workThread struct {
	At, Tokens                   int64
	Dir, Model, Effort, Provider string
}

func resumeWork(path string, _ io.Reader, c *Checkpoint, emit func(Event), _ func(Quota)) error {
	threads := map[string]workThread{}
	if err := c.restore(&threads); err != nil {
		return err
	}
	// Compare in SQLite. An updated_at watermark alone misses deletions,
	// backdated imports and same-second edits. Only return changed rows.
	prior := []byte("{}")
	if c != nil && len(c.State) > 0 {
		prior = c.State
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1&_pragma=trusted_schema(OFF)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.Query(`WITH previous AS (
		SELECT key AS id, json_extract(value,'$.At') AS at_time, json_extract(value,'$.Tokens') AS tokens,
		json_extract(value,'$.Dir') AS dir, json_extract(value,'$.Model') AS model,
		json_extract(value,'$.Effort') AS effort, json_extract(value,'$.Provider') AS provider FROM json_each(?)
	), current AS (
		SELECT id, updated_at, tokens_used, coalesce(cwd,''), coalesce(model,''),
			coalesce(reasoning_effort,''), coalesce(model_provider,'')
		FROM threads WHERE originator='codex_work_desktop' AND tokens_used>0 AND updated_at>0 AND id<>''
	)
	SELECT * FROM current EXCEPT SELECT * FROM previous
	UNION ALL SELECT id,0,0,'','','','' FROM previous WHERE id NOT IN (SELECT id FROM current)`, string(prior))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var r workThread
		if err := rows.Scan(&id, &r.At, &r.Tokens, &r.Dir, &r.Model, &r.Effort, &r.Provider); err != nil {
			return err
		}
		if r.At == 0 {
			delete(threads, id)
		} else {
			threads[id] = r
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(threads)) {
		r := threads[id]
		emit(Event{ID: Hash("work-thread", id), Agent: "ChatGPT Work", At: r.At, Unsplit: r.Tokens, RawTotal: r.Tokens,
			Dir: r.Dir, Model: r.Model, Effort: r.Effort, Session: Hash("codex", id), Provider: codexProvider(r.Provider, true)})
	}
	return c.save(threads)
}
