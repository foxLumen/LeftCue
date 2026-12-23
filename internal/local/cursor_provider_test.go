package local

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"leftcue/internal/collect"
)

func putCursorSwitch(t *testing.T, s *Store, v CursorSwitch) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPut, "/api/cursor-switch", strings.NewReader(string(b)))
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	w := httptest.NewRecorder()
	s.writeCursorSwitch(w, r)
	var response CursorSwitch
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil || response != v {
		t.Fatalf("PUT returned %d %s, want %+v", w.Code, w.Body.String(), v)
	}
	if got, err := s.cursorSwitch(r.Context()); err != nil || got != v {
		t.Fatal("stored setting", got, err)
	}
}

func TestCursorSwitchReadOnlyHTTP(t *testing.T) {
	s := openTest(t)
	h := s.Handler(grokTestHost, fstest.MapFS{}, func() bool {
		t.Fatal("reading switch settings started a scan")
		return false
	})
	get := func(origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, grokTestOrigin+"/api/cursor-switch", nil)
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	changes := func() int64 {
		t.Helper()
		var n int64
		if err := s.db.QueryRow("SELECT total_changes()").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, want := range []CursorSwitch{{}, {At: "2026-05-01", BuildAt: "2026-05-02T09:15"}} {
		if want != (CursorSwitch{}) {
			putCursorSwitch(t, s, want)
		}
		before := changes()
		w := get(grokTestOrigin)
		var got map[string]string
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil ||
			!maps.Equal(got, map[string]string{"at": want.At, "buildAt": want.BuildAt}) {
			t.Fatalf("GET returned %d %s, want %+v", w.Code, w.Body.String(), want)
		}
		if changes() != before || s.rollup.Load() != nil {
			t.Fatal("reading switch settings wrote data or aggregated usage")
		}
	}
	if w := get("https://other.invalid"); w.Code != http.StatusForbidden {
		t.Fatal("accepted cross-origin settings read", w.Code)
	}
}

func TestCursorSwitchCatalog(t *testing.T) {
	s := openTest(t)
	s.SetCatalog([]collect.ModelSpec{
		{Agent: "Cursor", Provider: "未识别", ID: "grok-4.6", Fast: true},
		{Agent: "Cursor", Provider: "Grok API", ID: "grok-4.3"},
		{Agent: "Pi", Provider: "未识别", ID: "other"},
		{Agent: "Grok Bot", Provider: "未识别", ID: "grok-bot-automation"},
		{Agent: "Grok Bot", Provider: "Grok API", ID: "external"},
	})
	for _, tc := range []struct{ at, want string }{
		{"9999-01-01", "Cursor 订阅"}, {"2000-01-01", "Grok 订阅"}, {"", "未识别"},
	} {
		putCursorSwitch(t, s, CursorSwitch{At: tc.at})
		w := httptest.NewRecorder()
		s.snapshot(w, httptest.NewRequest(http.MethodGet, "/api/state", nil))
		var response struct{ Catalog []collect.ModelSpec }
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || len(response.Catalog) != 5 {
			t.Fatal(err, response)
		}
		c := response.Catalog
		if c[0].Provider != tc.want || !c[0].Fast || c[1].Provider != "Grok API" || c[2].Provider != "未识别" || c[3].Provider != tc.want || c[4].Provider != "Grok API" {
			t.Fatal("unexpected provider scope", c)
		}
	}
}

func TestCursorSwitchBoundaries(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	if v, err := s.cursorSwitch(ctx); err != nil || v != (CursorSwitch{}) {
		t.Fatalf("expected no inferred switch, got %+v, %v", v, err)
	}
	// Beijing 10:12 for the subscription and 10:14 for the client name.
	at := time.Date(2026, 5, 1, 2, 12, 0, 0, time.UTC).Unix()
	events := []collect.Event{
		{ID: "before", At: at - 1, Agent: "Cursor", Provider: "未识别", Output: 1},
		{ID: "switch", At: at, Agent: "Cursor", Provider: "未识别", Output: 2},
		{ID: "build", At: at + 120, Agent: "Cursor", Provider: "未识别", Output: 4},
		{ID: "after", At: at + 121, Agent: "Cursor", Provider: "未识别", Output: 8},
		{ID: "explicit", At: at + 122, Agent: "Cursor", Provider: "Grok API", Output: 16},
		{ID: "other", At: at + 123, Agent: "Pi", Provider: "未识别", Output: 32},
	}
	for i := range events {
		e := &events[i]
		e.Model, e.Input, e.Cached, e.TTFTms, e.GenerationMS = "shared", 10, 3, e.Output*100, e.Output*1000
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = insertEvents(ctx, tx, "sample", events); err != nil {
		t.Fatal(err)
	}
	if err = insertEvents(ctx, tx, "overlap", events[:1]); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}

	check := func(want map[string]int64) {
		t.Helper()
		want["Cursor/Grok API"], want["Pi/未识别"] = 16, 32
		rows, err := s.Rows(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var count, total, cached int64
		for _, r := range rows {
			key := r.Agent + "/" + r.Provider
			if r.Output != want[key] || r.TTFTms != 100*r.Output || r.GenerationMS != 1000*r.Output ||
				r.GeneratedTokens != r.Output || r.TTFTSamples != r.Calls || r.TPSSamples != r.Calls {
				t.Fatalf("unexpected route or timing %+v, expected %v", r, want)
			}
			delete(want, key)
			count += r.Calls
			total += r.Total
			cached += r.Cached
		}
		if len(want) > 0 || count != 6 || total != 123 || cached != 18 {
			t.Fatalf("missing %v, calls=%d total=%d cached=%d", want, count, total, cached)
		}
	}
	check(map[string]int64{"Cursor/未识别": 15})
	const first, second = "2026-05-01T10:12", "2026-05-01T10:14"
	putCursorSwitch(t, s, CursorSwitch{At: first, BuildAt: second})
	check(map[string]int64{"Cursor/Cursor 订阅": 1, "Cursor/Grok 订阅": 2, "Grok Build/Grok 订阅": 12})
	putCursorSwitch(t, s, CursorSwitch{At: second, BuildAt: first})
	check(map[string]int64{"Cursor/Cursor 订阅": 1, "Grok Build/Cursor 订阅": 2, "Grok Build/Grok 订阅": 12})
	putCursorSwitch(t, s, CursorSwitch{BuildAt: first})
	check(map[string]int64{"Cursor/未识别": 1, "Grok Build/未识别": 14})
	putCursorSwitch(t, s, CursorSwitch{At: "2026-05-01"})
	check(map[string]int64{"Cursor/Grok 订阅": 15})
	putCursorSwitch(t, s, CursorSwitch{})
	check(map[string]int64{"Cursor/未识别": 15})
}

func TestCursorSwitchValidationAndPersistence(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE preferences SET revision=9 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	v := CursorSwitch{At: "2028-02-29", BuildAt: "2028-03-01T00:01"}
	putCursorSwitch(t, s, v)
	for _, body := range []string{
		`{}`, `{"at":"","buildAt":null}`, `{"buildAt":""}`, `{"at":""}`,
		`{"at":"2027-02-29","buildAt":""}`, `{"at":"","buildAt":"2028-01-01T9:00"}`,
		`{"at":"2028-03-01T24:00","buildAt":""}`, `{"at":"","buildAt":"2028-03-01T01:00:00Z"}`,
		`{"at":"","buildAt":"","accounts":[]}`, `{"at":"","buildAt":""}{}`,
		`{"at":"","buildAt":""}` + strings.Repeat(" ", 1024),
	} {
		r := httptest.NewRequest(http.MethodPut, "/api/cursor-switch", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.writeCursorSwitch(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("invalid input returned %d", w.Code)
		}
	}
	w := httptest.NewRecorder()
	s.writeCursorSwitch(w, httptest.NewRequest(http.MethodPut, "/api/cursor-switch", nil))
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatal("missing Content-Type", w.Code)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := s.cursorSwitch(ctx); err != nil || got != v {
		t.Fatal("saved dates changed", got, err)
	}
	var at, build int64
	if err := s.db.QueryRow("SELECT cutoff,build_cutoff FROM cursor_switch").Scan(&at, &build); err != nil {
		t.Fatal(err)
	}
	if at != time.Date(2028, 2, 28, 16, 0, 0, 0, time.UTC).Unix() || build-at != 86460 {
		t.Fatal("wrong Beijing midnight or minute", at, build)
	}
	if p, err := s.preferences(ctx); err != nil || p.Revision != 9 || len(p.Accounts) != 0 {
		t.Fatal("changed account preferences", p, err)
	}
}
