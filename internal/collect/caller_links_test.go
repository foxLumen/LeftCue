package collect

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const (
	callerTarget = "00000000-0000-0000-0000-000000000001"
	callerOther  = "00000000-0000-0000-0000-000000000002"
	callerStart  = `{"type":"thread.started","thread_id":"` + callerTarget + `"}`
	callerAnti   = `{"conversation_id":"` + callerOther + `","status":"ERROR","finished_reason":"interrupted"}`
)

func callerItem(t *testing.T, command, output, status string, code int) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"type": "commandExecution", "commandActions": []map[string]string{{"command": command}},
		"status": status, "exitCode": code, "aggregatedOutput": output,
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCallerReceipt(t *testing.T) {
	for _, tc := range []struct {
		command, output string
		ok              bool
	}{
		{"codex exec --json task", callerStart, true},
		{"set -o pipefail\ncodex exec --json task | python3 -u -c 'filter'", "thread.started " + callerTarget + "\nturn.completed", true},
		{"set -o pipefail\ncodex exec --json task | jq -c 'filter'", callerStart, true},
		{"codex exec resume --json " + callerTarget, callerStart, false},
		{"codex exec --json --ephemeral task", callerStart, false},
		{"codex exec --json task || echo fallback", callerStart, false},
		{"echo 'codex exec --json task'", callerStart, false},
		{"codex exec --json task", "prefix " + callerStart, false},
		{"codex exec --json task", "thread.started " + callerOther, false},
		{"codex exec --json task", callerStart + "\nthread.started " + callerOther, false},
		{"codex exec --json task", `{"type":"message","thread_id":"` + callerTarget + `"}`, false},
	} {
		if callerReceipt(callerItem(t, tc.command, tc.output, "completed", 0), callerTarget, "Codex") != tc.ok {
			t.Error(tc.command, tc.output)
		}
	}
	for _, cmd := range []string{"agy --continue --output-format json", "agy -r x --output-format json", "agy --conversation=x --output-format json", "cat ./agy --output-format json"} {
		if callerReceipt(callerItem(t, cmd, callerAnti, "completed", 0), callerOther, "Antigravity") {
			t.Error(cmd)
		}
	}
}

