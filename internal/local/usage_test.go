package local

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"leftcue/internal/collect"
)

func TestStateReusesOnlyUsage(t *testing.T) {
	s := openTest(t)
	h := s.Handler(grokTestHost, fstest.MapFS{}, func() bool {
		t.Fatal("reading the dashboard started a file scan")
		return false
	})
	type response struct {
		Rows        []Row
		Catalog     []collect.ModelSpec
		Quotas      []collect.Quota
		Preferences Preferences
		Status      Status
		CacheOnly   *bool
	}
	get := func(path string) response {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", grokTestOrigin+path, nil))
		var data response
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil {
			t.Fatal(w.Code, w.Body)
		}
		return data
	}
	if data := get("/api/quotas"); data.CacheOnly == nil || *data.CacheOnly || s.rollup.Load() != nil {
		t.Fatal("opening the account page should not aggregate usage")
	}
	path := filepath.Join(t.TempDir(), "usage.csv")
	scan := func(body string) {
		t.Helper()
		if body != "" {
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if !s.begin() {
			t.Fatal("could not start scan")
		}
		s.scan(t.Context(), []collect.Source{{Agent: "Cursor", Files: []string{path}, Parse: collect.ParseCursorCSV}})
	}
	const header = "Date,Model,Input Tokens,Output Tokens,Request ID\n"
	scan(header + grokTestTime + ",sample,4,3,example\n")
	if got := get("/api/state"); len(got.Rows) != 1 || got.Rows[0].Total != 7 || got.Status.Sources[0].Updated != 1 {
		t.Fatal(got)
	}
	first := s.rollup.Load()
	scan("") // unchanged input, but new status
	s.SetCatalog([]collect.ModelSpec{{ID: "new"}})
	if _, err := s.db.Exec(`UPDATE preferences SET revision=2;
		INSERT INTO quotas VALUES('log','codex',1,'{"id":"codex","provider":"ChatGPT","at":1}')`); err != nil {
		t.Fatal(err)
	}
	got := get("/api/state")
	if first == nil || first != s.rollup.Load() || got.Status.Sources[0].Updated != 0 ||
		len(got.Quotas) != 1 || got.Preferences.Revision != 2 || len(got.Catalog) != 1 || got.Catalog[0].ID != "new" {
		t.Fatal("stale account, status or catalog, or unnecessary recomputation", got)
	}
	scan("invalid")
	if got := get("/api/state"); got.Status.Sources[0].Failed != 1 || first != s.rollup.Load() {
		t.Fatal("failed scan must preserve the last good data")
	}
	scan(header + grokTestTime + ",sample,400,3,example\n")
	if got := get("/api/state"); len(got.Rows) != 1 || got.Rows[0].Total != 403 || first == s.rollup.Load() {
		t.Fatal("file replacement did not refresh totals", got)
	}
	s.UseCacheOnly()
	if data := get("/api/quotas"); data.CacheOnly == nil || !*data.CacheOnly {
		t.Fatal("account page missing cache-only indication")
	}
}

func TestDashboardReadsDuringWrite(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	h := s.Handler(grokTestHost, fstest.MapFS{}, nil)
	if _, err := s.db.Exec(`INSERT INTO quotas VALUES('log','codex',1,'{"id":"codex","at":1}')`); err != nil {
		t.Fatal(err)
	}
	write, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer write.Rollback()
	if _, err := write.Exec(`UPDATE preferences SET revision=1; DELETE FROM quotas`); err != nil {
		t.Fatal(err)
	}
	check := func(path string, revision int64, quotas int) {
		t.Helper()
		req, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(req, "GET", grokTestOrigin+path, nil))
		var got struct {
			Preferences Preferences
			Quotas      []collect.Quota
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil ||
			got.Preferences.Revision != revision || len(got.Quotas) != quotas {
			t.Fatal(path, w.Code, w.Body)
		}
	}
	// Simulate a cold aggregation occupying the usage connection in addition
	// to the uncommitted write. The account page should still open.
	read, err := s.reader.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	check("/api/quotas", 0, 1)
	read.Close()
	check("/api/state", 0, 1)
	if err := write.Commit(); err != nil {
		t.Fatal(err)
	}
	check("/api/quotas", 1, 0)
	check("/api/state", 1, 0)
}

func TestUsageImportAndAttribution(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	read := func() *usageRollup {
		t.Helper()
		got, err := s.usage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	initial := read()
	at, _ := time.Parse(time.RFC3339, grokTestTime)
	id := fmt.Sprintf("%x", sha256.Sum256([]byte("grok-usage:usage")))
	events := []collect.Event{{ID: collect.Hash("cursor-request", id), At: at.Unix(), Agent: "Cursor",
		Provider: "未识别", Model: "grok-4.6", Input: 120, Output: 7}}
	if _, err := s.appendCursor(ctx, events); err != nil {
		t.Fatal(err)
	}
	legacy := read()
	if legacy == initial || len(legacy.rows) != 1 || legacy.rows[0].PlainCalls != 0 {
		t.Fatal(legacy)
	}
	if _, err := s.appendCursor(ctx, events); err != nil || read() != legacy {
		t.Fatal("repeated upload invalidated cache", err)
	}
	row := grokTestRow("usage", "cursor", 120, 0, 7)
	postGrok(t, s, grokTestOrigin, row, 200, 1, 0)
	enriched := read()
	if enriched == legacy || len(enriched.rows) != 1 || enriched.rows[0].Total != 127 || enriched.rows[0].PlainCalls != 1 {
		t.Fatal("receipt should enrich this row without counting twice", enriched)
	}
	postGrok(t, s, grokTestOrigin, row, 200, 1, 0)
	postGrok(t, s, grokTestOrigin, grokTestRow("usage", "cursor", 399, 0, 7), 409, 0, 0)
	if read() != enriched {
		t.Fatal("duplicate or failed import invalidated cache")
	}
	v := CursorSwitch{At: "2026-04-01", BuildAt: "2026-04-03"}
	putCursorSwitch(t, s, v)
	switched := read()
	if switched == enriched || switched.key.switches != v || switched.rows[0].Agent != "Grok Build" ||
		switched.rows[0].Provider != "Grok 订阅" || enriched.rows[0].Agent != "Cursor" {
		t.Fatal("attribution was not refreshed atomically", switched)
	}
}

func TestConcurrentUsageReadersShareOneCommittedSnapshot(t *testing.T) {
	s := openTest(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// Readers must not queue behind a pending write on the ingestion connection.
	tx, changes, err := s.beginUsage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = insertEvents(ctx, tx, "test", []collect.Event{{ID: "a", At: historyStart().Unix(), Input: 1}}); err != nil {
		t.Fatal(err)
	}
	const n = 12
	results := make(chan *usageRollup, n)
	for range n {
		go func() {
			value, err := s.usage(ctx)
			if err != nil {
				t.Error(err)
			}
			results <- value
		}()
	}
	for range n {
		if got := <-results; got == nil || got != s.rollup.Load() || len(got.rows) != 0 {
			t.Error("duplicate aggregation or uncommitted row", got)
		}
	}
	if err := commitUsage(ctx, tx, changes); err != nil {
		t.Fatal(err)
	}
	if got, err := s.usage(ctx); err != nil || len(got.rows) != 1 {
		t.Fatal("lost committed row", got, err)
	}
}
