package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"leftcue/internal/collect"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func TestCacheOnly(t *testing.T) {
	s := openTest(t)
	s.UseCacheOnly()
	if !s.Status().CacheOnly || s.Refresh(context.Background(), func() []collect.Source { return nil }) {
		t.Fatal("cache only mode must block discovery")
	}
}

func TestDefaultDirectory(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	events := []collect.Event{
		{ID: "chat", Agent: "Codex", Input: 1},
		{ID: "old", Agent: "Antigravity", Dir: "多工作区", Input: 2},
		{ID: "real", Agent: "Antigravity", Dir: "/one/多工作区", Input: 4},
		{ID: "reserved", Agent: "Pi", Dir: "/one/默认本地工作目录", Input: 8},
		{ID: "known", Agent: "Pi", Dir: "/one/demo", Input: 16},
		{ID: "shared", Agent: "Codex", Dir: "/one/demo/", Input: 32},
		{ID: "worktree", Agent: "Codex", Dir: "/two/demo", Input: 64},
		{ID: "literal", Agent: "Codex", Dir: "/two/未识别", Input: 128},
		{ID: "blank", Agent: "ChatGPT Work", Dir: "  ", Unsplit: 512},
	}
	for i := range events {
		events[i].At = historyStart().Unix()
		events[i].Provider = "未识别"
	}
	if err := insertEvents(ctx, tx, "archived", events); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	postGrok(t, s, grokTestOrigin, grokTestRow("bill", "cursor", 250, 0, 6), 200, 1, 1)
	s.UseCacheOnly()
	rows, err := s.Rows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, r := range rows {
		got[r.Dir] += r.Total
		if r.Calls != 1 || r.Provider != "未识别" {
			t.Fatalf("unexpected metrics or provider: %+v", r)
		}
	}
	want := map[string]int64{
		"默认本地工作目录": 515, "已删除": 256, "多工作区": 4, "未识别": 128,
		"默认本地工作目录 · " + collect.Hash("/one/默认本地工作目录")[:6]: 8,
		"demo · " + collect.Hash("/one/demo")[:6]:         48,
		"demo · " + collect.Hash("/two/demo")[:6]:         64,
	}
	if !maps.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestMissingClientDirectory(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	start := historyStart().Unix()
	if _, err := tx.Exec("UPDATE cursor_switch SET build_cutoff=? WHERE id=1", start+3); err != nil {
		t.Fatal(err)
	}
	const fallback = "默认本地工作目录"
	tests := []struct{ agent, path, provider, client, label string }{
		{"Cursor", "", "未识别", "Cursor", "已删除"},
		{"Cursor", "/repo", "未识别", "Cursor", "repo"},
		{"Grok Bot", "", "Grok 订阅", "Grok Bot", "Grok 自动开发"},
		{"Cursor", "", "未识别", "Grok Build", "已删除"},
		{"Cursor", "/repo", "未识别", "Grok Build", "repo"},
		{"Grok Bot", "/repo/已删除", "Grok 订阅", "Grok Bot", "已删除 · " + collect.Hash("/repo/已删除")[:6]},
		{"Pi", "", "Grok API", "Pi", fallback},
		{"Pi", "", "Grok 订阅", "Pi", fallback},
		{"Grok", "", "Grok API", "Grok", "已删除"},
		{"Grok CLI", "", "Grok API", "Grok CLI", "已删除"},
		{"Grokette", "", "Grok API", "Grokette", fallback},
	}
	var events []collect.Event
	for i, tc := range tests {
		events = append(events, collect.Event{ID: fmt.Sprint(i), Agent: tc.agent, Dir: tc.path,
			Provider: tc.provider, At: start + int64(i), Input: int64(i + 1)})
	}
	if err := insertEvents(ctx, tx, "journal", events); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Rows(ctx)
	if err != nil || len(rows) != len(tests) {
		t.Fatal(rows, err)
	}
	for _, r := range rows {
		tc := tests[r.Total-1]
		if r.Dir != tc.label || r.Agent != tc.client || r.Provider != tc.provider || r.Calls != 1 {
			t.Errorf("want %+v, got %+v", tc, r)
		}
	}
}

func TestGrokAutomationDirectory(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	const automation = "Grok 自动开发"
	const real = "/real/Grok 自动开发"
	tests := []struct{ agent, model, path, label string }{
		{"Grok Bot", "grok-bot-automation", "", automation},
		{"Grok Bot", "grok-bot-cua", "", automation},
		{"Grok Bot", "grok-bot-default", "", automation},
		{"Grok Bot", "grok-bot-knowledge-work", "", automation},
		{"Grok Bot", "cursor-grok-4.6-high-fast", "", automation},
		{"Grok Bot", "gemini-2.5-flash", "", automation},
		{"Grok Bot", "gpt-5.6-luna-high", "", automation},
		{"Cursor", "grok-bot-automation", "", "已删除"},
		{"Pi", "grok-bot-automation", "", "默认本地工作目录"},
		{"Grok Bot", "grok-bot-automation", real, automation + " · " + collect.Hash(real)[:6]},
		{"Grok Bot", "cursor-grok-4.6-high-fast", "/chosen", "chosen"},
	}
	var events []collect.Event
	for i, tc := range tests {
		events = append(events, collect.Event{ID: fmt.Sprint(i), Agent: tc.agent, Model: tc.model,
			Dir: tc.path, At: historyStart().Unix(), Input: int64(i + 1)})
	}
	if err = insertEvents(ctx, tx, "billing", events); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Rows(ctx)
	if err != nil || len(rows) != len(tests) {
		t.Fatal(rows, err)
	}
	for _, r := range rows {
		if r.Total < 1 || r.Total > int64(len(tests)) || r.Calls != 1 {
			t.Fatalf("unexpected usage: %+v", r)
		}
		tc := tests[r.Total-1]
		if r.Dir != tc.label || r.Agent != tc.agent || r.Model != tc.model {
			t.Errorf("want %+v, got %+v", tc, r)
		}
	}
}

func TestDirectoryMoveGrouping(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	const from, to = "/old/demo", "/new/demo"
	cutoff := historyStart().Unix() + 120
	add := func(file string, events ...collect.Event) {
		t.Helper()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err := insertEvents(ctx, tx, file, events); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	past := collect.Event{ID: "past", At: cutoff - 1, Agent: "Codex", Dir: from, Input: 1}
	add("log", past,
		collect.Event{ID: "now", At: cutoff, Agent: "Codex", Dir: to, Input: 2},
		collect.Event{ID: "other-agent", At: cutoff - 1, Agent: "Cursor", Dir: from, Input: 4})
	add("copy", past)
	if _, err := s.db.Exec("INSERT INTO directory_moves(old_id,new_id,before_ts) VALUES (?,?,?)", collect.Hash(from), collect.Hash(to), cutoff); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Rows(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	for _, r := range rows {
		if r.Dir != "demo" || r.dirID != collect.Hash(to) ||
			(r.Agent == "Codex" && (r.Calls != 2 || r.Total != 3)) ||
			(r.Agent == "Cursor" && (r.Calls != 1 || r.Total != 4)) {
			t.Fatal(r)
		}
	}
	// A new directory at the old path and unrelated namesakes stay separate.
	add("later",
		collect.Event{ID: "reuse", At: cutoff, Agent: "Codex", Dir: from, Input: 8},
		collect.Event{ID: "namesake", At: cutoff - 1, Agent: "Pi", Dir: "/other/demo", Input: 16})
	rows, err = s.Rows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, r := range rows {
		got[r.Dir] += r.Total
	}
	want := map[string]int64{}
	for path, n := range map[string]int64{from: 8, to: 7, "/other/demo": 16} {
		want["demo · "+collect.Hash(path)[:6]] = n
	}
	if !maps.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestAntigravityDirectoryReplay(t *testing.T) {
	for _, agent := range []string{"Antigravity", "Antigravity CLI"} {
		t.Run(agent, func(t *testing.T) {
			s := openTest(t)
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "session.db")
			if err := os.WriteFile(path, nil, 0600); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			old := fmt.Sprintf("%s:%d:%d", version, info.Size(), info.ModTime().UnixNano())
			key := collect.Hash(agent, path)
			if _, err := s.db.Exec("INSERT INTO files VALUES (?,?,?)", key, old, agent); err != nil {
				t.Fatal(err)
			}
			// The earliest receipt wins deduplication. One fork disappeared
			// and another copy belongs to a different client.
			for _, copy := range []struct{ file, client, id string }{
				{"missing", agent, "generation"}, {key, agent, "generation"},
				{key, agent, "second"}, {"fork", "other client", "second"},
			} {
				if _, err := s.db.Exec(`INSERT INTO events
					(file,id,ts,agent,source_agent,provider,model,dir,dir_id,input,cached,output,unsplit,session,effort)
					VALUES(?,?,?,?,?,'provider','original','多工作区',?,20,10,1,0,'session','')`,
					copy.file, copy.id, historyStart().Unix(), collect.ProductAgent(copy.client), copy.client, collect.Hash("多工作区")); err != nil {
					t.Fatal(err)
				}
			}
			before, err := s.usage(ctx)
			if err != nil || len(before.rows) != 1 || before.rows[0].Dir != "默认本地工作目录" || before.rows[0].Total != 42 {
				t.Fatal(err, before)
			}
			src := collect.Source{Agent: agent, Parse: func(_ string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
				for _, id := range []string{"generation", "second"} {
					emit(collect.Event{At: historyStart().Unix(), ID: id, Session: "session", Dir: "/one/primary", Input: 20, Cached: 10, Output: 1})
				}
				return nil
			}}
			for _, want := range []bool{true, false} {
				if changed, err := s.importFile(ctx, src, path); err != nil || changed != want {
					t.Fatalf("changed=%v want=%v err=%v", changed, want, err)
				}
				after, err := s.usage(ctx)
				if err != nil || len(after.rows) != 1 {
					t.Fatal(err, after)
				}
				r := after.rows[0]
				if r.Total != 42 || r.Calls != 2 || r.Cached != 20 || r.Dir != "primary" || r.Agent != "Antigravity" || r.Model != "original" {
					t.Fatal(r)
				}
			}
			// Another client of the same product is not evidence for this directory.
			other := "Antigravity CLI"
			if agent == other {
				other = "Antigravity"
			}
			if _, err := s.db.Exec(`INSERT INTO events(file,id,ts,agent,source_agent,provider,model,dir,dir_id,input,cached,output,unsplit,session,effort)
    SELECT 'other',id,ts,agent,?,provider,model,'other',?,input,cached,output,unsplit,session,effort
    FROM events WHERE file='missing'`, other, collect.Hash("/other")); err != nil {
				t.Fatal(err)
			}
			if rows, err := s.Rows(ctx); err != nil || len(rows) != 1 || rows[0].Dir != "primary" || rows[0].Total != 42 {
				t.Fatal(rows, err)
			}
			// A conflicting sibling must not be used to guess the missing
			// journal's directory, or cause an extra row of usage.
			if _, err := s.db.Exec(`INSERT INTO events(file,id,ts,agent,source_agent,provider,model,dir,dir_id,input,cached,output,unsplit,session,effort)
				SELECT 'conflict',id,ts,agent,source_agent,provider,model,'alternate',?,input,cached,output,unsplit,session,effort
				FROM events WHERE file='missing'`, collect.Hash("/two/alternate")); err != nil {
				t.Fatal(err)
			}
			rows, err := s.Rows(ctx)
			if err != nil {
				t.Fatal(err)
			}
			amounts := map[string]int64{}
			for _, row := range rows {
				amounts[row.Dir] += row.Total
			}
			if !maps.Equal(amounts, map[string]int64{"默认本地工作目录": 21, "primary": 21}) {
				t.Fatal(amounts)
			}
		})
	}
}

func TestArchivedWorkspaceDirectory(t *testing.T) {
	for _, tc := range []struct {
		name string
		dirs []string
		want string
	}{
		{"linked", []string{"/repo", "/repo"}, "repo"},
		{"chat", []string{""}, "默认本地工作目录"},
		{"conflicting", []string{"/repo", ""}, "feature"},
		{"unavailable", nil, "feature"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openTest(t)
			ctx := t.Context()
			tx, err := s.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			for i, dir := range append([]string{"/feature"}, tc.dirs...) {
				key, stamp := fmt.Sprint(i), "2:1:1"
				if i > 0 {
					stamp += ":workspace-v2"
				}
				if _, err := tx.Exec("INSERT INTO files VALUES (?,?,?)", key, stamp, "Codex"); err != nil {
					t.Fatal(err)
				}
				e := collect.Event{ID: "same", Session: "thread", Agent: "Codex", At: historyStart().Unix(),
					Dir: dir, Model: "model-" + key, Input: 12, Output: 4, ReadKnown: true, Cached: 7}
				if err := insertEvents(ctx, tx, key, []collect.Event{e}); err != nil {
					t.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			rows, err := s.Rows(ctx)
			if err != nil || len(rows) != 1 || rows[0].Dir != tc.want || rows[0].Calls != 1 ||
				rows[0].Total != 16 || rows[0].Cached != 7 || rows[0].Model != "model-0" {
				t.Fatalf("want %q with original metrics, got %+v (%v)", tc.want, rows, err)
			}
		})
	}
}

func TestChatMappingAfterArchiving(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	first := filepath.Join(t.TempDir(), "one.jsonl")
	if err := os.WriteFile(first, nil, 0600); err != nil {
		t.Fatal(err)
	}
	src := collect.Source{Agent: "Codex", Parse: func(_ string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
		for _, path := range []string{"/scratch", "/chosen"} {
			emit(collect.Event{ID: path, Session: "thread", At: historyStart().Unix(), Dir: path, Input: 5})
		}
		return nil
	}}
	src.Workspace = func(e collect.Event) string { return e.Dir }
	src.WorkspaceStamp = func(string) string { return collect.Hash("") }
	if ok, err := s.importFile(ctx, src, first); err != nil || !ok {
		t.Fatal(ok, err)
	}
	archive := first + ".zst"
	if err := os.Rename(first, archive); err != nil {
		t.Fatal(err)
	}
	src.WorkspaceStamp = func(string) string { return collect.Hash("/scratch") }
	src.Workspace = func(e collect.Event) string {
		if e.Dir == "/scratch" {
			return ""
		}
		return e.Dir
	}
	if ok, err := s.importFile(ctx, src, archive); err != nil || !ok {
		t.Fatal(ok, err)
	}
	rows, err := s.Rows(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatal(err, rows)
	}
	for _, r := range rows {
		if r.Calls != 1 || r.Total != 5 || (r.Dir != "chosen" && r.Dir != "默认本地工作目录") {
			t.Fatal(r)
		}
	}
}

func TestCallerAttributionReplacesExistingCache(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "journal")
	if err := os.WriteFile(path, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	caller := ""
	src := collect.Source{Agent: "Pi", Parse: func(_ string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
		emit(collect.Event{At: 1775088000, ID: "once", Agent: "Pi", Caller: caller, Input: 10, Output: 3})
		return nil
	}}
	check := func(changed bool) {
		t.Helper()
		got, err := s.importFile(ctx, src, path)
		if err != nil || got != changed {
			t.Fatal(got, err)
		}
		rows, err := s.Rows(ctx)
		if err != nil || len(rows) != 1 || rows[0].Agent != "Pi" || rows[0].Total != 13 || rows[0].Calls != 1 {
			t.Fatal(rows, err)
		}
		var stored string
		if err := s.db.QueryRow("SELECT caller FROM events WHERE id='once'").Scan(&stored); err != nil || stored != caller {
			t.Fatal(stored, err)
		}
	}
	check(true)
	src.Resolver = func(string) string { return caller }
	caller = "Orca"
	check(true)
	check(false)
	caller = ""
	check(true)
}

func TestWorkspaceRefreshKeepsTurnDirectories(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "turns")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	src := collect.Source{Agent: "Codex", Parse: func(_ string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
		for i, path := range []string{"/repo", "/worktrees/red", "/other", "/worktrees/blue", "/chat"} {
			emit(collect.Event{At: historyStart().Unix(), ID: fmt.Sprint(i), Agent: "Codex", Dir: path, Input: 1 << i, Output: 1})
		}
		return nil
	}}
	check := func(changed bool, want map[string]int64) {
		t.Helper()
		if got, err := s.importFile(ctx, src, path); err != nil || changed != got {
			t.Fatal(got, err)
		}
		rows, err := s.Rows(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]int64{}
		var calls int64
		for _, r := range rows {
			got[r.Dir] += r.Total
			calls += r.Calls
		}
		if calls != 5 || !maps.Equal(got, want) {
			t.Fatal(calls, got)
		}
	}
	check(true, map[string]int64{"repo": 2, "red": 3, "other": 5, "blue": 9, "chat": 17})
	src.Workspace = func(e collect.Event) string {
		switch e.Dir {
		case "/worktrees/red", "/worktrees/blue":
			return "/repo"
		case "/chat":
			return ""
		}
		return e.Dir
	}
	want := map[string]int64{"repo": 14, "other": 5, "默认本地工作目录": 17}
	check(true, want)
	check(false, want)
	src.WorkspaceStamp = func(string) string { return "updated" }
	src.Workspace = func(e collect.Event) string {
		if e.Dir == "/other" || e.Dir == "/chat" {
			return ""
		}
		return "/repo"
	}
	want = map[string]int64{"repo": 14, "默认本地工作目录": 22}
	check(true, want)
	check(false, want)
}

func TestImportTransactions(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	dir := t.TempDir()
	one := filepath.Join(dir, "one")
	two := filepath.Join(dir, "two")
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	src := collect.Source{Agent: "test", Files: []string{one, two}, Parse: func(path string, r io.Reader, emit func(collect.Event), report func(collect.Quota)) error {
		b, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		emit(collect.Event{At: 1775088000, ID: "shared", Dir: "/private/test/folder", Input: 10, Cached: 8, Output: 1})
		emit(collect.Event{At: 1775088000, ID: "question", Users: 1})
		if len(b) > 1 {
			emit(collect.Event{At: 1775088000, ID: "two", Unsplit: 2})
		}
		report(collect.Quota{ID: "q", At: int64(len(b))})
		if string(b) == "invalid" {
			return errors.New("fail")
		}
		return nil
	}}
	check := func(changed, failed int, total, records int64) {
		t.Helper()
		if !s.begin() || s.begin() {
			t.Fatal("concurrent scan")
		}
		s.scan(ctx, []collect.Source{src})
		status := s.Status().Sources[0]
		if status.Updated != changed || status.Failed != failed {
			t.Fatal(status)
		}
		rows, err := s.Rows(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var got, n int64
		for _, row := range rows {
			got += row.Total
			n += row.Calls
			if strings.Contains(row.Dir, "private") {
				t.Fatal("directory disclosure")
			}
		}
		if got != total || n != records {
			t.Fatal(got, n)
		}
	}
	write(one, "a")
	write(two, "b")
	check(2, 0, 11, 1)
	check(0, 0, 11, 1)
	write(one, "abc")
	check(1, 0, 13, 2)
	write(one, "invalid")
	check(0, 1, 13, 2)
	quotas, err := s.Quotas(ctx)
	if err != nil || len(quotas) != 1 || quotas[0].At != 3 {
		t.Fatal(quotas, err)
	}
	write(one, "x")
	check(1, 0, 11, 1)
	b, err := os.ReadFile(one)
	if err != nil || string(b) != "x" {
		t.Fatal("source modified")
	}
}
func TestOriginAndPreferences(t *testing.T) {
	s := openTest(t)
	host := "127.0.0.1:18321"
	h := s.Handler(host, fstest.MapFS{"index.html": {Data: []byte("OK")}}, func() bool { return true })
	put := func(origin, body string, header bool) int {
		r := httptest.NewRequest("PUT", "http://"+host+"/api/accounts", strings.NewReader(body))
		if header {
			r.Header.Set("X-LeftCue", "1")
		}
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	good := "http://" + host
	body := `{"revision":0,"accounts":[{"id":"a","alias":"test","provider":"Google","type":"subscription","tag":"开发账号","cards":[{"count":1,"expires":1900000000}]}]}`
	if put("http://evil.example", body, true) != 403 || put(good, body, false) != 403 || put(good, "{}", true) != 400 || put(good, body, true) != 200 || put(good, body, true) != 409 {
		t.Fatal("write protection")
	}
	p, err := s.preferences(context.Background())
	if err != nil || len(p.Accounts) != 1 || p.Accounts[0].Tag != "开发账号" {
		t.Fatal(p, err)
	}
	for _, url := range []string{good + "/", good + "/api/state", "http://evil.example/api/state"} {
		r := httptest.NewRequest("GET", url, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if strings.HasPrefix(url, good) != (w.Code == 200) {
			t.Fatal(w.Code)
		}
		if strings.HasSuffix(url, "/api/state") && w.Code == 200 && !strings.Contains(w.Body.String(), "开发账号") {
			t.Fatal("lost data")
		}
	}
}
