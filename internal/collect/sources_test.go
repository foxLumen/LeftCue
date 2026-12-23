package collect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceDirectories(t *testing.T) {
	home := worktreeFixtureDir(t)
	scratch := filepath.Join(home, "Documents/Codex/2026-12-01/notes")
	main := filepath.Join(home, "repo")
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(map[string]any{
		"electron-owner-value:thread-projectless-output-directories:example": map[string]string{
			"one": filepath.Join(scratch, "outputs"),
			"two": filepath.Join(main, "outputs"),
		},
	})
	if err := os.WriteFile(filepath.Join(home, ".codex", ".codex-global-state.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"red", "blue"} {
		dir := filepath.Join(home, "worktrees", name)
		admin := filepath.Join(main, ".git/worktrees", name)
		for _, p := range []string{dir, admin} {
			if err := os.MkdirAll(p, 0700); err != nil {
				t.Fatal(err)
			}
		}
		for p, v := range map[string]string{
			filepath.Join(dir, ".git"):        "gitdir: " + admin,
			filepath.Join(admin, "gitdir"):    filepath.Join(dir, ".git"),
			filepath.Join(admin, "commondir"): "../..",
		} {
			if err := os.WriteFile(p, []byte(v+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, src := range Discover(home, t.TempDir()) {
		if src.Agent == "Cursor" || src.Agent == GrokExport || src.Agent == grokAPIProvider {
			continue
		}
		for _, name := range []string{"red", "blue"} {
			e := Event{Agent: src.Agent, Dir: filepath.Join(home, "worktrees", name)}
			if got := src.Workspace(e); got != main {
				t.Fatalf("%s did not resolve linked worktree", src.Agent)
			}
		}
	}
	resolve := workspaceResolver(home, projectlessDirs(home))
	for _, tc := range []struct{ agent, thread, path, want string }{
		{"Codex", "one", scratch, ""},
		{"ChatGPT Work", "one", scratch, ""},
		{"Codex", "one", main, main},
		{"Codex", "two", main, main},
		{"Codex", "two", scratch, scratch},
		{"Pi", "one", scratch, scratch},
		{"Codex", "one", filepath.Join(main, "src"), filepath.Join(main, "src")},
	} {
		if got := resolve(Event{Agent: tc.agent, Session: Hash("codex", tc.thread), Dir: tc.path}); got != tc.want {
			t.Errorf("%v got %s", tc, got)
		}
	}
}

func TestChatDirectoryStamp(t *testing.T) {
	home := worktreeFixtureDir(t)
	root := filepath.Join(home, ".codex")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	stamps := func() (string, string, string) {
		var one, two, work string
		for _, src := range Discover(home, t.TempDir()) {
			switch src.Agent {
			case "Codex":
				one = src.WorkspaceStamp("one.jsonl.zst")
				two = src.WorkspaceStamp("two.jsonl")
			case "ChatGPT Work":
				work = src.WorkspaceStamp("state_5.sqlite")
			}
		}
		return one, two, work
	}
	a, b, c := stamps()
	data, _ := json.Marshal(map[string]any{
		"electron-owner-value:thread-projectless-output-directories:example": map[string]string{
			"one": filepath.Join(home, "Documents/Codex/2026-12-01/notes/outputs"),
		},
	})
	if err := os.WriteFile(filepath.Join(root, ".codex-global-state.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	x, y, z := stamps()
	if a == x || b != y || c == z {
		t.Fatal("only the affected rollout and thread summary should refresh")
	}
}
