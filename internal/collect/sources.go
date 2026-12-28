package collect

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

func Discover(home, dataDir string, archives ...string) []Source {
	var all []Source
	for _, fn := range []func(string) []Source{Pi, DSH, Gemini, Codex, Antigravity} {
		all = append(all, fn(home)...)
	}
	// A completed Pi command can be the only copy when --no-session
	// suppressed the native journal. Revisit a changed history, retaining
	// older receipts as the caller rotates its local database.
	if dir := sessionDir(home, ".codex"); dir != "" {
		path := filepath.Join(dir, "thread_history_1.sqlite")
		if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() {
			stamp := piCallerStamp(dir)
			all = append(all, Source{Agent: "Pi", Files: []string{path}, ReceiptsOnly: true,
				Resolver: func(string) string { return stamp },
				Incremental: func(_ string, _ io.Reader, c *Checkpoint, emit func(Event), _ func(Quota)) error {
					return resumePiReceipts(home, c, emit)
				},
				Parse: func(_ string, _ io.Reader, emit func(Event), _ func(Quota)) error {
					return resumePiReceipts(home, nil, emit)
				},
			})
		}
	}
	chatDirs := projectlessDirs(home)
	resolve := workspaceResolver(home, chatDirs)
	for i := range all {
		if all[i].ReceiptsOnly {
			continue
		}
		all[i].Workspace = resolve
		switch all[i].Agent {
		case "Codex":
			all[i].WorkspaceStamp = func(path string) string {
				return Hash(chatDirs[Hash("codex", rolloutThread(path))])
			}
		case "ChatGPT Work":
			// All fallback summaries share a single database.
			data, _ := json.Marshal(chatDirs)
			stamp := Hash(string(data))
			all[i].WorkspaceStamp = func(string) string { return stamp }
		}
	}
	// Imported receipts do not authorize visiting arbitrary local paths.
	all = append(all, CursorImports(dataDir)...)
	all = append(all, GrokAPI(home, dataDir)...)
	return append(all, GrokImports(dataDir, archives...))
}

// Each scan has its own cache, shared by the journal adapters. A workspace
// discovered in one client can subsequently be opened by another client.
func workspaceResolver(home string, chatDirs map[string]string) func(Event) string {
	history := antigravityWorktrees(home, linkedWorktreeRoot)
	attachments := codexWorktrees(home)
	var cache sync.Map
	return func(e Event) string {
		path := strings.TrimRight(e.Dir, "/")
		if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return e.Dir
		}
		if (e.Agent == "Codex" || e.Agent == "ChatGPT Work") && chatDirs[e.Session] == path {
			return ""
		}
		if v, ok := cache.Load(path); ok {
			return v.(string)
		}
		root := linkedWorktreeRoot(path)
		if root == "" {
			a, b := history[path], attachments[path]
			switch {
			case a != "" && (b == "" || b == a):
				root = a
			case a == "" && b != "":
				root = b
			default:
				root = path
			}
		}
		cache.Store(path, root)
		return root
	}
}

// A projectless thread can still have a user-selected directory. Match the
// generated output location, thread and current cwd, not sidebar membership.
func projectlessDirs(home string) map[string]string {
	dir := sessionDir(home, ".codex")
	var state map[string]json.RawMessage
	if dir == "" || readCatalogJSON(filepath.Join(dir, ".codex-global-state.json"), &state) != nil {
		return nil
	}
	dirs := map[string]string{}
	for key, raw := range state {
		if !strings.HasPrefix(key, "electron-owner-value:thread-projectless-output-directories:") {
			continue
		}
		var entries map[string]string
		if json.Unmarshal(raw, &entries) != nil {
			continue
		}
		for thread, output := range entries {
			path := filepath.Dir(output)
			date := filepath.Dir(path)
			if thread == "" || filepath.Base(output) != "outputs" || filepath.Dir(date) != filepath.Join(home, "Documents", "Codex") {
				continue
			}
			if _, err := time.Parse(time.DateOnly, filepath.Base(date)); err != nil {
				continue
			}
			id := Hash("codex", thread)
			if prev, ok := dirs[id]; ok && prev != path {
				path = ""
			}
			dirs[id] = path
		}
	}
	return dirs
}

const GrokExport = "Grok CSV"

// Read only explicit local export directories, never Downloads or browser data.
func GrokImports(dataDir string, archives ...string) Source {
	src := Source{Agent: GrokExport, Parse: func(_ string, r io.Reader, emit func(Event), _ func(Quota)) error {
		return ParseGrokCSV(r, emit)
	}}
	seen := map[string]bool{}
	for _, root := range append([]string{sessionDir(dataDir, "imports", "grok")}, archives...) {
		if root == "" {
			continue
		}
		root, err := filepath.Abs(root)
		if err != nil || seen[root] {
			continue
		}
		seen[root] = true
		paths, _ := GrokFiles(root)
		src.Files = append(src.Files, paths...)
	}
	return src
}

// GrokFiles lists regular exports in exactly one directory. A one-shot
// import must not discover agent journals or traverse other import roots.
func GrokFiles(root string) ([]string, error) {
	if root == "" {
		return nil, os.ErrInvalid
	}
	dir, err := filepath.Abs(root)
	if err != nil || sessionDir(filepath.Dir(dir), filepath.Base(dir)) == "" {
		return nil, os.ErrInvalid
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, f := range files {
		if f.Type().IsRegular() && !strings.HasPrefix(f.Name(), ".") && strings.EqualFold(filepath.Ext(f.Name()), ".csv") {
			paths = append(paths, filepath.Join(dir, f.Name()))
		}
	}
	return paths, nil
}
