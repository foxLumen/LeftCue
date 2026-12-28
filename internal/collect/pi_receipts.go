package collect

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
)

// Fingerprint caller identities only. Ordinary token and title updates in
// state_5.sqlite do not change the attribution of old command receipts.
func piCallerStamp(dir string) string {
	db := callerDB(dir, "state_5.sqlite", "threads")
	if db == nil {
		return ""
	}
	defer db.Close()
	rows, err := db.Query("SELECT id,originator FROM threads WHERE originator IS NOT NULL ORDER BY id")
	if err != nil {
		return ""
	}
	defer rows.Close()
	var tags []string
	for rows.Next() {
		var id, origin string
		if rows.Scan(&id, &origin) != nil {
			return ""
		}
		tags = append(tags, id, origin)
	}
	return Hash(tags...)
}

// Re-read only changed threads when projection revisions are available.
// Keep only digests in the encrypted checkpoint. Older databases without
// the projection or with missing rows fall back to a complete lookup.
func piChangedThreads(db *sql.DB, previous map[string]string) (map[string]string, []string) {
	rows, err := db.Query(`SELECT t.thread_id,json_array(p.next_rollout_byte_offset,p.next_rollout_ordinal,p.items_revision,p.items_revision_byte_offset)
 FROM (SELECT DISTINCT thread_id FROM thread_items) t
 LEFT JOIN thread_history_projection_state p ON p.thread_id=t.thread_id`)
	if err != nil {
		return nil, nil
	}
	defer rows.Close()
	next := map[string]string{}
	changed := []string{}
	for rows.Next() {
		var id, version string
		if rows.Scan(&id, &version) != nil {
			return nil, nil
		}
		key := Hash("pi-caller", id)
		next[key] = Hash(version)
		if previous[key] != next[key] || version == "[null,null,null,null]" {
			changed = append(changed, id)
		}
	}
	if rows.Err() != nil {
		return nil, nil
	}
	return next, changed
}

