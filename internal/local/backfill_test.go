package local

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"leftcue/internal/collect"
)

func midnight(day int) int64 {
	y, m, d := time.Unix(int64(day)*86400, 0).UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local).Unix()
}

func waitHistory(t *testing.T, s *Store) Status {
	t.Helper()
	for end := time.Now().Add(time.Second * 8); time.Now().Before(end); {
		if state := s.Status(); !state.Running {
			return state
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("scan timed out")
	return Status{}
}
func askHistory(t *testing.T, s *Store, span dayRange, discover func() []collect.Source) {
	t.Helper()
	raw, _ := json.Marshal(span)
	r := httptest.NewRequest("POST", "/api/history", strings.NewReader(string(raw)))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.historyHandler(func() bool { return s.Refresh(t.Context(), discover) })(w, r)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
}
func historyTotals(t *testing.T, s *Store, want int64) {
	t.Helper()
	rows, err := s.Rows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var n int64
	for _, r := range rows {
		n += r.Total
	}
	if n != want {
		t.Fatalf("total %d, want %d", n, want)
	}
	got, err := s.usage(t.Context())
	if err != nil || !reflect.DeepEqual(rows, got.rows) {
		t.Fatal("hourly view differs", err)
	}
}

func TestInstallAndRequestedIntervals(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	today := calendarDay(time.Now())
	path, old := filepath.Join(dir, "current"), filepath.Join(dir, "old")
	for _, p := range []string{path, old} {
		if err = os.WriteFile(p, []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	stamp := time.Unix(midnight(today-90), 0)
	if err = os.Chtimes(old, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	reads := map[string]int{}
	discover := func() []collect.Source {
		return []collect.Source{{Agent: "Pi", Files: []string{old, path}, Parse: func(p string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
			reads[p]++
			if p == old {
				emit(collect.Event{ID: "old", At: stamp.Unix(), Input: 16})
				return nil
			}
			for i, at := range []int64{midnight(today - 6), midnight(today-6) - 1, midnight(today - 33), midnight(today - 55)} {
				emit(collect.Event{ID: fmt.Sprint(i), At: at, Input: 1 << i})
			}
			return nil
		}}}
	}
	s.Refresh(t.Context(), discover)
	if h := waitHistory(t, s).History; len(h) != 1 || h[0] != (dayRange{today - 6, forever}) {
		t.Fatal(h)
	}
	historyTotals(t, s, 1)
	if reads[old] != 0 {
		t.Fatal("parsed an old journal at first launch")
	}
	var firstID int64
	if err = s.db.QueryRow("SELECT rowid FROM events WHERE id='0'").Scan(&firstID); err != nil {
		t.Fatal(err)
	}
	for _, r := range []dayRange{{today - 55, today - 55}, {today - 29, today}} {
		askHistory(t, s, r, discover)
		if h := waitHistory(t, s).History; !h.covers(r) || h.covers(dayRange{today - 33, today - 33}) {
			t.Fatal(h)
		}
	}
	historyTotals(t, s, 11)
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	askHistory(t, s, dayRange{today - 10, today}, discover)
	s.Refresh(t.Context(), discover)
	waitHistory(t, s)
	if reads[path] != 3 || reads[old] != 0 {
		t.Fatal("re-read a covered interval", reads)
	}
	askHistory(t, s, dayRange{0, today}, discover)
	waitHistory(t, s)
	historyTotals(t, s, 31)
	var nowID int64
	if err = s.db.QueryRow("SELECT rowid FROM events WHERE id='0'").Scan(&nowID); err != nil || firstID != nowID {
		t.Fatal("overwrote an existing row")
	}
	if reads[old] != 1 || reads[path] != 4 {
		t.Fatal(reads)
	}
}

func TestHistoryScanWindow(t *testing.T) {
	for _, tc := range []struct{ plan, want historyRanges }{
		{nil, nil},
		{historyRanges{{4, 4}}, historyRanges{{4, 4}}},
		{historyRanges{{4, forever}}, historyRanges{{4, 10}}},
		{historyRanges{{1, 1}, {4, forever}}, historyRanges{{1, 1}, {4, 10}}},
		{historyRanges{{0, forever}}, historyRanges{{0, forever}}},
	} {
		if got := tc.plan.forScan(10); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("plan %v: got %v, want %v", tc.plan, got, tc.want)
		}
	}
}

func TestHistoryLocalMidnight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		today := calendarDay(time.Now())
		next := time.Unix(midnight(today+1), 0)
		time.Sleep(time.Until(next.Add(-time.Hour)))
		s := openTest(t)
		path := filepath.Join(t.TempDir(), "journal")
		if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
		journal := collect.Source{Agent: "Pi", Files: []string{path}, Parse: func(_ string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
			emit(collect.Event{ID: "today", At: next.Unix() - 1, Input: 1})
			emit(collect.Event{ID: "tomorrow", At: next.Unix(), Input: 2})
			return nil
		}}
		discover := func() []collect.Source { return []collect.Source{journal, collect.GrokImports(s.dir)} }
		scan := func(want int64) {
			t.Helper()
			s.Refresh(t.Context(), discover)
			waitHistory(t, s)
			historyTotals(t, s, want)
		}
		scan(1)
		row := func(id string, prompt int) string {
			return strings.Replace(grokTestRow(id, "grok-bot", prompt, 0, 0), grokTestTime, next.UTC().Format(time.RFC3339), 1)
		}
		uploadGrok(t, s, grokTestOrigin, row("upload", 4), 200, 0, 0)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "later.csv"), []byte(grokTestHeader+row("launcher", 8)), 0600); err != nil {
			t.Fatal(err)
		}
		if n, err := s.ImportGrokArchive(t.Context(), dir); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		askHistory(t, s, dayRange{today - 10, today - 10}, discover)
		waitHistory(t, s)
		scan(1)
		time.Sleep(time.Until(next))
		scan(15)
		scan(15)
	})
}

