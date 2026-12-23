package collect

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChatGPTDirectoryNames(t *testing.T) {
	home := worktreeFixtureDir(t)
	dir := filepath.Join(home, ".codex")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "state_5.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE projects (id TEXT PRIMARY KEY, name TEXT, metadata TEXT);
		CREATE TABLE project_roots (project_id TEXT, path TEXT)`)
	prefix := filepath.Join(dir, ".chatgpt-projects") + "/"
	binding := func(id string) string {
		body, _ := json.Marshal(map[string]string{"projectId": id})
		data, _ := json.Marshal(map[string]string{"codex.chatGptBacking": string(body)})
		return string(data)
	}
	next := 0
	add := func(name, metadata string, roots ...string) {
		t.Helper()
		next++
		id := fmt.Sprint(next)
		exec("INSERT INTO projects VALUES (?, ?, ?)", id, name, metadata)
		for _, root := range roots {
			exec("INSERT INTO project_roots VALUES (?, ?)", id, root)
		}
	}
	// A linked project can have several roots. Other mounts do not rename it.
	add("设计 笔记", binding("g-p-one"), home, prefix+"g-p-one", prefix+"g-p-two")
	add("设计 笔记", binding("g-p-two"), prefix+"g-p-two")
	add("设计 笔记", binding("g-p-two"), prefix+"g-p-two")
	add("普通挂载", "{}", prefix+"g-p-one", prefix+"unbound")
	add("另一个项目", binding("other"), prefix+"g-p-one", prefix+"mismatch")
	add("位置不符", binding("mismatch"), home, prefix+"mismatch/", prefix+"./mismatch", prefix+"MISMATCH")
	for _, name := range []string{"甲", "乙", "甲"} {
		add(name, binding("ambiguous"), prefix+"ambiguous")
	}
	for _, metadata := range []string{
		`{`, `{"codex.chatGptBacking":"{"}`, `{"codex.chatGptBacking":{"projectId":"7"}}`,
		`{"codex.chatGptBacking":"{\"projectId\":7}"}`,
		`{"codex.chatGptBacking":"{\"projectId\":\"7\",\"projectId\":\"other\"}"}`,
		`{"codex.chatGptBacking":"{\"projectId\":\"7\"}","codex.chatGptBacking":null}`,
	} {
		add("无效绑定", metadata, prefix+"7")
	}
	for _, id := range []string{"", ".", "..", "../escape", "a/b", `a\b`, "bad\nid", "bad id", "x\x00y"} {
		add("异常目录", binding(id), prefix+id)
	}
	for i, name := range []string{"", " ", ".", "..", "ChatGPT/伪造", `上级\伪造`, "换\n行", "\u202e隐藏", "\xff", strings.Repeat("x", 256)} {
		id := fmt.Sprintf("bad-name-%d", i)
		add(name, binding(id), prefix+id)
	}
	add("g-p-raw", binding("g-p-raw"), prefix+"g-p-raw")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{prefix + "g-p-one": "设计 笔记", prefix + "g-p-two": "设计 笔记"}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := ChatGPTDirectoryNames(home); !maps.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatal("source database changed")
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatal("unexpected files created")
	}
	writer, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; UPDATE projects SET name='待写入'`); err != nil {
		t.Fatal(err)
	}
	if got := ChatGPTDirectoryNames(home); !maps.Equal(got, want) {
		t.Fatalf("expected checkpointed names, got %v", got)
	}
}

func TestChatGPTDirectoryNamesMissingOrRedirected(t *testing.T) {
	home := worktreeFixtureDir(t)
	dir := filepath.Join(home, ".codex")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		if got := ChatGPTDirectoryNames(home); len(got) != 0 {
			t.Fatalf("unexpected names %v", got)
		}
	}
	path := filepath.Join(dir, "state_5.sqlite")
	check()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("created missing database")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE project_roots (project_id TEXT, path TEXT);
		INSERT INTO project_roots VALUES ('linked', ?)`, filepath.Join(dir, ".chatgpt-projects", "sample")); err != nil {
		t.Fatal(err)
	}
	check()
	if _, err := db.Exec(`CREATE VIEW projects AS SELECT 'linked' AS id, '伪造' AS name,
		'{"codex.chatGptBacking":"{\"projectId\":\"sample\"}"}' AS metadata`); err != nil {
		t.Fatal(err)
	}
	check()
	if _, err := db.Exec(`CREATE TABLE materialized AS SELECT * FROM projects;
		DROP VIEW projects; ALTER TABLE materialized RENAME TO projects`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if len(ChatGPTDirectoryNames(home)) != 1 {
		t.Fatal("expected real table to supply a binding")
	}
	for _, source := range []string{path, dir} {
		if err := os.Rename(source, source+".real"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(source+".real", source); err != nil {
			t.Fatal(err)
		}
		check()
		if err := os.Remove(source); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(source+".real", source); err != nil {
			t.Fatal(err)
		}
	}
}