// Only inspect a bounded command prefix before loading any tool output.
func resumePiReceipts(home string, c *Checkpoint, emit func(Event)) error {
	root := sessionDir(home, ".codex")
	db := callerDB(root, "thread_history_1.sqlite", "thread_items")
	if db == nil {
		return errors.New("无法读取临时调用记录")
	}
	defer db.Close()
	var previous map[string]string
	if err := c.restore(&previous); err != nil {
		return err
	}
	next, changed := piChangedThreads(db, previous)
	query := `SELECT thread_id, created_at_ms, item_json FROM thread_items
 WHERE item_type='commandExecution' AND created_at_ms>0
 AND instr(substr(CAST(item_json AS BLOB),1,4096),'--no-session')>0
 AND length(CAST(item_json AS BLOB))<=1048576`
	var args []any
	if previous != nil && changed != nil {
		ids, err := json.Marshal(changed)
		if err != nil {
			return err
		}
		query += " AND thread_id IN (SELECT value FROM json_each(?))"
		args = []any{string(ids)}
	}
	rows, err := db.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	state := callerDB(root, "state_5.sqlite", "threads")
	if state != nil {
		defer state.Close()
	}
	seen := map[string]int{}
	var out []Event
	for rows.Next() {
		var thread string
		var start int64
		var raw sql.RawBytes
		if err := rows.Scan(&thread, &start, &raw); err != nil {
			return err
		}
		events := piReceiptEvents(raw, start)
		if len(events) == 0 {
			continue
		}
		caller := codexParentCaller(state, thread)
		for _, e := range events {
			if i, ok := seen[e.ID]; ok {
				if out[i].Caller == "" {
					out[i].Caller = caller
				}
				if out[i].Session == "" {
					out[i].Session = e.Session
				}
				continue
			}
			e.Caller = caller
			seen[e.ID] = len(out)
			out = append(out, e)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, e := range out {
		emit(e)
	}
	// Completed receipts are append-only even when command history rotates.
	return c.finish(next, emit, func(func(Event)) {})
}

var (
	piShell     = regexp.MustCompile(`^/bin/(?:z|ba)?sh -l?c ((?:"(?:[^"\\]|\\.)*"|'[^']*')+)$`)
	piShellPart = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|'[^']*'`)
	piUnescape  = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\$`, `$`)
	piSetup     = regexp.MustCompile(`^zsh -ic '[^']+' 2>/dev/null; echo '([^'\n]+)'; `)
	piExec      = regexp.MustCompile(`^pi[ \t]+([a-zA-Z0-9_./,+:=@ \t-]+)[ \t]+(?:-p|--print)[ \t]+('([^']+)'|"([^"\\$\x60]+)"|([a-zA-Z0-9_./-]+))(.*)$`)
	piTail      = regexp.MustCompile(`^\| tail -n [1-9][0-9]*$`)
	piSelect    = regexp.MustCompile(`^\| jq -c 'select\(\s*\.type\s*==\s*"[a-z_]+"(?:\s+or\s+\.type\s*==\s*"[a-z_]+")*\s*\)'$`)
	piExit      = regexp.MustCompile(`^; (\w+)=\$\?; echo "\\n(\w+)=\$(\w+)"$`)
)

type piCall struct{ prompt, provider, model, effort string }

// Only allow a direct invocation and output filters that cannot synthesize
// a receipt. A pipe exit code alone is insufficient; require the complete
// final agent event and the same prompt, route and invocation window below.
func parsePiCall(cmd, output string) (piCall, string) {
	if shell := piShell.FindStringSubmatch(cmd); shell != nil {
		var unwrapped strings.Builder
		for _, part := range piShellPart.FindAllString(shell[1], -1) {
			s := part[1 : len(part)-1]
			if part[0] == '"' {
				s = piUnescape.Replace(s)
			}
			unwrapped.WriteString(s)
		}
		cmd = unwrapped.String()
	}
	if setup := piSetup.FindStringSubmatch(cmd); setup != nil {
		// Discard all output from an interactive shell probe before Pi.
		if strings.Count(output, setup[1]+"\n") != 1 {
			return piCall{}, ""
		}
		_, output, _ = strings.Cut(output, setup[1]+"\n")
		cmd = cmd[len(setup[0]):]
	}
	m := piExec.FindStringSubmatch(strings.TrimPrefix(cmd, "set -o pipefail; "))
	if m == nil {
		return piCall{}, ""
	}
	tail := strings.TrimSpace(strings.TrimPrefix(m[6], " 2>&1"))
	if tail != "" && !piTail.MatchString(tail) && !(piSelect.MatchString(tail) && strings.Contains(tail, `"agent_end"`)) {
		exit := piExit.FindStringSubmatch(tail)
		if exit == nil || exit[1] != exit[3] || !strings.HasSuffix(strings.TrimSpace(output), "\n"+exit[2]+"=0") {
			return piCall{}, ""
		}
	}
	call := piCall{prompt: m[3] + m[4] + m[5]}
	flags := strings.Fields(m[1])
	var ephemeral, jsonMode bool
	for i := 0; i < len(flags); i++ {
		switch flag := flags[i]; flag {
		case "--no-session":
			ephemeral = true
		case "--no-tools", "--approve":
		case "--provider", "--model", "--mode", "--thinking", "--tools":
			i++
			if i >= len(flags) || strings.HasPrefix(flags[i], "-") {
				return piCall{}, ""
			}
			switch flag {
			case "--provider":
				call.provider = flags[i]
			case "--model":
				call.model = flags[i]
			case "--mode":
				jsonMode = flags[i] == "json"
			case "--thinking":
				switch flags[i] {
				case "off", "minimal", "low", "medium", "high", "xhigh", "max":
					call.effort = flags[i]
				}
			}
		default:
			return piCall{}, ""
		}
	}
	if !ephemeral || !jsonMode {
		return piCall{}, ""
	}
	return call, output
}

type piReceiptMessage struct {
	Role, Provider, Model, StopReason, ResponseID string
	Timestamp                                     int64
	Content                                       json.RawMessage
	Usage                                         struct {
		Input, Output, CacheRead, CacheWrite *int64
		TotalTokens, Reasoning               int64
	}
}

func piReceiptEvents(raw []byte, start int64) []Event {
	var item struct {
		Type, Status, Command, AggregatedOutput, Cwd string
		ExitCode                                     *int
		DurationMs                                   int64
	}
	if json.Unmarshal(raw, &item) != nil || item.Type != "commandExecution" || item.Status != "completed" ||
		item.ExitCode == nil || *item.ExitCode != 0 || item.DurationMs <= 0 || start <= 0 {
		return nil
	}
	call, output := parsePiCall(item.Command, item.AggregatedOutput)
	if output == "" {
		return nil
	}
	return call.receipts(output, item.Command, item.Cwd, start, item.DurationMs)
}

func (call piCall) receipts(output, command, cwd string, start, duration int64) []Event {
	var session string
	var messages []piReceiptMessage
	for line := range strings.Lines(output) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") || !(strings.Contains(line, `"agent_end"`) || strings.Contains(line, `"session"`)) {
			continue
		}
		var record struct {
			Type, ID string
			Messages []piReceiptMessage
		}
		if json.Unmarshal([]byte(line), &record) != nil {
			continue
		}
		switch record.Type {
		case "session":
			if session != "" || messages != nil || !callerUUID.MatchString(record.ID) {
				return nil
			}
			session = Hash("pi", record.ID)
		case "agent_end":
			if messages != nil || len(record.Messages) < 2 {
				return nil
			}
			messages = record.Messages
		}
	}
	if len(messages) < 2 || messages[0].Role != "user" {
		return nil
	}
	var parts []struct{ Type, Text string }
	if json.Unmarshal(messages[0].Content, &parts) != nil || len(parts) != 1 || parts[0].Type != "text" || parts[0].Text != call.prompt {
		return nil
	}
	var events []Event
	for i, m := range messages {
		if m.Timestamp < start || m.Timestamp-start > duration {
			return nil
		}
		if i == 0 || m.Role == "toolResult" && i < len(messages)-1 {
			continue
		}
		final := i == len(messages)-1
		if m.Role != "assistant" || (final && m.StopReason != "stop") || (!final && m.StopReason != "toolUse") ||
			!antiModel.MatchString(m.Model) || (call.model != "" && call.model != m.Model) || (call.provider != "" && call.provider != m.Provider) ||
			strings.TrimSpace(m.ResponseID) == "" || len(m.ResponseID) > 256 || strings.ContainsAny(m.ResponseID, "\x00\r\n") || strings.Contains(command, m.ResponseID) {
			return nil
		}
		provider := piProvider(m.Provider)
		if provider == "未识别" || provider == grokAPIProvider {
			return nil
		}
		u := m.Usage
		left := u.TotalTokens
		for _, p := range []*int64{u.Input, u.CacheRead, u.CacheWrite, u.Output} {
			if p == nil || *p < 0 || *p > left {
				return nil
			}
			left -= *p
		}
		if left != 0 || u.TotalTokens <= 0 || u.Reasoning < 0 || u.Reasoning > *u.Output {
			return nil
		}
		e := Event{Agent: "Pi", SourceAgent: "Pi CLI", Session: session, Model: m.Model, Provider: provider,
			ID: Hash("pi-response", m.Provider, m.ResponseID), At: m.Timestamp / 1000, Effort: call.effort,
			PlainKnown: true, ReadKnown: true, WriteKnown: true, PlainInput: *u.Input, Reasoning: u.Reasoning}
		if filepath.IsAbs(cwd) && !strings.ContainsAny(cwd, "\x00\r\n") {
			e.Dir = cwd
		}
		addTokenBuckets(&e, *u.Input, *u.CacheRead, *u.CacheWrite, *u.Output, u.TotalTokens)
		events = append(events, e)
	}
	return events
}
