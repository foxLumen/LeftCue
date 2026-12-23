package local

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"leftcue/internal/collect"
)

const (
	grokTestHost   = "127.0.0.1:18426"
	grokTestOrigin = "http://" + grokTestHost
	grokTestHeader = "Billing Item ID,Event Time,Product,Usage,Model,User Email\n"
	grokTestTime   = "2026-05-01T02:10:00Z"
)

func grokTestRow(id, product string, prompt, cached, output int) string {
	return fmt.Sprintf(`%s,%s,%s,"{""prompt-text-tokens"":%d,""cached-prompt-text-tokens"":%d,""completion-text-tokens"":%d}",grok-4.6,private@example.invalid`+"\n",
		id, grokTestTime, product, prompt, cached, output)
}

// These fixed-date reconciliation fixtures exercise an all-history installation.
func postGrok(t *testing.T, s *Store, origin, body string, code, records, added int) {
	t.Helper()
	s.wanted = historyRanges{{0, forever}}
	uploadGrok(t, s, origin, body, code, records, added)
}
func uploadGrok(t *testing.T, s *Store, origin, body string, code, records, added int) {
	t.Helper()
	h := s.Handler(grokTestHost, fstest.MapFS{}, func() bool { return false })
	r := httptest.NewRequest(http.MethodPost, grokTestOrigin+"/api/import/grok", strings.NewReader(grokTestHeader+body))
	r.Header.Set("Origin", origin)
	r.Header.Set("Content-Type", "text/csv")
	r.Header.Set("X-LeftCue", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != code || strings.Contains(w.Body.String(), "private") {
		t.Fatalf("unexpected Grok import response %d %q", w.Code, w.Body.String())
	}
	if code == http.StatusOK {
		var got struct{ Records, Added *int }
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Records == nil || got.Added == nil ||
			*got.Records != records || *got.Added != added {
			t.Fatalf("received %s, want %d records and %d new calls", w.Body, records, added)
		}
	}
}

func TestGrokHTTPRejectsUnsafeAndPartialImports(t *testing.T) {
	s := openTest(t)
	first := grokTestRow("private-a", "cursor", 12, 6, 3)
	postGrok(t, s, "https://other.invalid", first, http.StatusForbidden, 0, 0)
	postGrok(t, s, grokTestOrigin, first+grokTestRow("private-b", "grok-bot", 1, 0, -1), http.StatusBadRequest, 0, 0)
	postGrok(t, s, grokTestOrigin, first+grokTestRow("private-a", "cursor", 12, 6, 4), http.StatusBadRequest, 0, 0)
	s.UseCacheOnly()
	postGrok(t, s, grokTestOrigin, first, http.StatusForbidden, 0, 0)
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM events").Scan(&n); err != nil || n != 0 {
		t.Fatal("a rejected import persisted events", n, err)
	}
}

func TestForegroundGrokArchive(t *testing.T) {
	s := openTest(t)
	s.wanted = historyRanges{{0, forever}}
	ctx := context.Background()
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	first := grokTestRow("a", "cursor", 4, 2, 1)
	second := grokTestRow("b", "grok-bot", 5, 2, 1)
	write("first.CSV", grokTestHeader+first)
	write(".hidden.csv", "invalid")
	write("ignored.txt", "invalid")
	if err := os.Symlink(filepath.Join(dir, "ignored.txt"), filepath.Join(dir, "ignored.csv")); err != nil {
		t.Fatal(err)
	}
	check := func(want int, failed bool) {
		t.Helper()
		if n, err := s.ImportGrokArchive(ctx, dir); n != want || (err != nil) != failed {
			t.Fatalf("updated %d, error %v", n, err)
		}
	}
	check(1, false)
	check(0, false)
	write("first.CSV", "invalid")
	write("overlap.csv", grokTestHeader+first+second)
	check(1, true)
	check(0, true)
	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM events").Scan(&count); err != nil || count != 2 {
		t.Fatalf("expected two unique events, got %d (%v)", count, err)
	}
	s.UseCacheOnly()
	check(0, true)
}

