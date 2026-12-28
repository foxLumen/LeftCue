package collect

import (
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// DiscoverCallerLinks only reads checkpointed native evidence. Start with
// possible children so large command histories need no full content scan.
func DiscoverCallerLinks(home string) []CallerLink {
	root := sessionDir(home, ".codex")
	h := callerDB(root, "thread_history_1.sqlite", "thread_turns", "thread_items")
	if h == nil {
		return nil
	}
	defer h.Close()
	state := callerDB(root, "state_5.sqlite", "threads")
	if state == nil {
		return nil
	}
	defer state.Close()
	links := codexChildren(h, state)
	dir := sessionDir(home, ".gemini", "antigravity-cli", "conversations")
	if dir != "" {
		files, _ := os.ReadDir(dir)
		for _, file := range files {
			if !file.Type().IsRegular() || !antiFile.MatchString(file.Name()) {
				continue
			}
			id := strings.TrimSuffix(file.Name(), ".db")
			child, ok := antiFirstCall(dir, id)
			if !ok {
				continue
			}
			child.Caller = confirmedInvocation(h, state, id, child)
			if child.Caller != "" {
				links = append(links, child)
			}
		}
	}
	return links
}

func callerDB(dir, name string, tables ...string) *sql.DB {
	if dir == "" {
		return nil
	}
	path := filepath.Join(dir, name)
	if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1&_pragma=trusted_schema(OFF)&_pragma=query_only(ON)&_pragma=temp_store(MEMORY)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil
	}
	db.SetMaxOpenConns(1)
	for _, name := range tables {
		var kind string
		if db.QueryRow("SELECT type FROM pragma_table_list WHERE schema='main' AND name=?", name).Scan(&kind) != nil || kind != "table" {
			db.Close()
			return nil
		}
	}
	return db
}

var callerUUID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// Codex and ChatGPT Work share command histories. A missing parent or an
// unfamiliar launcher cannot establish which product issued a command.
func codexParentCaller(state *sql.DB, threadID string) string {
	if state == nil || threadID == "" {
		return ""
	}
	var origin string
	if state.QueryRow("SELECT min(originator) FROM threads WHERE id=? HAVING count(*)=1", threadID).Scan(&origin) != nil {
		return ""
	}
	switch origin {
	case "codex_work_desktop":
		return "ChatGPT Work"
	case "Codex Desktop", "codex_cli_rs":
		return "Codex"
	}
	return ""
}

func codexChildren(h, state *sql.DB) []CallerLink {
	ids, err := state.Query("SELECT DISTINCT id FROM threads WHERE source='exec' ORDER BY id")
	if err != nil {
		return nil
	}
	// Release the state database's single connection before looking up parents.
	var candidates []string
	for ids.Next() {
		var id string
		if ids.Scan(&id) == nil && callerUUID.MatchString(id) {
			candidates = append(candidates, id)
		}
	}
	if ids.Close() != nil || ids.Err() != nil {
		return nil
	}
	var links []CallerLink
	for _, id := range candidates {
		// Only the first native turn is owned by this invocation. A later
		// resume may be manual, even when the same client opens the thread.
		var start, end int64
		err = h.QueryRow(`SELECT started_at,completed_at FROM (
          SELECT started_at,completed_at,status,
            lead(started_at) OVER (ORDER BY rollout_ordinal) AS next_start
          FROM thread_turns WHERE thread_id=? ORDER BY rollout_ordinal LIMIT 1
        ) WHERE status='completed' AND started_at>0 AND completed_at>=started_at
          AND (next_start IS NULL OR next_start>completed_at)`, id).Scan(&start, &end)
		if err != nil {
			continue
		}
		child := CallerLink{Agent: "Codex", SourceAgent: "Codex CLI", Session: Hash("codex", id), StartedAt: start, EndedAt: end}
		child.Caller = confirmedInvocation(h, state, id, child)
		if child.Caller != "" {
			links = append(links, child)
		}
	}
	return links
}

// A timed-out CLI can still have real native usage. Native source 17, a
// first user step and a charged generation are required. Ignore inherited
// steps and do not take any token counts from the outer command's output.
func antiFirstCall(dir, id string) (CallerLink, bool) {
	db := callerDB(dir, id+".db", "trajectory_meta", "steps")
	if db == nil {
		return CallerLink{}, false
	}
	defer db.Close()
	var matches bool
	if db.QueryRow("SELECT cascade_id=? AND source=17 FROM trajectory_meta LIMIT 1", id).Scan(&matches) != nil || !matches {
		return CallerLink{}, false
	}
	rows, err := db.Query("SELECT idx,step_type,metadata FROM steps WHERE step_type IN (14,15) ORDER BY idx")
	if err != nil {
		return CallerLink{}, false
	}
	defer rows.Close()
	child := CallerLink{Agent: "Antigravity", SourceAgent: "Antigravity CLI", Session: Hash("antigravity", id)}
	for rows.Next() {
		var index, kind int64
		var metadata sql.RawBytes
		if rows.Scan(&index, &kind, &metadata) != nil {
			return CallerLink{}, false
		}
		e := decodeAntiStep(antiMessage(metadata), id, index, kind)
		if e.ID == "" {
			continue
		}
		if e.Session != child.Session || e.At < child.StartedAt {
			return CallerLink{}, false
		}
		if e.Users > 0 {
			if child.StartedAt != 0 {
				if e.At <= child.EndedAt {
					return CallerLink{}, false
				}
				break
			}
			child.StartedAt = e.At
		} else if e.Input+e.Output > 0 {
			if child.StartedAt == 0 {
				return CallerLink{}, false
			}
			child.EndedAt = max(child.EndedAt, e.At)
		}
	}
	return child, rows.Err() == nil && child.EndedAt > 0
}

