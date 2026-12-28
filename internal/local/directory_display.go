package local

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"leftcue/internal/collect"
)

const (
	defaultDir    = "默认本地工作目录"
	deletedDir    = "已删除"
	automationDir = "Grok 自动开发"
)

type directoryPath struct {
	path  string
	local bool // Native journal or verified mapping, never an import alone.
}

type directoryIndex struct {
	paths     *map[string]directoryPath
	chatNames *map[string]string
	missing   *map[string]bool
}

func (s *Store) directoryIndex() directoryIndex {
	return directoryIndex{paths: s.paths.Load(), chatNames: s.chatNames.Load(), missing: s.missing.Load()}
}

// SetChatGPTDirectoryNames publishes a scan-local snapshot. Project renames
// affect labels only and don't require re-importing any usage.
func (s *Store) SetChatGPTDirectoryNames(names map[string]string) {
	old := s.chatNames.Load()
	if (old == nil && len(names) == 0) || (old != nil && maps.Equal(*old, names)) {
		return
	}
	s.rememberPaths(slices.Collect(maps.Keys(names))...)
	copyNames := maps.Clone(names)
	s.chatNames.Store(&copyNames)
}

// On restart, skip journals whose billed directories are already known.
// A stamp checked by this process needs no further work until the file changes.
func (s *Store) needsDirectory(ctx context.Context, key, stamp string, local bool) bool {
	if old, ok := s.resolved.Load(key); ok && old == stamp {
		return false
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT dir_id FROM events
		WHERE file=? AND dir_id<>'' AND dir_id<>? AND (input+output+unsplit>0 OR users>0)`, key, collect.Hash(""))
	if err != nil {
		return false
	}
	defer rows.Close()
	known := s.paths.Load()
	for rows.Next() {
		var id string
		if rows.Scan(&id) != nil {
			return false
		}
		if known == nil || (*known)[id].path == "" || local && !(*known)[id].local {
			return true
		}
	}
	if rows.Err() == nil {
		s.resolved.Store(key, stamp)
	}
	return false
}

func (s *Store) rememberJournal(key, stamp string, events []collect.Event, local bool) {
	paths := make(map[string]bool)
	for _, e := range events {
		if e.Dir != "" && (e.Input+e.Output+e.Unsplit > 0 || e.Users > 0) {
			paths[e.Dir] = true
		}
	}
	s.addPaths(local, slices.Collect(maps.Keys(paths)))
	s.resolved.Store(key, stamp)
}

func (s *Store) rememberPaths(paths ...string) {
	s.addPaths(true, paths)
}

// Only publish immutable snapshots in memory. Imported hints can be shown,
// but cannot authorize filesystem checks or override native evidence.
func (s *Store) addPaths(local bool, paths []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var known, next map[string]directoryPath
	if p := s.paths.Load(); p != nil {
		known = *p
	}
	for _, path := range paths {
		path = strings.TrimRight(path, "/")
		if !filepath.IsAbs(path) || len(path) > 4096 || filepath.Clean(path) != path || !utf8.ValidString(path) || strings.IndexFunc(path, unicode.IsControl) >= 0 {
			continue
		}
		id := collect.Hash(path)
		if prev, ok := known[id]; ok && (prev.local || !local) {
			continue
		}
		if next == nil {
			next = make(map[string]directoryPath, len(known)+1)
			maps.Copy(next, known)
		}
		next[id] = directoryPath{path, local}
	}
	if next != nil {
		s.paths.Store(&next)
	}
}

// Resolve missing directories only after worktree and move projection. The
// stored directory IDs and the numeric fields of each row remain unchanged.
func (d directoryIndex) display(rows []Row) map[string]string {
	hints := map[string]string{}
	if d.paths != nil {
		for id, p := range *d.paths {
			hints[id] = p.path
		}
	}
	var aliases map[string]string
	if d.chatNames != nil {
		aliases = *d.chatNames
	}
	var missing map[string]bool
	if d.missing != nil {
		missing = *d.missing
	}
	return labelDirectories(rows, hints, aliases, missing)
}

// Directory identity is the effective path hash. Visible labels are also used
// as UI filter keys, so choose a unique label across all dates and clients.
func labelDirectories(rows []Row, paths, aliases map[string]string, missing map[string]bool) map[string]string {
	labels := map[string]string{}
	parents := map[string]string{}
	for _, r := range rows {
		id := r.dirID
		if _, ok := labels[id]; ok || id == "" || missing[id] {
			continue
		}
		labels[id] = r.Dir
		path := paths[id]
		if name := aliases[path]; name != "" {
			labels[id] = name
			parents[id] = "ChatGPT"
		} else if path != "" && r.Dir == filepath.Base(path) {
			parents[id] = filepath.Dir(path)
		}
	}
	// Extend only colliding names. A short path can remain as-is when another
	// directory can still show more ancestors. Never merge a real folder into
	// one of the synthetic groups.
	reserved := map[string]bool{defaultDir: true, deletedDir: true, automationDir: true}
	for {
		counts := map[string]int{}
		for _, label := range labels {
			counts[label]++
		}
		more := false
		for id, label := range labels {
			if counts[label] < 2 && !reserved[label] {
				continue
			}
			parent := parents[id]
			if parent == "" || parent == "." || parent == "/" {
				continue
			}
			labels[id] = filepath.Base(parent) + "/" + label
			parents[id] = filepath.Dir(parent)
			more = true
		}
		if !more {
			break
		}
	}
	// A missing journal or two identically named synced projects may leave
	// no usable parent. Never invent a path or let short-hash collisions merge rows.
	counts := map[string]int{}
	for _, label := range labels {
		counts[label]++
	}
	for label, count := range counts {
		if count == 1 && !reserved[label] {
			reserved[label] = true
		}
	}
	pathsByLabel := map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(labels)) {
		label := labels[id]
		if counts[label] > 1 || label == defaultDir || label == deletedDir || label == automationDir {
			base := label + " · " + id[:min(6, len(id))]
			label = base
			for n := 2; reserved[label]; n++ {
				label = base + "-" + strconv.Itoa(n)
			}
			labels[id] = label
			reserved[label] = true
		}
		if path := paths[id]; path != "" {
			pathsByLabel[label] = path
		}
	}
	for i := range rows {
		if missing[rows[i].dirID] {
			rows[i].Dir = deletedDir
		} else if name, ok := labels[rows[i].dirID]; ok {
			rows[i].Dir = name
		}
	}
	return pathsByLabel
}
