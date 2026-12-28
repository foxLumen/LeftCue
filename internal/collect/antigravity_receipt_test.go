package collect

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
)

const (
	antiTestExec        = `mkdir -p "/tmp/scratch" && codex exec -m gpt-test -c 'model_reasoning_effort="high"' -s read-only --ephemeral -C "/tmp/project" -o "/tmp/result" "private prompt"`
	antiTestSession     = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	antiTestFooter      = "codex\nprivate answer\ntokens used\n12,345\n"
	antiTestReport      = "Command output:\nOpenAI Codex v0.123.0\n--------\nworkdir: /tmp/project\nmodel: gpt-test\nprovider: openai\napproval: never\nsandbox: read-only\nreasoning effort: high\nreasoning summaries: none\nsession id: " + antiTestSession + "\n--------\nuser\nprivate prompt\n" + antiTestFooter
	antiTestJSONCommand = `codex exec --ephemeral --json -m gpt-test "private prompt"`
	antiThreadStart     = `{"type":"thread.started","thread_id":"` + antiTestSession + `"}` + "\n"
	antiTurnStart       = `{"type":"turn.started"}` + "\n"
	antiTurnItem        = `{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"private answer"}}` + "\n"
	antiTurnEnd         = `{"type":"turn.completed","usage":{"input_tokens":100,"cached_input_tokens":64,"cache_write_input_tokens":4,"output_tokens":20,"reasoning_output_tokens":12}}`
	antiTestJSON        = antiThreadStart + antiTurnStart + antiTurnItem + antiTurnEnd
)

func antiTestReceipt(cmd, executed, formatted, output string, exit int) []byte {
	args, _ := json.Marshal(map[string]string{"CommandLine": cmd})
	meta := antiFixture(4, antiFixture(3, args), 32, antiFixture(1, 1770000000), 8, antiFixture(1, 1770000010))
	result := antiFixture(1, executed, 4, output)
	if exit >= 0 {
		result = append(result, antiFixture(3, exit)...)
	}
	body := antiFixture(1, formatted, 3, antiFixture(10, antiFixture(3, result)))
	return antiFixture(1, 132, 4, 3, 5, meta, 140, antiFixture(2, body))
}

func TestAntigravityEphemeralCodexReceipt(t *testing.T) {
	path := antiTestDB(t, t.TempDir(), "parent", 1, antiFixture(7, "file:///tmp/project"))
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("ALTER TABLE steps ADD COLUMN step_payload BLOB"); err != nil {
		t.Fatal(err)
	}
	add := func(index, status, exit int) {
		t.Helper()
		payload := antiTestReceipt(antiTestExec, antiTestExec, strings.ReplaceAll(antiTestReport, "\n", "\r\n"), antiTestFooter, exit)
		if _, err := db.Exec("INSERT INTO steps VALUES (?,132,?,?,?)", index, status, []byte(antiMessage(payload).bytes(5)), payload); err != nil {
			t.Fatal(err)
		}
	}
	add(6, 3, 0)
	add(7, 1, 0)
	add(8, 3, 1)
	want := Event{Agent: "Codex", SourceAgent: "Codex CLI", Caller: "Antigravity", Provider: "未识别",
		Session: Hash("codex", antiTestSession), ID: Hash("codex-exec-receipt", antiTestSession),
		Model: "gpt-test", Dir: "/tmp/project", At: 1770000010, InvocationStart: 1770000000, Unsplit: 12345}
	var cp Checkpoint
	check := func(n int) {
		t.Helper()
		var events []Event
		if err := resumeAntigravity(path, nil, &cp, func(e Event) { events = append(events, e) }, nil); err != nil {
			t.Fatal(err)
		}
		if len(events) != 3+n || (n == 1 && events[3] != want) || events[0].Users != 1 || events[0].Agent != "Antigravity" {
			t.Fatalf("unexpected receipt or changed parent events: %+v", events)
		}
		for _, forbidden := range []string{antiTestSession, "private prompt", "private answer", "codex exec", "/tmp/result"} {
			if bytes.Contains(cp.State, []byte(forbidden)) {
				t.Fatal("raw tool data in checkpoint")
			}
		}
	}
	check(1)
	check(1)
	if _, err := db.Exec("UPDATE steps SET status=1 WHERE idx=6"); err != nil {
		t.Fatal(err)
	}
	check(0)
}

