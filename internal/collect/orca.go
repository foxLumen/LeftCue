package collect

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// Orca delegates requests to native agents. Only consult its session index for
// attribution; its usage rollups also include sessions outside Orca. Never
// open a path supplied by the index or count its context-window snapshots.
func readOrcaIndex(home, query string, visit func(*sql.Rows) error) bool {
	dir := sessionDir(home, "Library", "Application Support", "orca")
	if dir == "" {
		return false
	}
	path := filepath.Join(dir, "agent-session-domain.db")
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return false
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1&_pragma=trusted_schema(OFF)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return false
	}
	defer db.Close()
	rows, err := db.Query(query)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		if visit(rows) != nil {
			return false
		}
	}
	return rows.Err() == nil
}

// A resumed or adopted session can contain earlier Pi requests. Record Orca
// as caller only for Pi sessions created locally, excluding copied history.
func orcaPiSessions(home string) map[string]bool {
	sessions := make(map[string]bool)
	ok := readOrcaIndex(home, `
		SELECT DISTINCT json_extract(h.value, '$.handle.nativeId')
		FROM agent_session_records a, json_each(a.record_json, '$.providerHandleChain') h
		WHERE json_valid(a.record_json) AND h.type='object'
		  AND json_extract(a.record_json, '$.location.executionHostId')='local'
		  AND json_extract(h.value, '$.origin')='created'
		  AND json_extract(h.value, '$.handle.agent')='pi'
		  AND json_type(h.value, '$.handle.nativeId')='text'`, func(row *sql.Rows) error {
		var path string
		if err := row.Scan(&path); err != nil {
			return err
		}
		if filepath.IsAbs(path) && filepath.Ext(path) == ".jsonl" {
			sessions[filepath.Clean(path)] = true
		}
		return nil
	})
	if !ok {
		return nil
	}
	return sessions
}

// Imported Codex history has the original turn IDs, too. Require an Orca
// execution fence and a start time after session creation. The caller also
// checks that the native thread and turn match the same Orca session.
func orcaCodexTurns(home string) map[string]map[string]bool {
	turns := make(map[string]map[string]bool)
	ok := readOrcaIndex(home, `
		SELECT DISTINCT json_extract(h.value, '$.handle.threadId'), j.provider_turn_id
		FROM agent_session_records a
		JOIN journal_items j ON a.session_id=j.session_id
		JOIN json_each(a.record_json, '$.providerHandleChain') h
		WHERE j.kind='turn' AND j.owner_fence>0 AND j.provider_turn_id<>''
		  AND json_valid(a.record_json) AND json_valid(j.payload_json) AND h.type='object'
		  AND json_extract(a.record_json, '$.location.executionHostId')='local'
		  AND json_extract(j.payload_json, '$.body.startedAt') >= json_extract(a.record_json, '$.createdAt')
		  AND json_extract(h.value, '$.handle.provider')='codex'
		  AND json_extract(h.value, '$.handle.threadId')<>''`, func(row *sql.Rows) error {
		var thread, turn string
		if err := row.Scan(&thread, &turn); err != nil {
			return err
		}
		if turns[thread] == nil {
			turns[thread] = make(map[string]bool)
		}
		turns[thread][turn] = true
		return nil
	})
	if !ok {
		return nil
	}
	return turns
}
