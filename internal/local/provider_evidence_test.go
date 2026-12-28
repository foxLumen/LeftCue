package local

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"leftcue/internal/collect"
)

func TestUpgradeMissingProviderOnly(t *testing.T) {
	for _, agent := range []string{"Codex", "Gemini CLI"} {
		t.Run(agent, func(t *testing.T) {
			s := openTest(t)
			ctx := t.Context()
			f := filepath.Join(t.TempDir(), "session.jsonl")
			if err := os.WriteFile(f, []byte("x"), 0600); err != nil {
				t.Fatal(err)
			}
			old := true
			reads := 0
			src := collect.Source{Agent: agent, Workspace: func(e collect.Event) string { return e.Dir },
				Parse: func(_ string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
					reads++
					for _, id := range []string{"matched", "explicit", "missing", "changed"} {
						e := collect.Event{ID: id, Session: "s", At: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC).Unix(), Dir: "/a", Input: 3, Output: 2, Provider: "未识别"}
						if old && id == "explicit" {
							e.Provider = "other"
						}
						if !old {
							e.Dir = ""
						}
						if !old && id != "missing" {
							e.Provider = "ChatGPT 订阅"
							if agent == "Gemini CLI" {
								e.Provider = "Gemini API"
							}
							if id == "changed" {
								e.Output = 4
							}
						}
						emit(e)
					}
					return nil
				}}
			if ok, err := s.importFile(ctx, src, f); err != nil || !ok {
				t.Fatal(ok, err)
			}
			key := collect.Hash(agent, f)
			if _, err := s.db.Exec("UPDATE files SET stamp=replace(stamp,':provider-v1','') WHERE file=?", key); err != nil {
				t.Fatal(err)
			}
			var first int64
			if err := s.db.QueryRow("SELECT rowid FROM events WHERE id='matched'").Scan(&first); err != nil {
				t.Fatal(err)
			}
			old = false
			if ok, err := s.importFile(ctx, src, f); err != nil || !ok {
				t.Fatal("legacy upgrade", ok, err)
			}
			if ok, err := s.importFile(ctx, src, f); err != nil || ok || reads != 2 {
				t.Fatal("unexpected replay", ok, err, reads)
			}
			var n int
			if err := s.db.QueryRow(`SELECT count(*) FROM events WHERE input=3 AND output=2 AND dir='a' AND
     ((id='matched' AND rowid=? AND provider=?) OR (id='explicit' AND provider='other') OR (id IN ('missing','changed') AND provider='未识别'))`, first, map[string]string{"Codex": "ChatGPT 订阅", "Gemini CLI": "Gemini API"}[agent]).Scan(&n); err != nil || n != 4 {
				t.Fatal("incorrect provider or counter", n, err)
			}
		})
	}
}