func TestAntigravityRejectsUnconfirmedExec(t *testing.T) {
	const quoted = "codex exec --ephemeral '" + antiTestReport + "'"
	for _, tc := range []struct {
		name, command, executed, report, output string
		exit                                    int
	}{
		{"absent exit", antiTestExec, antiTestExec, antiTestReport, antiTestFooter, -1},
		{"edited command", antiTestExec, "echo example", antiTestReport, antiTestFooter, 0},
		{"quoted command", "echo " + antiTestExec, "echo " + antiTestExec, antiTestReport, antiTestFooter, 0},
		{"prompt only", "codex exec 'use --ephemeral'", "codex exec 'use --ephemeral'", antiTestReport, antiTestFooter, 0},
		{"pasted receipt", quoted, quoted, antiTestReport, antiTestFooter, 0},
		{"no reply", antiTestExec, antiTestExec, "codex\n" + strings.Replace(antiTestReport, "\ncodex\n", "\n", 1), antiTestFooter, 0},
		{"duplicate session id", antiTestExec, antiTestExec, strings.Replace(antiTestReport, "session id:", "session id: "+antiTestSession+"\nsession id:", 1), antiTestFooter, 0},
		{"another command", antiTestExec + "; true", antiTestExec + "; true", antiTestReport, antiTestFooter, 0},
		{"different model", antiTestExec, antiTestExec, strings.Replace(antiTestReport, "gpt-test", "other", 1), antiTestFooter, 0},
		{"another header", antiTestExec, antiTestExec, antiTestReport + antiTestReport, antiTestFooter, 0},
		{"quoted footer", antiTestExec, antiTestExec, antiTestReport + "extra", antiTestFooter + "extra", 0},
		{"inconsistent amount", antiTestExec, antiTestExec, antiTestReport, "codex\nanswer\ntokens used\n345\n", 0},
		{"invalid amount", antiTestExec, antiTestExec, strings.Replace(antiTestReport, "12,345", "12,34", 1), strings.Replace(antiTestFooter, "12,345", "12,34", 1), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := antiTestReceipt(tc.command, tc.executed, tc.report, tc.output, tc.exit)
			if e := antiExecReceipt(payload); e != (Event{}) {
				t.Fatalf("unexpected usage: %+v", e)
			}
		})
	}
}

func TestAntigravityExecJSON(t *testing.T) {
	for _, flag := range []string{"--json", "--experimental-json"} {
		cmd := strings.Replace(antiTestJSONCommand, "--json", flag, 1)
		payload := antiTestReceipt(cmd, cmd, antiTestReport, strings.ReplaceAll(antiTestJSON, "\n", "\r\n"), 0)
		want := Event{Agent: "Codex", SourceAgent: "Codex CLI", Caller: "Antigravity", Provider: "未识别",
			Model: "gpt-test", ID: Hash("codex-exec-receipt", antiTestSession), Session: Hash("codex", antiTestSession),
			InvocationStart: 1770000000, At: 1770000010, Input: 100, Cached: 64, CacheWrite: 4, ReadKnown: true, WriteKnown: true,
			Output: 20, Reasoning: 12}
		if got := antiExecReceipt(payload); got != want {
			t.Errorf("unexpected structured usage for %s: %+v", flag, got)
		}
	}
}

func TestAntigravityRejectsIncompleteExecJSON(t *testing.T) {
	const begin = antiThreadStart + antiTurnStart
	for _, tc := range []struct{ name, cmd, raw string }{
		{"text-only", antiTestJSONCommand, antiTestFooter},
		{"formatted-only", antiTestJSONCommand, ""},
		{"not ephemeral", `codex exec --json 'private prompt'`, antiTestJSON},
		{"resume", `codex exec --ephemeral --json resume`, antiTestJSON},
		{"review", `codex exec --ephemeral --json review`, antiTestJSON},
		{"prompt contains thread", `codex exec --ephemeral --json '` + antiTestSession + `'`, antiTestJSON},
		{"no start", antiTestJSONCommand, antiTurnStart + antiTurnEnd},
		{"no turn", antiTestJSONCommand, antiThreadStart + antiTurnEnd},
		{"invalid id", antiTestJSONCommand, strings.Replace(antiTestJSON, antiTestSession, "bad", 1)},
		{"second thread", antiTestJSONCommand, antiThreadStart + antiTestJSON},
		{"second start", antiTestJSONCommand, begin + antiTurnStart + antiTurnEnd},
		{"second end", antiTestJSONCommand, antiTestJSON + "\n" + antiTurnEnd},
		{"second turn", antiTestJSONCommand, antiTestJSON + "\n" + antiTurnStart + antiTurnEnd},
		{"failure", antiTestJSONCommand, begin + `{"type":"turn.failed"}` + "\n" + antiTurnEnd},
		{"after completion", antiTestJSONCommand, antiTestJSON + "\n" + `{"type":"error"}`},
		{"truncated", antiTestJSONCommand, antiTestJSON[:len(antiTestJSON)-1]},
		{"truncated middle", antiTestJSONCommand, begin + "[truncated]\n" + antiTurnEnd},
		{"embedded", antiTestJSONCommand, begin + `{"type":"item.completed","item":` + antiTurnEnd + "}"},
		{"missing input", antiTestJSONCommand, strings.Replace(antiTestJSON, `"input_tokens":100,`, "", 1)},
		{"missing cache", antiTestJSONCommand, strings.Replace(antiTestJSON, `"cached_input_tokens":64,`, "", 1)},
		{"null cache", antiTestJSONCommand, strings.Replace(antiTestJSON, ":64", ":null", 1)},
		{"negative output", antiTestJSONCommand, strings.Replace(antiTestJSON, ":20", ":-1", 1)},
		{"invalid cache split", antiTestJSONCommand, strings.Replace(antiTestJSON, ":64", ":98", 1)},
		{"invalid reasoning", antiTestJSONCommand, strings.Replace(antiTestJSON, ":12", ":21", 1)},
		{"inconsistent total", antiTestJSONCommand, strings.Replace(antiTestJSON, `"input_tokens"`, `"total_tokens":7,"input_tokens"`, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := antiTestReceipt(tc.cmd, tc.cmd, antiTestReport, tc.raw, 0)
			if got := antiExecReceipt(payload); got != (Event{}) {
				t.Fatalf("accepted incomplete execution %+v", got)
			}
		})
	}
}