func TestGrokHTTPAndDirectoryIncrementalImport(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s != nil {
			s.Close()
		}
	})
	write := func(path, contents string) {
		t.Helper()
		path = filepath.Join(dir, "imports", path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	scan := func(found, updated int) {
		t.Helper()
		if !s.begin() {
			t.Fatal("scan busy")
		}
		s.scan(context.Background(), collect.Discover(home, dir))
		var csv *SourceStatus
		for _, src := range s.Status().Sources {
			if src.Failed != 0 {
				t.Fatalf("failed import %+v", src)
			}
			if src.Agent == collect.GrokExport {
				csv = &src
			}
		}
		if csv == nil || csv.Found != found || csv.Updated != updated {
			t.Fatalf("scan %+v, want %d exports, %d updated", csv, found, updated)
		}
	}
	check := func(cursorCalls, botCalls int64, hasAPI bool) {
		t.Helper()
		rows, err := s.Rows(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.Model != "grok-4.6" || r.Total != r.Input+r.Output {
				t.Fatal("incorrect model or total", r)
			}
			switch r.Agent {
			case "Cursor":
				if r.Dir != "已删除" || r.Calls != cursorCalls || r.Input != 18*r.Calls || r.Cached != 6*r.Calls || r.Output != 3*r.Calls {
					t.Fatal("unexpected Cursor usage", r)
				}
				cursorCalls = 0
			case "Grok Bot":
				if r.Dir != "Grok 自动开发" || r.Calls != botCalls || r.Input != 7*r.Calls || r.Cached != 0 || r.Output != 2*r.Calls {
					t.Fatal("unexpected bot usage", r)
				}
				botCalls = 0
			case "Grok CLI":
				if !hasAPI || r.Provider != "Grok API" || r.Calls != 1 || r.Input != 120 || r.Cached != 90 || r.Output != 30 {
					t.Fatal("incorrect Responses final or agent", r)
				}
				hasAPI = false
			default:
				t.Fatal("unexpected agent", r)
			}
		}
		if cursorCalls != 0 || botCalls != 0 || hasAPI {
			t.Fatal("missing usage", rows)
		}
	}

	// The old Cursor shard had an anonymized request ID derived from Billing Item ID.
	const legacyHeader = "Date,Model,Input Tokens,Cache Read,Output Tokens,Request ID\n"
	legacy := func(id string) string {
		digest := sha256.Sum256([]byte("grok-usage:" + id))
		return fmt.Sprintf("%s,grok-4.6,18,6,3,%x\n", grokTestTime, digest)
	}
	write("cursor/part.csv", legacyHeader+legacy("private-a"))
	scan(0, 0)
	check(1, 0, false)
	first := grokTestRow("private-a", "cursor", 12, 6, 3)
	bot := grokTestRow("private-b", "grok-bot", 7, 0, 2)
	second := grokTestRow("private-c", "cursor", 12, 6, 3)
	postGrok(t, s, grokTestOrigin, first+bot, 200, 2, 1)
	postGrok(t, s, grokTestOrigin, bot+first+bot, 200, 2, 0)
	check(1, 1, false)
	write("grok/first.csv", grokTestHeader+first+bot)
	const final = `{"provider":"xai","agent":"Orca","type":"response.completed","response":{"id":"private-r","model":"grok-4.6","created_at":1775088000,"usage":{"input_tokens":120,"input_tokens_details":{"cached_tokens":90},"output_tokens":30}}}`
	interim := strings.NewReplacer("response.completed", "response.created", "120", "100").Replace(final)
	write("grok-api/calls.jsonl", interim+"\n"+final+"\n"+final)
	scan(3, 1)
	check(1, 1, true)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	check(1, 1, true) // Reopening the database needs no archive scan.
	scan(3, 0)
	check(1, 1, true)
	write("grok/second.csv", grokTestHeader+first+second)
	scan(4, 1)
	check(2, 1, true)
	write("grok/first.csv", grokTestHeader+first+bot+second+grokTestRow("private-d", "grok-bot", 7, 0, 2))
	scan(4, 1)
	check(2, 2, true)
	scan(4, 0)
	postGrok(t, s, grokTestOrigin, first+second+bot, 200, 3, 0)
	// Replacing the legacy shard must not drop the original export's copy.
	write("cursor/part.csv", legacyHeader+legacy("private-e")+legacy("private-c"))
	scan(5, 0) // Receipts survive shard replacement without a second scan.
	check(3, 2, true)
	var leaked int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM events WHERE id LIKE '%private%'
		OR session LIKE '%private%' OR file LIKE '%private%' OR dir LIKE '%private%'`).Scan(&leaked); err != nil || leaked > 0 {
		t.Fatal("unexpected stored identifiers", leaked, err)
	}
}

func TestGrokAPIPrefersNativeJournal(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	at, _ := time.Parse(time.RFC3339, grokTestTime)
	api := collect.Event{ID: "shared", Agent: "Grok CLI", Provider: "Grok API", Model: "grok-4.6", At: at.Unix(), Input: 30, Output: 10}
	pi := api
	pi.Agent, pi.Caller, pi.Session, pi.Dir, pi.TTFTms = "Pi", "Orca", "session", "/demo/work", 620
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i, e := range []collect.Event{api, pi, pi} {
		if err := insertEvents(ctx, tx, fmt.Sprint(i), []collect.Event{e}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Rows(ctx)
	if err != nil || len(rows) != 1 || rows[0].Agent != "Pi" || rows[0].Dir != "work" ||
		rows[0].Calls != 1 || rows[0].Total != 40 || rows[0].TTFTms != 620 {
		t.Fatal("lost native API receipt or counted it twice", rows, err)
	}
}

func TestGrokPiOneToOneOverlap(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		native, exports, added int
	}{
		{"one-to-one", 1, 1, 0},
		{"two-billing-ids", 1, 2, 2},
		{"two-pi-requests", 2, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openTest(t)
			ctx := context.Background()
			at, err := time.Parse(time.RFC3339, grokTestTime)
			if err != nil {
				t.Fatal(err)
			}
			local := collect.Event{
				ID: "pi", Session: "native", Agent: "Pi", Bridge: "cursor-agent", Provider: "未识别", Model: "grok-4.6",
				At: at.Unix() + 6, Dir: "/demo/work", Input: 17781, Cached: 1152, Output: 58, TTFTms: 350,
			}
			tx, err := s.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			events := []collect.Event{local}
			if tc.native == 2 {
				local.ID = "pi-another"
				events = append(events, local)
			}
			if err = insertEvents(ctx, tx, "pi", events); err != nil {
				t.Fatal(err)
			}
			if err = tx.Commit(); err != nil {
				t.Fatal(err)
			}
			export := grokTestRow("private-match", "cursor", 16629, 1152, 45)
			if tc.exports == 2 {
				export += grokTestRow("private-another", "cursor", 16629, 1152, 45)
			}
			postGrok(t, s, grokTestOrigin, export, 200, tc.exports, tc.added)
			rows, err := s.Rows(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var native, csv int64
			for _, r := range rows {
				if r.Dir == "work" {
					if r.Agent != "Pi" || !r.CursorModel || r.Input != 17781*r.Calls || r.Output != 58*r.Calls || r.Cached != 1152*r.Calls || r.TTFTms != 350*r.Calls {
						t.Fatal("lost Pi metadata", r)
					}
					native += r.Calls
				} else {
					csv += r.Calls
				}
			}
			if native != int64(tc.native) || csv != int64(tc.added) {
				t.Fatal("incorrect overlap reconciliation", rows)
			}
		})
	}
}

func TestExactPiReceiptSuppliesMissingCacheDetails(t *testing.T) {
	ctx := context.Background()
	at, _ := time.Parse(time.RFC3339, grokTestTime)
	for _, output := range []int64{45, 58} {
		s := openTest(t)
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		event := collect.Event{ID: "pi", Agent: "Pi", Bridge: "cursor-agent", Provider: "未识别", Session: "native", At: at.Unix() + 6, TTFTms: 320, Model: "grok-4.6", Input: 17781, Cached: 1152, Output: output}
		if err = insertEvents(ctx, tx, "pi", []collect.Event{event}); err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
		body := `one,` + grokTestTime + `,cursor,"{""prompt-text-tokens"":16600,""cache-write-text-tokens"":29,""cached-prompt-text-tokens"":1152,""completion-text-tokens"":45}",grok-4.6,` + "\n"
		postGrok(t, s, grokTestOrigin, body, 200, 1, 0)
		rows, err := s.Rows(ctx)
		if err != nil || len(rows) != 1 || rows[0].Calls != 1 || rows[0].TTFTms != 320 || rows[0].Total != 17781+output {
			t.Fatal(err, rows)
		}
		if output == 45 && (rows[0].CacheWrite != 29 || rows[0].PlainInput != 16600) || output != 45 && (rows[0].CacheWriteCalls != 0 || rows[0].PlainCalls != 0) {
			t.Fatal(rows)
		}
	}
}

// A mixed Grok export and an old Cursor shard can describe the same event.
// Re-evaluate the subscription on both sides of a minute boundary without
// changing ownership, replaying receipts or using a model name as a route.
func TestGrokAndLegacyCursorShareSubscriptionSwitch(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	const at = "2026-05-01T10:10" // grokTestTime, in Beijing
	before := strings.Replace(grokTestRow("early", "grok-bot", 2, 1, 1), grokTestTime, "2026-05-01T02:09:59Z", 1)
	cursor := grokTestRow("cursor", "cursor", 12, 6, 3)
	bot := grokTestRow("bot", "grok-bot", 7, 0, 2)
	body := before + cursor + bot
	legacy := fmt.Sprintf("Date,Model,Input Tokens,Cache Read,Output Tokens,Request ID\n%s,grok-4.6,18,6,3,%x\n", grokTestTime, sha256.Sum256([]byte("grok-usage:cursor")))
	dir := filepath.Join(t.TempDir(), "part.csv")
	if err := os.WriteFile(dir, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	if changed, err := s.importFile(ctx, collect.Source{Agent: "Cursor", Parse: collect.ParseCursorCSV}, dir); err != nil || !changed {
		t.Fatal(changed, err)
	}
	postGrok(t, s, grokTestOrigin, body, 200, 3, 2)
	check := func(client, provider string, early, late int64) {
		t.Helper()
		u, err := s.usage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var cursorCalls, botCalls int64
		for _, r := range u.rows {
			switch r.Agent {
			case "Grok Bot":
				if r.Dir != "Grok 自动开发" {
					t.Fatal(r)
				}
				botCalls += r.Calls
				switch r.Provider {
				case "Cursor 订阅":
					early -= r.Total
				case "Grok 订阅":
					late -= r.Total
				case "未识别":
					if provider != "未识别" || r.Total != 13 {
						t.Fatal(r)
					}
				default:
					t.Fatal(r)
				}
			case client:
				if r.Provider != provider || r.Total != 21 || r.Dir != "已删除" {
					t.Fatal(r)
				}
				cursorCalls += r.Calls
			default:
				t.Fatal(r)
			}
		}
		if cursorCalls != 1 || botCalls != 2 || early != 0 || late != 0 {
			t.Fatal(u.rows)
		}
	}
	check("Cursor", "未识别", 0, 0)
	putCursorSwitch(t, s, CursorSwitch{At: at, BuildAt: at})
	check("Grok Build", "Grok 订阅", 4, 9)
	postGrok(t, s, grokTestOrigin, body, 200, 3, 0)
	check("Grok Build", "Grok 订阅", 4, 9)
	putCursorSwitch(t, s, CursorSwitch{At: "2026-05-01T10:11"})
	check("Cursor", "Cursor 订阅", 13, 0)
	putCursorSwitch(t, s, CursorSwitch{BuildAt: at})
	check("Grok Build", "未识别", 0, 0)
	var changed int
	if err := s.db.QueryRow("SELECT count(*) FROM events WHERE provider!='未识别'").Scan(&changed); err != nil || changed != 0 {
		t.Fatal(err, changed)
	}
}

func TestMissingGrokOriginalDoesNotCompleteHistory(t *testing.T) {
	s := openTest(t)
	before := calendarDay(time.Now()) - 60
	ts := time.Unix(midnight(before), 0).UTC().Format(time.RFC3339)
	uploadGrok(t, s, grokTestOrigin, strings.Replace(grokTestRow("past", "grok-bot", 2, 0, 1), grokTestTime, ts, 1), 200, 0, 0)
	discover := func() []collect.Source { return []collect.Source{collect.GrokImports(s.dir)} }
	original := filepath.Join(s.dir, "imports", "grok")
	if err := os.Rename(original, original+"-offline"); err != nil {
		t.Fatal(err)
	}
	day := dayRange{before, before}
	askHistory(t, s, day, discover)
	if status := waitHistory(t, s); status.History.covers(day) {
		t.Fatal("missing archive counted as complete")
	}
	if err := os.Rename(original+"-offline", original); err != nil {
		t.Fatal(err)
	}
	askHistory(t, s, day, discover)
	if status := waitHistory(t, s); !status.History.covers(day) {
		t.Fatal("could not retry restored archive")
	}
	historyTotals(t, s, 3)
}

func TestGrokSkippedDaysAfterTimeZoneChange(t *testing.T) {
	initial := time.Local
	defer func() { time.Local = initial }()
	time.Local = time.UTC
	stamp := time.Now().UTC().AddDate(0, 0, -60).Truncate(24 * time.Hour).Add(22 * time.Hour)
	s := openTest(t)
	uploadGrok(t, s, grokTestOrigin, strings.Replace(grokTestRow("past", "grok-bot", 2, 0, 1), grokTestTime, stamp.Format(time.RFC3339), 1), 200, 0, 0)
	time.Local = time.FixedZone("UTC+8", 8*3600)
	d := calendarDay(stamp.Local())
	discover := func() []collect.Source { return []collect.Source{collect.GrokImports(s.dir)} }
	for _, r := range []dayRange{{d, d}, {0, calendarDay(time.Now())}} {
		askHistory(t, s, r, discover)
		waitHistory(t, s)
		historyTotals(t, s, 3)
	}
}
