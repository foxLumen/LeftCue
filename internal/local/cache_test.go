package local

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"leftcue/internal/collect"
)

func TestCacheCoverageAfterDedup(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	events := []collect.Event{
		{ID: "a", Input: 110, Cached: 80, ToolInput: 10, Output: 5, Reasoning: 2, RawTotal: 115, ReadKnown: true, WriteKnown: true, CacheWrite: 5},
		{ID: "b", Input: 900, ReadKnown: true, Cached: 0},
		{ID: "c", Input: 8000, PlainKnown: true, PlainInput: 7950, WriteKnown: true, CacheWrite: 50},
		{ID: "d", Unsplit: 123},
		{ID: "e", Input: 10, ReadKnown: true, WriteKnown: true},
	}
	for i := range events {
		events[i].At = historyStart().Unix() + int64(i)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = insertEvents(ctx, tx, "journal", events); err != nil {
		t.Fatal(err)
	}
	if err = insertEvents(ctx, tx, "copy", events); err != nil {
		t.Fatal(err)
	}
	// A fork with a reused ID and incompatible input must not supply details.
	if err = insertEvents(ctx, tx, "fork", []collect.Event{{ID: "b", Input: 901, ReadKnown: true, WriteKnown: true, CacheWrite: 77}}); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Rows(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatal(err, rows)
	}
	r := rows[0]
	if r.Calls != 5 || r.Input != 9020 || r.Total != 9148 || r.Cached != 80 || r.CacheInput != 1010 || r.CacheReadCalls != 3 ||
		r.ToolInput != 10 || r.CacheWrite != 55 || r.CacheWriteCalls != 3 || r.PlainInput != 7975 || r.PlainCalls != 3 || r.SplitCalls != 2 {
		t.Fatal(r)
	}
	var raw, thinking int
	if err = s.db.QueryRow("SELECT raw_total,reasoning FROM measured_events WHERE id='a'").Scan(&raw, &thinking); err != nil || raw != 115 || thinking != 2 {
		t.Fatal(err, raw, thinking)
	}
	// A historical file may have been moved. Preserve totals and known nonzero
	// reads, but do not manufacture zeros for its missing counters.
	if _, err = s.db.Exec("DELETE FROM event_cache"); err != nil {
		t.Fatal(err)
	}
	old, err := s.Rows(ctx)
	if err != nil || len(old) != 1 || old[0].Total != r.Total || old[0].CacheReadCalls != 1 || old[0].CacheWriteCalls != 0 || old[0].PlainCalls != 0 {
		t.Fatal(err, old)
	}
}

func TestCompleteCacheSplitNeedsOrdinaryInput(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	// A receipt may explicitly report both cache counters and omit
	// prompt-text-tokens. It contributes to hit rate, but not full coverage.
	body := `cache-only,` + grokTestTime + `,cursor,"{""cached-prompt-text-tokens"":80,""cache-write-text-tokens"":20,""completion-text-tokens"":7}",grok-4.6,` + "\n"
	postGrok(t, s, grokTestOrigin, body, 200, 1, 1)
	postGrok(t, s, grokTestOrigin, body, 200, 1, 0)
	rows, err := s.Rows(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatal(err, rows)
	}
	r := rows[0]
	if r.SplitCalls != 0 || r.PlainCalls != 0 || r.CacheReadCalls != 1 || r.CacheWriteCalls != 1 ||
		r.CacheInput != 100 || r.Cached != 80 || r.CacheWrite != 20 || r.Total != 107 {
		t.Fatal(r)
	}
}

func TestGrokEnrichesLegacyReceiptWithoutNewTokens(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	// A legacy fragment represented absent reads as zero.
	id := fmt.Sprintf("%x", sha256.Sum256([]byte("grok-usage:receipt")))
	at, _ := time.Parse(time.RFC3339, grokTestTime)
	legacy := collect.Event{ID: collect.Hash("cursor-request", id), Agent: "Cursor", Provider: "未识别", Model: "grok-4.6", Input: 100, ReadKnown: true, Output: 7, At: at.Unix()}
	if added, err := s.appendCursor(ctx, []collect.Event{legacy}); err != nil || added != 1 {
		t.Fatal(added, err)
	}
	body := `receipt,` + grokTestTime + `,cursor,"{""prompt-text-tokens"":60,""cache-write-text-tokens"":40,""completion-text-tokens"":7}",grok-4.6,` + "\n"
	postGrok(t, s, grokTestOrigin, grokTestRow("receipt", "cursor", 101, 0, 7)+grokTestRow("rollback", "cursor", 5, 0, 0), 409, 0, 0)
	postGrok(t, s, grokTestOrigin, "receipt,2026-06-01T02:10:00Z,cursor,\"{\"\"prompt-text-tokens\"\":100,\"\"completion-text-tokens\"\":7}\",grok-4.6,\n", 409, 0, 0)
	for i := 0; i < 2; i++ {
		postGrok(t, s, grokTestOrigin, body, 200, 1, 0)
		rows, err := s.Rows(ctx)
		if err != nil || len(rows) != 1 {
			t.Fatal(err, rows)
		}
		r := rows[0]
		if r.Calls != 1 || r.Total != 107 || r.CacheInput != 0 || r.CacheReadCalls != 0 || r.PlainInput != 60 || r.CacheWrite != 40 || r.CacheWriteCalls != 1 {
			t.Fatal(r)
		}
		var count int
		if err = s.db.QueryRow("SELECT COUNT(*) FROM events").Scan(&count); err != nil || count != 1 {
			t.Fatal(err, count)
		}
	}
}

func TestBrowserReceiptSurvivesLegacyShardReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "part.csv")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	update := func(id string) {
		t.Helper()
		row := fmt.Sprintf("Date,Model,Input Tokens,Cache Read,Output Tokens,Request ID\n%s,grok-4.6,18,6,3,%x\n", grokTestTime, sha256.Sum256([]byte("grok-usage:"+id)))
		if id == "new" {
			row += "\n"
		}
		if err := os.WriteFile(path, []byte(row), 0600); err != nil {
			t.Fatal(err)
		}
		changed, err := s.importFile(context.Background(), collect.Source{Agent: "Cursor", Parse: collect.ParseCursorCSV}, path)
		if !changed || err != nil {
			t.Fatal(err)
		}
	}
	update("old")
	postGrok(t, s, grokTestOrigin, grokTestRow("old", "cursor", 12, 6, 3), 200, 1, 0)
	update("new")
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.Rows(context.Background())
	if err != nil || len(rows) != 1 || rows[0].Total != 42 || rows[0].Calls != 2 || rows[0].PlainCalls != 1 || rows[0].CacheReadCalls != 2 {
		t.Fatal(err, rows)
	}
}
