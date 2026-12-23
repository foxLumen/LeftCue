package local

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"leftcue/internal/collect"
)

func TestCursorHTTPImport(t *testing.T) {
	s := openTest(t)
	const host = "127.0.0.1:18426"
	const origin = "http://" + host
	h := s.Handler(host, fstest.MapFS{}, func() bool { return false })
	const head = "Date,Model,Total Tokens,Request ID,Email\n"
	const first = "2026-04-02T10:01:00Z,m,7,private-id,private-address\n"
	const second = "2026-04-02T10:02:00Z,m,8,other,private-address\n"
	post := func(from, kind, body string, want int, fragment string) {
		t.Helper()
		r := httptest.NewRequest("POST", origin+"/api/import/cursor", strings.NewReader(body))
		r.Header.Set("X-LeftCue", "1")
		r.Header.Set("Origin", from)
		r.Header.Set("Content-Type", kind)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || !strings.Contains(w.Body.String(), fragment) || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("got %v: %v", w.Code, w.Body)
		}
	}
	post("https://other.invalid", "text/csv", head+first, 403, "")
	post(origin, "application/json", head+first, 415, "")
	post(origin, "text/csv", strings.Repeat("x", collect.MaxCursorBytes+1), 413, "")
	post(origin, "text/csv", head+first+"bad,m,1,private,z\n", 400, "")
	ctx := context.Background()
	if rows, err := s.Rows(ctx); err != nil || len(rows) != 0 {
		t.Fatal("unexpected partial import", err)
	}
	post(origin, "text/csv", head+first, 200, `"added":1`)
	post(origin, "text/csv", head+first, 200, `"added":0`)
	dir := t.TempDir()
	exports := filepath.Join(dir, "imports", "cursor")
	if err := os.MkdirAll(exports, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(exports, "overlap.csv"), []byte(head+second+first), 0600); err != nil {
		t.Fatal(err)
	}
	if !s.begin() {
		t.Fatal("busy")
	}
	s.scan(ctx, collect.Discover(t.TempDir(), dir))
	post(origin, "text/csv; charset=utf-8", head+first+second, 200, `"added":0`)
	rows, err := s.Rows(ctx)
	if err != nil || len(rows) != 1 || rows[0].Calls != 2 || rows[0].Agent != "Cursor" || rows[0].Total != 15 || rows[0].Unsplit != 15 {
		t.Fatal(rows, err)
	}
	var leaked int
	if err := s.db.QueryRow("SELECT count(*) FROM events WHERE id LIKE '%private%' OR session LIKE '%private%' OR dir LIKE '%private%'").Scan(&leaked); err != nil || leaked != 0 {
		t.Fatal(err, leaked)
	}
	s.UseCacheOnly()
	post(origin, "text/csv", head+first, 403, "")
}
