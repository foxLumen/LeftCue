package collect

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	piTestCmd   = `pi --provider dgx-qwen --model example --thinking off --no-session --mode json -p 'private prompt'`
	piTestHead  = `{"type":"session","id":"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa","cwd":"/example"}`
	piTestFinal = `{"type":"agent_end","messages":[{"role":"user","timestamp":100110,"content":[{"type":"text","text":"private prompt"}]},{"role":"assistant","stopReason":"stop","timestamp":100120,"responseId":"private-response","model":"example","provider":"dgx-qwen","usage":{"input":3,"output":4,"cacheRead":2,"cacheWrite":1,"totalTokens":10}}]}`
)

func piTestCommand(command, output string) []byte {
	raw, _ := json.Marshal(map[string]any{"type": "commandExecution", "command": command, "aggregatedOutput": output, "status": "completed", "exitCode": 0, "durationMs": 1000, "cwd": "/example"})
	return raw
}

func TestPiReceipts(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".codex")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	exec := func(file, query string, args ...any) {
		t.Helper()
		db, err := sql.Open("sqlite", filepath.Join(root, file))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err = db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("state_5.sqlite", `CREATE TABLE threads(id TEXT,originator TEXT);INSERT INTO threads VALUES('parent','codex_work_desktop'),('other','codex_cli_rs')`)
	const h = "thread_history_1.sqlite"
	exec(h, `CREATE TABLE thread_items(thread_id TEXT,created_at_ms INTEGER,item_type TEXT,item_json TEXT)`)
	add := func(thread, cmd, out string) {
		exec(h, "INSERT INTO thread_items VALUES (?,100000,'commandExecution',?)", thread, string(piTestCommand(cmd, out)))
	}
	add("missing", piTestCmd, piTestFinal)
	add("parent", piTestCmd, piTestHead+"\n"+piTestFinal)
	add("parent", piTestCmd, piTestHead+"\n"+piTestFinal)
	add("other", piTestCmd+" | tail -n 3", strings.Replace(piTestFinal, "private-response", "second", 1))
	add("missing", piTestCmd+" | jq -c 'select(.type==\"agent_end\")'", strings.Replace(piTestFinal, "private-response", "third", 1))
	var got []Event
	if err := resumePiReceipts(home, nil, func(e Event) { got = append(got, e) }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d unique receipts", len(got))
	}
	expected := map[string]string{
		Hash("pi-response", "dgx-qwen", "private-response"): "ChatGPT Work",
		Hash("pi-response", "dgx-qwen", "second"):           "Codex",
		Hash("pi-response", "dgx-qwen", "third"):            "",
	}
	for _, e := range got {
		caller, ok := expected[e.ID]
		want := Event{
			ID: e.ID, Agent: "Pi", SourceAgent: "Pi CLI", Caller: caller, At: 100, Dir: "/example",
			Provider: "DGX 本地", Model: "example", Effort: "off", Input: 6, Output: 4,
			CacheWrite: 1, Cached: 2, RawTotal: 10, PlainInput: 3, PlainKnown: true, ReadKnown: true, WriteKnown: true,
		}
		if caller == "ChatGPT Work" {
			want.Session = Hash("pi", "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
		}
		if !ok || e != want {
			t.Fatalf("unexpected receipt %+v", e)
		}
		delete(expected, e.ID)
	}
}

func TestPiToolReceiptsFromFinalSnapshot(t *testing.T) {
	const tool = `{"role":"assistant","stopReason":"toolUse","timestamp":100115,"responseId":"tool-response","model":"example","provider":"dgx-qwen","usage":{"input":1,"output":2,"cacheRead":0,"cacheWrite":0,"totalTokens":3}},{"role":"toolResult","timestamp":100116},`
	final := strings.Replace(piTestFinal, `{"role":"assistant"`, tool+`{"role":"assistant"`, 1)
	for _, tc := range []struct{ cmd, out string }{
		{`/bin/zsh -lc "` + piTestCmd + ` 2>&1"`, strings.Replace(final, "agent_end", "message_end", 1) + "\n" + final},
		{`zsh -ic 'true' 2>/dev/null; echo 'start'; ` + piTestCmd + " | tail -n 5", piTestFinal + "\nstart\n" + final},
		{"set -o pipefail; " + piTestCmd + ` 2>&1; ec=$?; echo "\nSTATUS=$ec"`, final + "\nSTATUS=0"},
	} {
		got := piReceiptEvents(piTestCommand(tc.cmd, tc.out), 100000)
		if len(got) != 2 || got[0].RawTotal != 3 || got[1].RawTotal != 10 || got[0].ID == got[1].ID {
			t.Fatalf("lost or repeated a tool response: %+v", got)
		}
	}
}

func TestRejectUnconfirmedPiReceipt(t *testing.T) {
	raw := string(piTestCommand(piTestCmd, piTestFinal))
	for _, failed := range []string{strings.Replace(raw, `"exitCode":0`, `"exitCode":1`, 1), strings.Replace(raw, `"completed"`, `"failed"`, 1)} {
		if len(piReceiptEvents([]byte(failed), 100000)) != 0 {
			t.Fatal("accepted failed command")
		}
	}
	for _, tc := range []struct{ name, cmd, out string }{
		{"quoted", "echo " + piTestCmd, piTestFinal},
		{"saved", strings.Replace(piTestCmd, "--no-session", "", 1), piTestFinal},
		{"shell fallback", piTestCmd + " || true", piTestFinal},
		{"untrusted pipe", piTestCmd + " | python3 filter.py", piTestFinal},
		{"modified JSON", piTestCmd + ` | jq -c '.type="agent_end"'`, piTestFinal},
		{"nested text", piTestCmd, `{"type":"message_end","message":` + piTestFinal + "}"},
		{"failed inner command", piTestCmd + `; ec=$?; echo "\nSTATUS=$ec"`, piTestFinal + "\nSTATUS=1"},
		{"model mismatch", piTestCmd, strings.Replace(piTestFinal, "example", "other", 1)},
		{"prompt mismatch", piTestCmd, strings.Replace(piTestFinal, "private prompt", "other", 1)},
		{"incomplete", piTestCmd, strings.Replace(piTestFinal, "agent_end", "message_end", 1)},
		{"duplicate end", piTestCmd, piTestFinal + "\n" + piTestFinal},
		{"aborted", piTestCmd, strings.Replace(piTestFinal, "stop\"", "aborted\"", 1)},
		{"mismatched usage", piTestCmd, strings.Replace(piTestFinal, "Tokens\":10", "Tokens\":11", 1)},
		{"missing usage", piTestCmd, strings.Replace(piTestFinal, "\"cacheRead\":2,", "", 1)},
		{"late receipt", piTestCmd, strings.Replace(piTestFinal, "100120", "200120", 1)},
		{"grok", strings.Replace(piTestCmd, "dgx-qwen", "xai", 1), strings.Replace(piTestFinal, "dgx-qwen", "xai", 1)},
		{"cursor", strings.Replace(piTestCmd, "dgx-qwen", "cursor-agent", 1), strings.Replace(piTestFinal, "dgx-qwen", "cursor-agent", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if len(piReceiptEvents(piTestCommand(tc.cmd, tc.out), 100000)) != 0 {
				t.Fatal("accepted unverified receipt")
			}
		})
	}
}

func TestPiReceiptProgress(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".codex")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "thread_history_1.sqlite")
	save := func(q string, args ...any) {
		t.Helper()
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err = db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	save(`CREATE TABLE thread_items(thread_id TEXT,created_at_ms INTEGER,item_type TEXT,item_json TEXT);
 CREATE TABLE thread_history_projection_state(thread_id TEXT PRIMARY KEY,next_rollout_byte_offset INTEGER,next_rollout_ordinal INTEGER,items_revision TEXT,items_revision_byte_offset INTEGER);
 INSERT INTO thread_history_projection_state VALUES('sensitive-thread',5,1,'initial',5);
 INSERT INTO thread_items VALUES('sensitive-thread',100000,'commandExecution',?)`, string(piTestCommand(piTestCmd, piTestFinal)))
	var c Checkpoint
	check := func(want int) {
		t.Helper()
		var events []Event
		if err := resumePiReceipts(home, &c, func(e Event) { events = append(events, e) }); err != nil {
			t.Fatal(err)
		}
		if len(events) != want || c.Tail == nil || len(c.State) == 0 || strings.Contains(string(c.State), "sensitive") || strings.Contains(string(c.State), "private") {
			t.Fatal("incorrect delta or checkpoint", len(events))
		}
	}
	check(1)
	check(0)
	save("UPDATE thread_history_projection_state SET items_revision='changed'")
	check(1)
	save("DELETE FROM thread_history_projection_state")
	check(1)
}
