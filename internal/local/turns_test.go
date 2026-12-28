package local

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"leftcue/internal/collect"
)

func TestTurnProjection(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	at := historyStart().Unix() + 1
	const id = "private,session"
	q := collect.Event{ID: "prompt", Agent: "Pi", Session: id, Provider: "OpenAI API", Model: "gpt-6.3-astra", At: at, Users: 1, TTFTms: 72}
	usage := q
	usage.ID, usage.Users, usage.Input, usage.Output, usage.TTFTms, usage.GenerationMS = "reply", 0, 80, 20, 4, 25
	other := q
	other.ID, other.Session = "prompt-two", "second"
	next := q
	next.ID, next.At, next.Model, next.Provider = "prompt-next", at+3600, "other", "Grok API"
	unknown := collect.Event{ID: "bill", Agent: "Cursor", Model: "other", At: at + 7200, Input: 10}
	missing := q
	missing.ID, missing.At, missing.Session = "missing", at+10800, ""
	zero := usage
	zero.ID, zero.At = "known-zero", at+14400
	summary := collect.Event{ID: "work-summary", Agent: "ChatGPT Work", At: at + 18000, Unsplit: 123, Session: "work"}
	insert := func(file string, events ...collect.Event) []Row {
		t.Helper()
		tx, n, err := s.beginUsage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err = insertEvents(ctx, tx, file, events); err != nil {
			t.Fatal(err)
		}
		if err = commitUsage(ctx, tx, n); err != nil {
			t.Fatal(err)
		}
		rows, err := queryRows(ctx, s.reader)
		if err != nil {
			t.Fatal(err)
		}
		checkHours(t, s, rows)
		return rows
	}
	rows := insert("primary", q, usage, other, next, unknown, missing, zero, summary)
	check := func(rows []Row) {
		t.Helper()
		if len(rows) != 6 {
			t.Fatal(rows)
		}
		a, b, bill, noSession, empty, work := rows[0], rows[1], rows[2], rows[3], rows[4], rows[5]
		if a.Questions != 2 || a.TurnsKnown != 3 || a.TurnsUnknown != 0 || a.Total != 100 || a.Calls != 1 || a.TTFTSamples != 1 || a.TTFTms != 4 || a.TPSSamples != 1 || a.PricedUSD != 1 {
			t.Fatalf("metering changed: %+v", a)
		}
		if keys := strings.Split(a.SessionKeys, ","); len(keys) != 2 || keys[0] == keys[1] || (keys[0] != b.SessionKeys && keys[1] != b.SessionKeys) {
			t.Fatal(a.SessionKeys, b.SessionKeys)
		}
		if b.Questions != 1 || b.TurnsKnown != 1 || b.Calls != 0 || b.TTFTSamples != 0 || b.PricedUSD != 0 || b.Total != 0 {
			t.Fatalf("detached prompt: %+v", b)
		}
		if bill.TurnsKnown != 0 || bill.TurnsUnknown != 1 || work.TurnsUnknown != 1 || empty.TurnsKnown != 1 || empty.Questions != 0 || empty.SessionKeys != "" {
			t.Fatal(bill, work, empty)
		}
		if noSession.Questions != 1 || noSession.MissingSession != 1 || noSession.SessionKeys != "" {
			t.Fatal(noSession)
		}
		raw, _ := json.Marshal(rows)
		if strings.Contains(string(raw), id) || strings.Contains(string(raw), "second") {
			t.Fatal("raw session on wire")
		}
	}
	check(rows)
	check(insert("copy", q, usage, other, next))
	key := rows[1].SessionKeys
	extra := next
	extra.ID = "last"
	rows = insert("new", extra)
	if rows[1].Questions != 2 || rows[1].SessionKeys != key || strings.Contains(rows[1].SessionKeys, ",") {
		t.Fatal(rows[1])
	}
}