// CROSS JOIN drives indexed (thread_id,turn_id) lookups from the compact
// turn table. The time bounds only narrow the search; the exact emitted
// target ID and the executed command are both required for attribution.
func confirmedInvocation(h, state *sql.DB, id string, child CallerLink) string {
	rows, err := h.Query(`SELECT i.thread_id,i.item_json FROM thread_turns t CROSS JOIN thread_items i
      ON i.thread_id=t.thread_id AND i.turn_id=t.turn_id
      WHERE t.started_at<=?1 AND t.completed_at>=?2 AND t.thread_id<>?3
        AND i.item_type='commandExecution' AND i.started_at_ms>0 AND i.completed_at_ms>=i.started_at_ms
        AND i.started_at_ms/1000<=?1 AND i.completed_at_ms/1000>=?2
        AND instr(i.item_json,?3)>0 AND length(CAST(i.item_json AS BLOB))<=1048576`,
		child.StartedAt, child.EndedAt, id)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var parent string
	for rows.Next() {
		var raw []byte
		var thread string
		if rows.Scan(&thread, &raw) != nil {
			return ""
		}
		if callerReceipt(raw, id, child.Agent) {
			if parent != "" || thread == "" {
				return ""
			}
			parent = thread
		}
	}
	if rows.Err() != nil {
		return ""
	}
	return codexParentCaller(state, parent)
}

var (
	codexExec     = regexp.MustCompile(`^(?:set -o pipefail\r?\n)?(?:/[^\s;|&]*/)?codex[ \t]+exec[ \t]+([^\n]+)`)
	antiExec      = regexp.MustCompile(`(?m)^[ \t]*(?:[A-Za-z_][A-Za-z_0-9]*=[^\s;|&]+[ \t]+)*(?:(?:\$HOME|~)?/[^\s;|&]*/)?agy[ \t]+([^\n]+)`)
	continuedCall = regexp.MustCompile(`(?:^|[ \t])(?:resume|review|--resume|--continue|-c|-r|--conversation(?:-id)?|--ephemeral|--help|--version)(?:[ \t=]|$)`)
)

func callerReceipt(raw []byte, id, agent string) bool {
	var item struct {
		Type, Status, Command, AggregatedOutput string
		ExitCode                                *int
		CommandActions                          []struct{ Command string }
	}
	if json.Unmarshal(raw, &item) != nil || item.Type != "commandExecution" || item.ExitCode == nil || len(item.CommandActions) > 1 {
		return false
	}
	command := item.Command
	if len(item.CommandActions) == 1 {
		command = item.CommandActions[0].Command
	}
	if agent == "Codex" {
		match := codexExec.FindStringSubmatch(command)
		if item.Status != "completed" || *item.ExitCode != 0 || match == nil {
			return false
		}
		args, pipe, filtered := strings.Cut(match[1], "|")
		// Accept the two observed transcript filters only with pipefail.
		// A shell fallback that prints another process's transcript is not evidence.
		pipe = strings.TrimSpace(pipe)
		if filtered && (!strings.HasPrefix(command, "set -o pipefail") || !(strings.HasPrefix(pipe, "jq ") || strings.HasPrefix(pipe, "python3 "))) {
			return false
		}
		if strings.ContainsAny(args, ";&") || continuedCall.MatchString(args) || !strings.Contains(" "+args+" ", " --json ") {
			return false
		}
	} else {
		match := antiExec.FindAllStringSubmatch(command, 2)
		if (item.Status != "completed" && item.Status != "failed") || len(match) != 1 {
			return false
		}
		args, _, _ := strings.Cut(match[0][1], "||")
		if strings.ContainsAny(args, ";&|") || continuedCall.MatchString(args) || !strings.Contains(" "+args+" ", " --output-format json ") {
			return false
		}
	}
	found := false
	for line := range strings.Lines(item.AggregatedOutput) {
		line = strings.TrimSpace(line)
		// Some stream filters keep the exact event name and ID as a pair.
		var receipt struct {
			Type, Status string
			Thread       string `json:"thread_id"`
			Conversation string `json:"conversation_id"`
		}
		if agent == "Codex" && strings.HasPrefix(line, "thread.started ") {
			receipt.Type, receipt.Thread = "thread.started", strings.TrimPrefix(line, "thread.started ")
		} else if !strings.HasPrefix(line, "{") || json.Unmarshal([]byte(line), &receipt) != nil {
			continue
		}
		if agent == "Codex" {
			if receipt.Type != "thread.started" {
				continue
			}
			if receipt.Thread != id {
				return false
			}
		} else {
			if receipt.Conversation == "" {
				continue
			}
			if receipt.Conversation != id || receipt.Status == "" {
				return false
			}
		}
		if found {
			return false
		}
		found = true
	}
	return found
}
