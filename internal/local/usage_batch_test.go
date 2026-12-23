package local

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"leftcue/internal/collect"
)

func TestUsageBatchOrderAndRevisions(t *testing.T) {
	ctx := t.Context()
	at := historyStart().Unix() + 300
	routes := [][2]string{
		{"Codex", "ChatGPT 订阅"}, {"Pi", "OpenAI API"}, {"Pi", "Grok API"},
		{"Gemini CLI", "未识别"}, {"Antigravity", "Google 订阅"}, {"DeepSeek Harness", "DeepSeek API"},
		{"Cursor", "未识别"}, {"ChatGPT Work", "ChatGPT 订阅"}, {"Antigravity CLI", "Gemini API"},
		{"Grok CLI", "Grok API"}, {"Grok Bot", "未识别"}, {"Pi", "DGX 本地"}, {"Pi", "智谱 API"}, {"Pi", "Z.ai"},
	}
	var events []collect.Event
	for i := 0; i < 2*usageBatchSize+3; i++ {
		route := routes[i%len(routes)]
		e := collect.Event{ID: fmt.Sprint(i), At: at + int64(i)*160, Agent: route[0], Provider: route[1],
			Model: "model", Dir: "/example/dir", Session: "s", Input: 100, Cached: 20, Output: 7,
			TTFTms: int64(i % 3), GenerationMS: int64(i % 5), Estimated: i%2 == 0, Replies: 1}
		if i%3 != 0 {
			fast := i%2 == 0
			e.Fast = &fast
		}
		events = append(events, e)
	}
	// Duplicates within and across batches can upgrade cache observations,
	// but must not displace the first event or change its original rowid.
	for _, i := range []int{1, 2 * usageBatchSize} {
		events[i] = events[0]
		events[i].Provider = "未识别"
		events[i].WriteKnown = true
		events[i].CacheWrite = 5
	}
	split := usageBatchSize - 1
	corrections := events[split : split+3]
	var revise []string
	var original []collect.Event
	for i := range corrections {
		e := corrections[i]
		e.ID = fmt.Sprintf("old-%d", i)
		e.At = at + 14400
		e.GenerationMS = 42
		e.Input = 1
		e.Cached = 0
		original = append(original, e)
		revise = append(revise, e.ID)
		corrections[i].ID = e.ID
		corrections[i].Agent, corrections[i].Caller, corrections[i].Bridge = "Pi", "Orca", "cursor-agent"
		corrections[i].Provider = "未识别"
		corrections[i].GenerationMS = 0
		corrections[i].TTFTms = 0
	}
	duplicate := corrections[0]
	duplicate.Output = 123
	events = append(events, duplicate)
	batched, single := openTest(t), openTest(t)
	for _, s := range []*Store{batched, single} {
		tx, err := s.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err = insertEvents(ctx, tx, "source", original); err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if err = s.rebuildHours(ctx); err != nil {
			t.Fatal(err)
		}
		tx, changes, err := s.beginUsage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if s == batched {
			if err := applyJournal(ctx, tx, "source", false, false, events, nil, revise); err != nil {
				t.Fatal(err)
			}
		} else {
			for i, e := range events {
				var update []string
				if i >= split && i < split+len(revise) {
					update = []string{e.ID}
				}
				if err := applyJournal(ctx, tx, "source", false, false, []collect.Event{e}, nil, update); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err = commitUsage(ctx, tx, changes); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"events", "event_cache", "event_timings"} {
		if !reflect.DeepEqual(storedRows(t, batched.db, table, "rowid"), storedRows(t, single.db, table, "rowid")) {
			t.Fatalf("%s rows differ from ordered single writes", table)
		}
	}
	var n int
	if err := batched.db.QueryRow("SELECT count(*) FROM events WHERE id LIKE 'old-%' AND rowid<=3 AND output=7 AND agent='Pi' AND caller='Orca' AND bridge='cursor-agent'").Scan(&n); err != nil || n != 3 {
		t.Fatal("lost revision or rowid", n, err)
	}
	if err := batched.db.QueryRow("SELECT count(*) FROM event_timings WHERE id LIKE 'old-%'").Scan(&n); err != nil || n != 0 {
		t.Fatal("stale timings", n, err)
	}
	if err := batched.db.QueryRow("SELECT count(*) FROM event_cache WHERE (id LIKE 'old-%' AND source_input=100) OR (id='0' AND cache_write=5)").Scan(&n); err != nil || n != 4 {
		t.Fatal("stale or missing cache", n, err)
	}
	want, err := queryRows(ctx, single.reader)
	if err != nil {
		t.Fatal(err)
	}
	checkHours(t, batched, want)
}

func TestUsageBatchRollback(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "export.csv")
	src := collect.Source{Agent: "Cursor", Parse: collect.ParseCursorCSV}
	data := "Date,Model,Input Tokens,Output Tokens,Request ID\n2026-05-01T00:23:11Z,a,6,4,start\n"
	save := func() {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	save()
	if _, err := s.importFile(ctx, src, path); err != nil {
		t.Fatal(err)
	}
	if err := s.rebuildHours(ctx); err != nil {
		t.Fatal(err)
	}
	snapshot := func() map[string][][]any {
		result := map[string][][]any{}
		for _, table := range []string{"events", "event_cache", "event_timings", "files", "journal_progress", "usage_revision", "hourly_dirty", "hourly_rows"} {
			result[table] = storedRows(t, s.db, table, "rowid")
		}
		return result
	}
	before := snapshot()
	for i := 0; i < 2*usageBatchSize; i++ {
		data += fmt.Sprintf("2026-05-02T00:00:00Z,b,7,4,%d\n", i)
	}
	data += "2026-05-02T00:00:00Z,c,999,4,last\n"
	save()
	if _, err := s.db.Exec("CREATE TRIGGER reject BEFORE INSERT ON event_cache WHEN NEW.source_input=999 BEGIN SELECT RAISE(ABORT,'late batch'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.importFile(ctx, src, path); err == nil || !strings.Contains(err.Error(), "late batch") {
		t.Fatal("missing injected error", err)
	}
	if !reflect.DeepEqual(before, snapshot()) {
		t.Fatal("partial data or progress after failed batch")
	}
	if _, err := s.db.Exec("DROP TRIGGER reject"); err != nil {
		t.Fatal(err)
	}
	if changed, err := s.importFile(ctx, src, path); err != nil || !changed {
		t.Fatal("retry", changed, err)
	}
	compareJournal(t, s, src, path)
}

func TestGrokBatchOverlap(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	at := historyStart().Unix() + 100
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = insertEvents(ctx, tx, "shard", []collect.Event{{ID: "0", Agent: "Cursor", At: at, Model: "grok", Provider: "未识别", Input: 10, Cached: 6, Output: 2}}); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err = s.rebuildHours(ctx); err != nil {
		t.Fatal(err)
	}
	rows := map[string]grokRow{}
	for i := 0; i < usageBatchSize*2+3; i++ {
		rows[fmt.Sprint(i)] = grokRow{agent: "Cursor", model: "grok", at: at, input: 10, cached: 6, output: 2, readKnown: true, writeKnown: true, write: 1, plainKnown: true, plain: 3}
	}
	for _, want := range []int{len(rows) - 1, 0} {
		if n, err := s.saveGrok(ctx, rows, "csv", "first"); err != nil || n != want {
			t.Fatal(n, want, err)
		}
	}
	var n int
	if err = s.db.QueryRow("SELECT count(*) FROM measured_events WHERE cache_write=1 AND plain_input=3").Scan(&n); err != nil || n != len(rows) {
		t.Fatal("receipt enrichment", n, err)
	}
	bad := rows["0"]
	bad.write = 0
	rows["0"] = bad
	rows["new"] = rows["1"]
	if _, err = s.saveGrok(ctx, rows, "csv", "second"); !errors.Is(err, errReceiptConflict) {
		t.Fatal("expected conflict", err)
	}
	if err = s.db.QueryRow("SELECT count(*) FROM events").Scan(&n); err != nil || n != len(rows)-1 {
		t.Fatal("duplicate or partial write", n, err)
	}
	var stamp string
	if err = s.db.QueryRow("SELECT stamp FROM files WHERE file='csv'").Scan(&stamp); err != nil || stamp != "first" {
		t.Fatal("invalid stamp", stamp, err)
	}
	want, err := queryRows(ctx, s.reader)
	if err != nil {
		t.Fatal(err)
	}
	checkHours(t, s, want)
}
