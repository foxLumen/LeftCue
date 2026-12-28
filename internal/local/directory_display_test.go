package local

import (
	"encoding/json"
	"io"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"leftcue/internal/collect"
)

func TestDirectoryLabels(t *testing.T) {
	const synced = "/fake/.codex/.chatgpt-projects/one"
	const tool = "/fake/.codex/.chatgpt-projects/two"
	hints := map[string]string{}
	names := map[string]string{synced: "闲聊", tool: "工具"}
	cases := []struct{ path, label string }{
		{"/Documents/闲聊", "Documents/闲聊"},
		{"/Documents/ChatGPT/闲聊", "Documents/ChatGPT/闲聊"},
		{synced, "ChatGPT/闲聊"}, {tool, "工具"},
		{"/src/team/demo", "src/team/demo"}, {"/old/team/demo", "old/team/demo"},
		{"/src/已删除", "src/已删除"}, {"/src/repo", "repo"}, {"/src/repo", "repo"},
	}
	rows := []Row{{Dir: "已删除"}, {Dir: "默认本地工作目录"}, {Dir: "Grok 自动开发"}}
	want := map[string]string{}
	for _, tc := range cases {
		base, id := directoryIdentity(tc.path)
		hints[id] = tc.path
		rows = append(rows, Row{Dir: base, dirID: id, Calls: 1, Total: 7})
		want[tc.label] = tc.path
	}
	got := labelDirectories(rows, hints, names, nil)
	if !maps.Equal(got, want) {
		t.Fatalf("path hints: %v", got)
	}
	for i, r := range rows[3:] {
		if r.Dir != cases[i].label || r.Calls != 1 || r.Total != 7 || r.dirID != collect.Hash(cases[i].path) {
			t.Fatal(r)
		}
	}
	if rows[0].Dir != "已删除" {
		t.Fatal(rows[0])
	}
}

func TestDirectoryPathBackfill(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	log := filepath.Join(dir, "journal")
	if err := os.WriteFile(log, []byte("example"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	const cwd = "/private/example/.codex/.chatgpt-projects/abc"
	const name = "测试目录"
	parses := 0
	src := collect.Source{Agent: "Codex", Workspace: func(e collect.Event) string { return e.Dir }, Parse: func(_ string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
		parses++
		emit(collect.Event{ID: "a", At: historyStart().Unix(), Dir: cwd, Input: 5, Model: "demo"})
		emit(collect.Event{ID: "b", At: historyStart().Unix(), Input: 7})
		return nil
	}}
	ingest := func(want bool) {
		t.Helper()
		if changed, err := s.importFile(ctx, src, log); err != nil || changed != want {
			t.Fatalf("changed %v, err %v", changed, err)
		}
	}
	ingest(true)
	// Even if a cached receipt differs from a fresh parse, its contents and
	// order must survive both startup and subsequent refreshes.
	if _, err = s.db.Exec("UPDATE events SET input=23,rowid=150 WHERE id='a'"); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.paths.Load() != nil {
		t.Fatal("unexpected path hints before discovery")
	}
	ingest(false)
	ingest(false)
	if parses != 2 {
		t.Fatal("expected one cold read", parses)
	}
	var input, rowID int
	if err = s.db.QueryRow("SELECT input,rowid FROM events WHERE id='a'").Scan(&input, &rowID); err != nil || input != 23 || rowID != 150 {
		t.Fatal(err, input, rowID)
	}
	check := func(label string) {
		t.Helper()
		w := httptest.NewRecorder()
		s.Handler(grokTestHost, fstest.MapFS{}, nil).ServeHTTP(w, httptest.NewRequest("GET", grokTestOrigin+"/api/state", nil))
		var state struct {
			Rows           []Row
			DirectoryPaths map[string]string
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &state) != nil || len(state.Rows) != 2 || len(state.DirectoryPaths) != 1 || state.DirectoryPaths[label] != cwd {
			t.Fatalf("unexpected paths %v, HTTP %d", state.DirectoryPaths, w.Code)
		}
		total := int64(0)
		for _, r := range state.Rows {
			total += r.Total
			if r.Total == 23 && r.Dir != label {
				t.Fatal(r.Dir)
			}
		}
		if total != 30 {
			t.Fatal(total)
		}
	}
	check("ChatGPT 项目")
	s.SetChatGPTDirectoryNames(map[string]string{cwd: name})
	check(name)
	s.SetChatGPTDirectoryNames(map[string]string{cwd: "重命名"})
	check("重命名")
	s.SetChatGPTDirectoryNames(nil)
	check("ChatGPT 项目")
}

func TestQuestionDirectoryHints(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	e := collect.Event{Agent: "Pi", ID: "early", Session: "example", At: historyStart().Unix(), Users: 1, Dir: "/workspace/first/project"}
	tx, n, err := s.beginUsage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := insertEvents(ctx, tx, "journal", []collect.Event{e}); err != nil {
		t.Fatal(err)
	}
	if err := commitUsage(ctx, tx, n); err != nil {
		t.Fatal(err)
	}
	if !s.needsDirectory(ctx, "journal", "a", true) {
		t.Fatal("missed question-only directory at startup")
	}
	s.rememberJournal("journal", "a", []collect.Event{e}, true)
	rows, err := s.Rows(ctx)
	if err != nil || len(rows) != 1 || rows[0].Calls != 0 || s.directoryIndex().display(rows)["project"] != e.Dir {
		t.Fatalf("missing hint for %v: %v", rows, err)
	}
	j := journalRead{next: &journalProgress{Paths: map[string]bool{}}}
	j.diff([]collect.Event{e})
	if !j.next.Paths[e.Dir] {
		t.Fatal("missing question-only incremental path")
	}
}
