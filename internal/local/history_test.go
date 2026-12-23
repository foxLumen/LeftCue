package local

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"leftcue/internal/collect"
)

// Reference date for fixed journal fixtures, never a reporting cutoff.
func historyStart() time.Time {
	return time.Date(2026, 4, 1, 0, 0, 0, 0, time.Local)
}

// Synchronous full scan for the existing file/transaction fixtures.
func (s *Store) scan(ctx context.Context, sources []collect.Source) {
	s.scanFiles(ctx, sources, nil)
	s.finishScan(ctx, s.wanted)
}

func TestWorkReplacesSummaryWithDetails(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	at := historyStart().Unix()
	path := filepath.Join(t.TempDir(), "journal")
	load := func(name string, records ...collect.Event) {
		t.Helper()
		if err := os.WriteFile(path+name, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		src := collect.Source{Agent: "ChatGPT Work", Parse: func(_ string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
			for _, e := range records {
				emit(e)
			}
			return nil
		}}
		if _, err := s.importFile(ctx, src, path+name); err != nil {
			t.Fatal(err)
		}
	}
	load("index", collect.Event{ID: "a", Session: "a", At: at + 3600, Unsplit: 40},
		collect.Event{ID: "b", Session: "b", At: at + 3600, Unsplit: 100},
		collect.Event{ID: "c", Session: "c", At: at + 3600, Unsplit: 80},
		collect.Event{ID: "d", Session: "d", At: at + 3600, Unsplit: 50})
	if rows, err := s.Rows(ctx); err != nil || len(rows) != 1 || rows[0].Total != 270 {
		t.Fatal(rows, err)
	}
	load("current", collect.Event{ID: "request", Session: "a", At: at, Input: 30, Output: 10, TTFTms: 200},
		collect.Event{ID: "earlier", Session: "c", At: at - 1, Output: 80})
	// Copied detail suppresses both summaries even though only one
	// request survives event-level deduplication. Session d still needs its total.
	load("copy", collect.Event{ID: "request", Session: "b", At: at, Input: 30, Output: 10})
	rows, err := s.Rows(ctx)
	if err != nil || len(rows) != 3 || rows[0].Total != 80 || rows[1].Total != 40 || rows[1].Calls != 1 || rows[1].TTFTSamples != 1 ||
		rows[2].Total != 50 || rows[2].Unsplit != 50 || rows[2].Calls != 1 {
		t.Fatal(rows, err)
	}
}

func TestHistoryStart(t *testing.T) {
	const day = 20544 // 2026-04-01 on the browser's calendar
	start := time.Date(2026, 4, 1, 0, 0, 0, 0, time.Local).Unix()
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	state := func() []Row {
		t.Helper()
		const host = "127.0.0.1:18426"
		h := s.Handler(host, fstest.MapFS{}, func() bool { return false })
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://"+host+"/api/state", nil))
		var data struct {
			FirstDay int   `json:"firstDay"`
			Rows     []Row `json:"rows"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil || w.Code != 200 || len(data.Rows) > 0 && data.FirstDay != day-1 {
			t.Fatal(w.Code, data.FirstDay, err)
		}
		return data.Rows
	}
	if len(state()) != 0 {
		t.Fatal("expected empty cache")
	}
	path := filepath.Join(dir, "journal")
	src := collect.Source{Agent: "Codex", Files: []string{path}, Parse: func(_ string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
		emit(collect.Event{ID: "before", At: start - 1, Output: 99, TTFTms: 700, GenerationMS: 123})
		emit(collect.Event{ID: "at", At: start, Output: 10, TTFTms: 200})
		emit(collect.Event{ID: "after", At: start + 1, Output: 5, GenerationMS: 500})
		emit(collect.Event{ID: "next", At: start + 3600, Output: 7})
		return nil
	}}
	check := func() {
		t.Helper()
		all := state()
		if len(all) != 3 || all[0].Day != day-1 || all[0].Total != 99 {
			t.Fatal("earlier events must remain visible", all)
		}
		rows := all[1:]
		if len(rows) != 2 || rows[0].Day != day || rows[0].Hour != 0 || rows[0].Calls != 2 || rows[0].Total != 15 ||
			rows[0].TTFTms != 200 || rows[0].GeneratedTokens != 5 || rows[0].GenerationMS != 500 ||
			rows[1].Day != day || rows[1].Hour != 1 || rows[1].Total != 7 {
			t.Fatalf("wrong local boundary %+v", rows)
		}
		var n int
		if err := s.db.QueryRow("SELECT COUNT(*) FROM events").Scan(&n); err != nil || n != 4 {
			t.Fatal("cutoff must preserve older records", n, err)
		}
	}
	for _, contents := range []string{"first", "re-imported"} {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		if !s.begin() {
			t.Fatal("busy")
		}
		s.scan(context.Background(), []collect.Source{src})
		if s.Status().Sources[0].Updated != 1 {
			t.Fatal("expected a fresh parse")
		}
		check()
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.UseCacheOnly()
	check()
}