func TestTurnRoutingAcrossHour(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "test.jsonl")
	src := collect.Pi(t.TempDir())[0]
	const question = `{"type":"session","id":"s"}
{"type":"message","id":"u","timestamp":"2026-06-01T00:59:59Z","message":{"role":"user"}}
`
	const response = `{"type":"message","id":"r","timestamp":"2026-06-01T02:00:02Z","message":{"role":"assistant","provider":"grok-api","model":"grok-4.3","usage":{"input":123}}}
`
	for _, body := range []string{question, question + response} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.importFile(ctx, src, path); err != nil {
			t.Fatal(err)
		}
		compareJournal(t, s, src, path)
		rows, err := queryRows(ctx, s.reader)
		if err != nil || len(rows) == 0 || rows[0].Calls != 0 || rows[0].Questions != 1 {
			t.Fatal(err, rows)
		}
		if body != question && (len(rows) != 2 || rows[0].Model != "grok-4.3" || rows[0].Provider != "Grok API" || rows[1].Questions != 0 || rows[1].Calls != 1) {
			t.Fatal(rows)
		}
	}
}

func TestTurnUpgradeKeepsTokenRow(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	src := collect.Codex(t.TempDir())[0]
	file := filepath.Join(t.TempDir(), "session.jsonl")
	body := `{"type":"session_meta","payload":{"id":"s","model_provider":"openai-api"}}
{"timestamp":"2026-04-01T00:00:00Z","type":"event_msg","payload":{"type":"task_started","turn_id":"first","turn_attribution":{"turn_trigger":"automation"}}}
{"timestamp":"2026-04-01T00:00:01Z","type":"event_msg","payload":{"type":"user_message","turn_id":"first"}}
{"timestamp":"2026-04-01T00:00:02Z","type":"token_usage_record","payload":{"turn_id":"first","response_id":"a","usage":{"input_tokens":3}}}
{"timestamp":"2026-04-01T00:02:00Z","type":"event_msg","payload":{"type":"task_started","turn_id":"second","turn_attribution":{"turn_trigger":"composer"}}}
`
	importJournal := func() {
		t.Helper()
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.importFile(ctx, src, file); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	importJournal()
	if _, err := s.db.Exec(`DELETE FROM events WHERE input=0;
	 UPDATE events SET rowid=901,users=1;
	 UPDATE files SET stamp=replace(stamp,':turns-v1','')`); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.importFile(ctx, src, file); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, err := s.importFile(ctx, src, file); err != nil || ok {
		t.Fatal(ok, err)
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM events WHERE rowid=901 AND users=0 AND input=3").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	check := func(tokens int64) {
		t.Helper()
		compareJournal(t, s, src, file)
		rows, err := queryRows(ctx, s.reader)
		if err != nil || len(rows) != 1 || rows[0].Questions != 1 || rows[0].Total != tokens {
			t.Fatal(rows, err)
		}
	}
	check(3)
	body += `{"timestamp":"2026-04-01T00:02:01Z","type":"token_usage_record","payload":{"turn_id":"second","response_id":"b","usage":{"input_tokens":4}}}
`
	importJournal()
	check(7)
}

const turnStarted = `{"type":"session_meta","payload":{"id":"s","model_provider":"openai-api","cwd":"/projects/sample"}}
{"timestamp":"2026-04-01T00:00:00Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t","turn_attribution":{"turn_trigger":"composer"}}}
`
const turnMeter = `{"timestamp":"2026-04-01T00:00:02Z","type":"token_usage_record","payload":{"thread_id":"s","turn_id":"t","response_id":"r","model":"m","usage":{"input_tokens":5}}}
`

func TestTurnCopies(t *testing.T) {
	for _, order := range []string{"pending-first", "meter-first", "append"} {
		t.Run(order, func(t *testing.T) {
			s := openTest(t)
			dir := t.TempDir()
			src := collect.Codex(dir)[0]
			importFile := func(file, text string, calls int64) {
				t.Helper()
				path := filepath.Join(dir, file+".jsonl")
				if err := os.WriteFile(path, []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := s.importFile(t.Context(), src, path); err != nil {
					t.Fatal(err)
				}
				rows, err := queryRows(t.Context(), s.reader)
				if err != nil {
					t.Fatal(err)
				}
				checkHours(t, s, rows)
				if len(rows) != 1 || rows[0].Questions != 1 || rows[0].Calls != calls || rows[0].Total != 5*calls || (calls > 0 && rows[0].Model != "m") {
					t.Fatal(rows)
				}
			}
			if order == "meter-first" {
				importFile("full", turnStarted+turnMeter, 1)
				importFile("pending", turnStarted, 1)
			} else {
				importFile("pending", turnStarted, 0)
				if order == "append" {
					importFile("full", turnStarted, 0)
				}
				importFile("full", turnStarted+turnMeter, 1)
			}
		})
	}
}

func TestTurnArchivedLegacyCopy(t *testing.T) {
	for _, trigger := range []string{"composer", "automation"} {
		t.Run(trigger, func(t *testing.T) {
			s := openTest(t)
			ctx := t.Context()
			dir := t.TempDir()
			src := collect.Codex(dir)[0]
			body := strings.Replace(turnStarted, "composer", trigger, 1) + strings.Replace(turnMeter, "T00", "T02", 1)
			save := func(name string) {
				file := filepath.Join(dir, name+".jsonl")
				if err := os.WriteFile(file, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := s.importFile(ctx, src, file); err != nil {
					t.Fatal(err)
				}
			}
			save("old")
			if _, err := s.db.Exec(`DELETE FROM events WHERE input=0;
			UPDATE events SET rowid=902,users=1,replies=1;
			UPDATE files SET stamp=replace(stamp,':turns-v1','')`); err != nil {
				t.Fatal(err)
			}
			if err := s.rebuildHours(ctx); err != nil {
				t.Fatal(err)
			}
			save("archive")
			var n int
			if err := s.db.QueryRow("SELECT count(*) FROM events WHERE rowid=902 AND users=0 AND replies=0 AND input=5 AND dir='sample'").Scan(&n); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			rows, err := queryRows(ctx, s.reader)
			if err != nil {
				t.Fatal(err)
			}
			checkHours(t, s, rows)
			var questions, calls int64
			for _, r := range rows {
				questions += r.Questions
				calls += r.Calls
			}
			if calls != 1 || trigger == "composer" && questions != 1 || trigger == "automation" && questions != 0 {
				t.Fatal(rows)
			}
		})
	}
}

func TestTurnUpgradeAndWorkspaceChange(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	dir := t.TempDir()
	file := filepath.Join(dir, "example.jsonl")
	src := collect.Codex(dir)[0]
	stamp := "before"
	src.WorkspaceStamp = func(string) string { return stamp }
	src.Workspace = func(e collect.Event) string {
		if stamp == "after" {
			return ""
		}
		return e.Dir
	}
	if err := os.WriteFile(file, []byte(turnStarted+turnMeter), 0600); err != nil {
		t.Fatal(err)
	}
	load := func() {
		if ok, err := s.importFile(ctx, src, file); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	load()
	if _, err := s.db.Exec(`DELETE FROM events WHERE input=0;
	UPDATE events SET rowid=903,users=1;
	UPDATE files SET stamp=replace(stamp,':turns-v1','')`); err != nil {
		t.Fatal(err)
	}
	stamp = "after"
	load()
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM events WHERE rowid=903 AND dir_id=? AND input=5", collect.Hash("")).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	rows, err := s.Rows(ctx)
	if err != nil || len(rows) != 1 || rows[0].Questions != 1 || rows[0].Calls != 1 || rows[0].Dir != defaultDir {
		t.Fatal(rows, err)
	}
}