func callerFixture(t *testing.T, path, query string, args ...any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverCallerLinks(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".codex")
	history := filepath.Join(root, "thread_history_1.sqlite")
	state := filepath.Join(root, "state_5.sqlite")
	anti := filepath.Join(home, ".gemini", "antigravity-cli", "conversations", callerOther+".db")
	callerFixture(t, state, `CREATE TABLE threads(id TEXT,source TEXT,originator TEXT); INSERT INTO threads VALUES(?,'exec',NULL),('parent','vscode','Codex Desktop')`, callerTarget)
	callerFixture(t, history, `CREATE TABLE thread_turns(thread_id TEXT, turn_id TEXT, rollout_ordinal INTEGER,status TEXT,started_at INTEGER,completed_at INTEGER);
        CREATE TABLE thread_items(thread_id TEXT,turn_id TEXT,item_type TEXT,started_at_ms INTEGER,completed_at_ms INTEGER,item_json TEXT);
        INSERT INTO thread_turns VALUES ('parent','first',1,'completed',3,110),
            (?1,'native',1,'completed',10,20),(?1,'later',2,'completed',90,100)`, callerTarget)
	insert := func(start, end int, cmd, out, status string, code int) {
		callerFixture(t, history, `INSERT INTO thread_items VALUES ('parent','first','commandExecution',?,?,?)`,
			start, end, string(callerItem(t, cmd, out, status, code)))
	}
	insert(9000, 19000, "codex exec --json task", callerStart, "completed", 0)
	insert(80000, 109000, "codex exec --json task", callerStart, "completed", 0)
	insert(9000, 21000, "codex exec --json task", callerStart, "failed", 1)
	insert(9000, 21000, "codex exec --json task", "no ID", "completed", 0)
	insert(9000, 21000, "codex exec --json task", "thread.started "+callerOther, "completed", 0)
	insert(25000, 67000, "set -e\nFOO=1 ~/.local/bin/agy --output-format json -p task || head -c 100 result", callerAnti, "failed", 1)
	callerFixture(t, anti, `CREATE TABLE trajectory_meta(cascade_id TEXT,source INTEGER);
        CREATE TABLE steps(idx INTEGER, step_type INTEGER,metadata BLOB);
        INSERT INTO trajectory_meta VALUES (?,17)`, callerOther)
	step := func(idx, kind int, data []byte) {
		callerFixture(t, anti, "INSERT INTO steps VALUES(?,?,?)", idx, kind, data)
	}
	step(0, 14, antiFixture(1, antiFixture(1, 30), 3, 4))
	verify := func(want ...CallerLink) {
		t.Helper()
		if got := DiscoverCallerLinks(home); !slices.Equal(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
	verify() // A shell timeout or matching time alone cannot establish usage.
	insert(9500, 21800, "codex exec --json task", callerStart, "completed", 0)
	codex := CallerLink{Agent: "Codex", SourceAgent: "Codex CLI", Session: Hash("codex", callerTarget), Caller: "Codex", StartedAt: 10, EndedAt: 20}
	verify(codex)
	step(1, 15, antiFixture(1, antiFixture(1, 32), 9, antiFixture(2, 8, 7, "meter")))
	step(2, 14, antiFixture(1, antiFixture(1, 50), 3, 4))
	step(3, 15, antiFixture(1, antiFixture(1, 51), 9, antiFixture(2, 3, 7, "later")))
	agy := CallerLink{Agent: "Antigravity", SourceAgent: "Antigravity CLI", Session: Hash("antigravity", callerOther), Caller: "Codex", StartedAt: 30, EndedAt: 32}
	before, err := os.ReadFile(history)
	if err != nil {
		t.Fatal(err)
	}
	verify(codex, agy)
	verify(codex, agy)
	after, err := os.ReadFile(history)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("history modified")
	}
	for _, p := range []string{history, state, anti} {
		for _, suffix := range []string{"-wal", "-shm", "-journal"} {
			if _, err := os.Stat(p + suffix); !os.IsNotExist(err) {
				t.Fatal("sidecar created")
			}
		}
	}
	callerFixture(t, state, "UPDATE threads SET originator='codex_work_desktop' WHERE id='parent'")
	workCodex, workAG := codex, agy
	workCodex.Caller, workAG.Caller = "ChatGPT Work", "ChatGPT Work"
	verify(workCodex, workAG)
	for _, origin := range []any{"unknown", "", nil} {
		callerFixture(t, state, "UPDATE threads SET originator=? WHERE id='parent'", origin)
		verify()
	}
	callerFixture(t, state, "UPDATE threads SET originator='codex_cli_rs' WHERE id='parent'")
	verify(codex, agy)
	callerFixture(t, anti, "UPDATE trajectory_meta SET source=1")
	verify(codex)
	callerFixture(t, state, "UPDATE threads SET source='vscode' WHERE id<>'parent'")
	verify()
	callerFixture(t, state, "UPDATE threads SET source='exec' WHERE id<>'parent'")
	callerFixture(t, history, "UPDATE thread_turns SET status='interrupted' WHERE turn_id='native'")
	verify()
	callerFixture(t, history, "UPDATE thread_turns SET status='completed' WHERE turn_id='native'")
	insert(9000, 21000, "codex exec --json task", callerStart, "completed", 0)
	verify() // Ambiguous competing ownership.
}

func TestCallerLinkUnavailable(t *testing.T) {
	if codexParentCaller(nil, "unknown") != "" {
		t.Fatal("missing state")
	}

	home := t.TempDir()
	if len(DiscoverCallerLinks(home)) > 0 {
		t.Fatal("missing profile")
	}
	dir := filepath.Join(home, ".codex")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "thread_history_1.sqlite")
	if err := os.WriteFile(p, []byte("bad database"), 0600); err != nil {
		t.Fatal(err)
	}
	if len(DiscoverCallerLinks(home)) > 0 {
		t.Fatal("broken history")
	}
}
