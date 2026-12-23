package local

import (
	"bytes"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"leftcue/internal/collect"
)

func checkHours(t *testing.T, s *Store, want []Row) {
	t.Helper()
	read := func() {
		t.Helper()
		tx, err := s.reader.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		got, err := readHours(t.Context(), tx)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("hourly mismatch: %v\ngot %+v\nwant %+v", err, got, want)
		}
	}
	read()
	if err := s.rebuildHours(t.Context()); err != nil {
		t.Fatal(err)
	}
	read()
}

func storedRows(t *testing.T, db *sql.DB, table, order string) [][]any {
	t.Helper()
	rows, err := db.Query("SELECT * FROM " + table + " ORDER BY " + order)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var result [][]any
	for rows.Next() {
		row := make([]any, len(cols))
		dest := make([]any, len(row))
		for i := range row {
			dest[i] = &row[i]
		}
		if err := rows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

// Compare the stored projections as well as the dashboard. Totals alone
// miss changes to question ownership, cache coverage and timing samples.
func compareJournal(t *testing.T, s *Store, src collect.Source, path string) {
	t.Helper()
	full := openTest(t)
	src.Incremental = nil
	ctx := t.Context()
	if _, err := full.importFile(ctx, src, path); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"events", "event_cache", "event_timings", "quotas"} {
		if got, want := storedRows(t, s.db, table, "file,id"), storedRows(t, full.db, table, "file,id"); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s %s: got %v want %v", src.Agent, table, got, want)
		}
	}
	want, err := queryRows(ctx, full.reader)
	if err != nil {
		t.Fatal(err)
	}
	checkHours(t, s, want)
	full.Close()
}