func TestConfirmGeminiAPI(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	at := time.Now().Unix() - 5
	target := collect.Hash("target")
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{target, "other", "known", "wrong-client"} {
		e := collect.Event{ID: id, At: at, Session: "same", Agent: "Gemini CLI", Provider: "未识别", Input: 4, Output: 2}
		if id == "known" {
			e.Provider = "Google 订阅"
		}
		if id == "wrong-client" {
			e.Agent = "Codex"
		}
		if err := insertEvents(ctx, tx, "file", []collect.Event{e}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	check := func(want int64) {
		t.Helper()
		r, err := s.usage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var total, api int64
		for _, row := range r.rows {
			total += row.Total
			if row.Provider == "Gemini API" {
				api += row.Total
			}
		}
		if total != 24 || api != want {
			t.Fatal(total, api, want)
		}
	}
	check(0)
	for _, bad := range []string{"wrong-client", "known", "unknown"} {
		if err := s.ConfirmGeminiAPI(ctx, []string{target, bad}); err == nil {
			t.Fatal("invalid target accepted", bad)
		}
		check(0)
	}
	if err := s.ConfirmGeminiAPI(ctx, []string{target}); err != nil {
		t.Fatal(err)
	}
	check(6)
	if !s.activeSources(time.Now())["gemini"] {
		t.Fatal("activity ignored confirmation")
	}
	before := s.rollup.Load()
	if err := s.ConfirmGeminiAPI(ctx, []string{target}); err != nil {
		t.Fatal(err)
	}
	check(6)
	if s.rollup.Load() != before {
		t.Fatal("idempotent confirmation advanced revision")
	}
	for _, q := range []string{"input=5,output=1", "input=4,output=2,session='different'", "session='same',ts=ts+1", "ts=ts-1,provider='Google 订阅'"} {
		tx, n, err := s.beginUsage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec("UPDATE events SET "+q+" WHERE id=?", target); err != nil {
			t.Fatal(err)
		}
		if err := commitUsage(ctx, tx, n); err != nil {
			t.Fatal(err)
		}
		check(0)
	}
}

func TestGeminiConfirmationCannotOverrideNewMarkerOrDisagreement(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []string{"marked", "duplicate", "explicit"} {
		t.Run(kind, func(t *testing.T) {
			s := openTest(t)
			src := collect.Source{Agent: "Gemini CLI", Parse: collect.Gemini(t.TempDir())[0].Parse}
			dir := t.TempDir()
			put := func(name, billing string, input string) {
				t.Helper()
				p := filepath.Join(dir, name)
				body := `{"sessionId":"s"}
{"type":"gemini","id":"m","timestamp":"2026-05-01T00:00:04Z","model":"example",` + billing + `"tokens":{"input":` + input + `,"output":2}}`
				if err := os.WriteFile(p, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
				if ok, err := s.importFile(ctx, src, p); !ok || err != nil {
					t.Fatal(ok, err)
				}
			}
			put("a", "", "4")
			id := collect.Hash("gemini", "gemini", "m")
			if err := s.ConfirmGeminiAPI(ctx, []string{id}); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "marked":
				put("a", `"authType":"vertex-ai",`, "4")
			case "duplicate":
				put("b", "", "99")
			case "explicit":
				put("b", `"provider":"google-ai-ultra",`, "4")
			}
			if err := s.ConfirmGeminiAPI(ctx, []string{id}); err == nil {
				t.Fatal("accepted a conflicting observation")
			}
			rows, err := s.Rows(ctx)
			if err != nil || len(rows) != 1 || rows[0].Total != 6 || rows[0].Provider == "Gemini API" {
				t.Fatal(rows, err)
			}
		})
	}
}

func TestUnresolvedEventsIndexUpgrade(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a pre-index database with known, empty and unclassified receipts.
	if _, err = s.db.Exec(`DROP INDEX unresolved_events;
		INSERT INTO events(file,id,ts,agent,provider,model,dir,dir_id,input,cached,output,unsplit,session,effort,users,replies)
		VALUES ('known','a',1,'Codex','ChatGPT 订阅','m','','',5,0,0,0,'','',0,0),
		       ('empty','b',2,'Codex','未识别','m','','',0,0,0,0,'','',0,0),
		       ('unknown','c',3,'Gemini CLI','未识别','m','','',0,0,0,7,'','',0,0);
		UPDATE usage_revision SET revision=11`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for key, want := range map[string]bool{"known": false, "empty": false, "unknown": true} {
		var got bool
		if err := s.db.QueryRow(needsProviderUpgrade, key).Scan(&got); err != nil || got != want {
			t.Fatal(key, got, err)
		}
	}
	var revision int
	if err := s.db.QueryRow("SELECT revision FROM usage_revision").Scan(&revision); err != nil || revision != 11 {
		t.Fatal("index creation changed usage", revision, err)
	}
	plan, err := s.db.Query("EXPLAIN QUERY PLAN "+needsProviderUpgrade, "unknown")
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Close()
	found := false
	for plan.Next() {
		var id, parent, aux int
		var detail string
		if err := plan.Scan(&id, &parent, &aux, &detail); err != nil {
			t.Fatal(err)
		}
		found = found || strings.Contains(detail, "unresolved_events")
	}
	if err := plan.Err(); err != nil || !found {
		t.Fatal("provider check did not use the partial index", err)
	}
}

func TestConfirmedGeminiQuestionFollowsOnlyItsReceipt(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	src := collect.Gemini(t.TempDir())[0]
	dir := t.TempDir()
	const journal = `{"sessionId":"same"}
{"type":"user","id":"first","timestamp":"2026-05-01T00:00:01Z","content":"synthetic"}
{"type":"gemini","id":"one","timestamp":"2026-05-01T02:00:01Z","model":"example","tokens":{"input":4,"output":2}}
{"type":"user","id":"second","timestamp":"2026-05-01T04:00:01Z","content":"synthetic"}
{"type":"gemini","id":"two","timestamp":"2026-05-01T04:00:02Z","model":"example","tokens":{"input":4,"output":2}}
`
	put := func(name, body string) {
		t.Helper()
		path := filepath.Join(dir, name+".jsonl")
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.importFile(ctx, src, path); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	check := func(wantAPI int64) {
		t.Helper()
		rows, err := queryRows(ctx, s.reader)
		if err != nil {
			t.Fatal(err)
		}
		var api, total, questions, allQuestions, sessions int64
		for _, r := range rows {
			total += r.Total
			allQuestions += r.Questions
			if r.Provider == "Gemini API" {
				api += r.Total
				questions += r.Questions
				if r.SessionKeys != "" {
					sessions++
				}
			}
		}
		if total != 12 || allQuestions != 2 || api != 6*wantAPI || questions != wantAPI || sessions != wantAPI {
			t.Fatalf("API tokens %d, questions %d, sessions %d, all tokens %d, all questions %d", api, questions, sessions, total, allQuestions)
		}
		checkHours(t, s, rows)
	}
	put("a", journal)
	check(0)
	id := collect.Hash("gemini", "gemini", "one")
	if err := s.ConfirmGeminiAPI(ctx, []string{id}); err != nil {
		t.Fatal(err)
	}
	check(1)
	// Simulate a database with a confirmation made before prompt links
	// were recorded. Re-read only once and preserve stable event rowids.
	var before, after int64
	if err := s.db.QueryRow("SELECT rowid FROM events WHERE id=?", id).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("DELETE FROM gemini_questions; UPDATE files SET stamp=replace(stamp,':turns-v1','')"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, false} {
		if ok, err := s.importFile(ctx, src, filepath.Join(dir, "a.jsonl")); err != nil || ok != want {
			t.Fatal("unexpected replay", ok, err)
		}
	}
	if err := s.db.QueryRow("SELECT rowid FROM events WHERE id=?", id).Scan(&after); err != nil || before != after {
		t.Fatal(before, after, err)
	}
	check(1)
	// A conflicting receipt in another file must also invalidate the
	// question's earlier hour. Removing the conflict restores the link.
	put("b", `{"sessionId":"same"}
{"type":"gemini","id":"one","timestamp":"2026-05-01T02:00:01Z","model":"example","tokens":{"input":9,"output":2}}
`)
	check(0)
	put("b", `{"sessionId":"same"}`)
	check(1)
	put("a", journal+`{"type":"gemini","id":"one","authType":"vertex-ai"}
`)
	check(0)
}