func TestArchivedReceiptsFollowEventTime(t *testing.T) {
	s := openTest(t)
	today := calendarDay(time.Now())
	row := func(id string, days int) string {
		return strings.Replace(grokTestRow(id, "grok-bot", 2, 0, 1), grokTestTime, time.Unix(midnight(today-days), 0).UTC().Format(time.RFC3339), 1)
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "older.csv")
	if err := os.WriteFile(file, []byte(grokTestHeader+row("old", 60)), 0600); err != nil {
		t.Fatal(err)
	}
	if n, err := s.ImportGrokArchive(t.Context(), dir); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	historyTotals(t, s, 0)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	mixed := row("last", 6) + row("previous", 7) + row("old", 60)
	for i := 0; i < 2; i++ {
		uploadGrok(t, s, grokTestOrigin, mixed, 200, 1, 1-i)
	}
	historyTotals(t, s, 3)
	uploadGrok(t, s, grokTestOrigin, row("new", 1)+row("last", 2), 409, 0, 0)
	historyTotals(t, s, 3)
	discover := func() []collect.Source { return []collect.Source{collect.GrokImports(s.dir)} }
	checkOriginals := func() {
		files := discover()[0].Files
		if len(files) != 2 {
			t.Fatalf("expected two retained originals, got %d", len(files))
		}
		seenMixed := false
		for _, f := range files {
			info, err := os.Stat(f)
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatal("unsafe archive file")
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if string(b) == grokTestHeader+mixed {
				seenMixed = true
			} else if string(b) != grokTestHeader+row("old", 60) {
				t.Fatal("modified CSV")
			}
		}
		if !seenMixed {
			t.Fatal("missing mixed original")
		}
	}
	checkOriginals()
	for i, first := range []int{today - 29, 0} {
		askHistory(t, s, dayRange{first, today}, discover)
		if status := waitHistory(t, s); !status.History.covers(dayRange{first, today}) {
			t.Fatal(status)
		}
		historyTotals(t, s, 6+3*int64(i))
	}
	checkOriginals()
	var count int
	if err := s.db.QueryRow("SELECT count(*) FROM history_skips").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestHistoryQueueFailureAndUpgrade(t *testing.T) {
	s := openTest(t)
	first := make(chan struct{})
	resume := make(chan struct{})
	calls := 0
	discover := func() []collect.Source {
		calls++
		if calls == 1 {
			close(first)
			<-resume
		}
		if calls == 2 {
			return []collect.Source{{Agent: "Pi", Files: []string{"/nonexistent/file"}}}
		}
		return nil
	}
	s.Refresh(t.Context(), discover)
	<-first
	all := dayRange{0, calendarDay(time.Now())}
	askHistory(t, s, all, discover)
	close(resume)
	if status := waitHistory(t, s); calls != 2 || status.History.covers(all) {
		t.Fatal("failed scan marked complete", status)
	}
	askHistory(t, s, all, discover)
	if status := waitHistory(t, s); calls != 3 || !status.History.covers(all) {
		t.Fatal("failed to retry", status)
	}
	if _, err := s.db.Exec(`DELETE FROM history_plan; INSERT INTO files VALUES('legacy','stamp','Pi')`); err != nil {
		t.Fatal(err)
	}
	if err := s.initHistory(time.Now()); err != nil || !s.wanted.covers(all) {
		t.Fatal("legacy data must not be restricted", err)
	}
}