func TestIncrementalJSONL(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		src  collect.Source
		body string
	}{
		{collect.Codex(root)[0], `{"type":"session_meta","payload":{"id":"s","cwd":"/private/sensitive/path","model_provider":"openai","originator":"orca_desktop"}}
{"type":"turn_context","payload":{"turn_id":"a","model":"one","effort":"high","fast":false}}
{"type":"event_msg","payload":{"type":"task_started","turn_id":"a","turn_attribution":{"turn_trigger":"composer"}}}
{"timestamp":"2026-06-01T00:00:00Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":45,"cached_input_tokens":0,"output_tokens":12}}}}
{"timestamp":"2026-06-01T00:00:01Z","type":"token_usage_record","payload":{"turn_id":"a","response_id":"ra","usage":{"input_tokens":45,"cached_input_tokens":0,"output_tokens":12}}}
{"timestamp":"2026-06-01T00:00:02Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":45,"cached_input_tokens":0,"output_tokens":12}},"rate_limits":{"plan_type":"plus","primary":{"used_percent":10}}}}
{"type":"event_msg","payload":{"type":"task_complete","turn_id":"a","time_to_first_token_ms":12,"duration_ms":92,"turn_token_usage":{"input_tokens":45,"cached_input_tokens":0,"output_tokens":12}}}
{"type":"event_msg","payload":{"type":"task_started","turn_id":"b"}}
{"timestamp":"2026-06-01T01:01:00Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":65,"cached_input_tokens":7,"output_tokens":15}}}}
{"type":"event_msg","payload":{"type":"task_started","turn_id":"c"}}
{"timestamp":"2026-06-01T01:01:00Z","type":"token_usage_record","payload":{"turn_id":"c","response_id":"ra","usage":{"input_tokens":45,"output_tokens":12}}}`},
		{collect.Pi(root)[0], `{"type":"session","id":"s","cwd":"/private/sensitive/path"}
{"type":"model_change","provider":"google-ai-ultra","modelId":"basic"}
{"type":"message","id":"u","timestamp":"2026-06-01T00:00:00Z","message":{"role":"user","content":"private-message"}}
{"type":"message","id":"a","timestamp":"2026-06-01T00:00:01Z","message":{"role":"assistant","provider":"grok-api","model":"grok-4.3","responseId":"req","usage":{"input":4,"cacheRead":3,"cacheWrite":5,"output":4},"ttft":10,"durationMs":35}}
{"type":"message","id":"q","timestamp":"2026-06-01T02:00:00Z","message":{"role":"user"}}
{"type":"message","id":"b","timestamp":"2026-06-01T02:00:01Z","message":{"role":"assistant","provider":"cursor-agent","model":"cursor","usage":{"totalTokens":12}}}`},
		{collect.DSH(root)[0], `{"type":"session","id":"s","cwd":"/private/sensitive/path"}
{"type":"user/message","time":1780000000000,"data":{"id":"u","source":{"kind":"user"}}}
{"type":"request/header","data":{"header":{"config":{"model":"m","provider":"deepseek-api"}}}}
{"type":"assistant/message","time":1780000001000,"data":{"turn":1,"message":{"id":"a","content":"private-message"},"usage":{"inputTokens":2,"outputTokens":3}}}
{"type":"turn/end","data":{"turn":1,"reason":{"kind":"completed"}}}`},
		{collect.Gemini(root)[0], `{"sessionId":"s"}
{"type":"user","timestamp":"2026-06-01T00:00:01Z","id":"u","content":"private-message"}
{"type":"gemini","timestamp":"2026-06-01T00:00:02Z","id":"a","model":"example","content":"pending"}
{"type":"gemini","timestamp":"2026-06-01T00:00:02Z","id":"a","model":"example","tokens":{"input":5,"cached":0,"output":3}}
{"type":"gemini","id":"a","authType":"gemini-api-key"}
{"type":"gemini","timestamp":"2026-06-01T02:00:02Z","id":"a","model":"updated","tokens":{"input":6,"output":4}}`},
		{collect.GrokAPI(root, root)[0], `{"provider":"xai","agent":"Grok CLI","id":"rsp","request_id":"r","model":"grok-4.3","created_at":1780000000,"usage":{"input_tokens":3,"output_tokens":2}}
{"provider":"xai","agent":"Grok CLI","id":"dup","request_id":"r","model":"grok-4.3","created_at":1780000001,"usage":{"input_tokens":3,"output_tokens":2}}
{"provider":"xai","agent":"Grok CLI","id":"new","model":"grok-4.3","created_at":1780004000,"usage":{"input_tokens":7,"output_tokens":2}}`},
	} {
		t.Run(tc.src.Agent, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "example.jsonl")
			src := tc.src
			resume := src.Incremental
			var consumed int
			src.Incremental = func(p string, r io.Reader, c *collect.Checkpoint, emit func(collect.Event), report func(collect.Quota)) error {
				data, err := io.ReadAll(r)
				if err != nil {
					return err
				}
				consumed = len(data)
				return resume(p, bytes.NewReader(data), c, emit, report)
			}
			var body string
			for i, line := range strings.Split(tc.body, "\n") {
				s, err := Open(dir)
				if err != nil {
					t.Fatal(err)
				}
				body += line + "\n"
				if err = os.WriteFile(path, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
				if changed, err := s.importFile(t.Context(), src, path); !changed || err != nil {
					t.Fatal(i, changed, err)
				}
				if consumed != len(line)+1 {
					t.Fatalf("record %d consumed %d, want %d", i, consumed, len(line)+1)
				}
				compareJournal(t, s, src, path)
				var raw []byte
				if err := s.db.QueryRow("SELECT state FROM journal_progress").Scan(&raw); err != nil || bytes.Contains(raw, []byte("/private/sensitive")) || bytes.Contains(raw, []byte("private-message")) {
					t.Fatal("missing or plaintext checkpoint", err)
				}
				if changed, err := s.importFile(t.Context(), src, path); changed || err != nil {
					t.Fatal("unchanged", changed, err)
				}
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestJournalRecovery(t *testing.T) {
	s := openTest(t)
	src := collect.Pi(t.TempDir())[0]
	path := filepath.Join(t.TempDir(), "test.jsonl")
	const a = `{"type":"message","id":"a","timestamp":"2026-06-01T00:00:00Z","message":{"role":"assistant","usage":{"input":1,"output":5}}}`
	b := strings.Replace(a, `"a"`, `"b"`, 1)
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(body string) {
		t.Helper()
		write(body)
		if _, err := s.importFile(t.Context(), src, path); err != nil {
			t.Fatal(err)
		}
		compareJournal(t, s, src, path)
	}
	check(a)
	check(a + "\r\n" + b[:35])
	check(a + "\r\n" + b + "\n")
	check(b + "\n")
	check(a + "\n" + b + "\n") // longer, but previous prefix changed
	if _, err := s.db.Exec("UPDATE journal_progress SET state=randomblob(32)"); err != nil {
		t.Fatal(err)
	}
	check(a + "\n" + b + "\n{}\n")
	if _, err := s.db.Exec("CREATE TRIGGER fail BEFORE INSERT ON events BEGIN SELECT raise(ABORT,'fail'); END"); err != nil {
		t.Fatal(err)
	}
	body := a + "\n" + b + "\n{}\n" + strings.Replace(a, `"a"`, `"c"`, 1) + "\n"
	write(body)
	if _, err := s.importFile(t.Context(), src, path); err == nil {
		t.Fatal("expected failed transaction")
	}
	if _, err := s.db.Exec("DROP TRIGGER fail"); err != nil {
		t.Fatal(err)
	}
	check(body)
}
