package local

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	activityWindow  = 5 * time.Minute
	journalLifetime = 30 * time.Minute // one normal collection interval
	maxJournals     = 16
)

// Billing routes, never agent names or model names, determine which account
// reader might need refreshing. An unsupported API must not wake a subscription.
func activitySource(provider string) string {
	switch provider {
	case "ChatGPT 订阅":
		return "codex"
	case "Google 订阅":
		return "agy"
	case "Cursor 订阅", "Grok 订阅":
		return "cursor"
	case "DeepSeek API":
		return "deepseek"
	case "Gemini API":
		return "gemini"
	case "智谱 API":
		return "bigmodel"
	}
	return ""
}

const recentProviders = `SELECT DISTINCT ` + effectiveProviderSQL + `
 FROM events e LEFT JOIN cursor_switch cs ON cs.id=1
 WHERE e.ts>? AND e.ts<=? AND input+output+unsplit>0`

// activeSources is only a scheduling hint. Do not read the multi-table
// accounting views: duplicate observations are immaterial to a presence test.
func (s *Store) activeSources(now time.Time) map[string]bool {
	active := make(map[string]bool)
	if s.Status().CacheOnly {
		return active
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	rows, err := s.reader.QueryContext(ctx, recentProviders, now.Add(-activityWindow).Unix(), now.Unix())
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var provider string
			if rows.Scan(&provider) == nil {
				if source := activitySource(provider); source != "" {
					active[source] = true
				}
			}
		}
	}
	s.activity.growth(now, active)
	return active
}

type watchedJournal struct {
	info   os.FileInfo
	source string
	until  time.Time
	grew   time.Time
}

type journalActivity struct {
	mu    sync.Mutex
	files map[string]watchedJournal
}

// Rebuild references as part of existing collection, including unchanged
// journals on restart. The file key in SQLite remains a hash. Never watch
// exports, compressed archives, databases or multi-provider journals.
func (s *Store) trackJournal(ctx context.Context, agent, path, key string, info os.FileInfo) {
	switch agent {
	case "Codex", "Pi", "Gemini CLI", "DeepSeek Harness":
	default:
		return
	}
	if filepath.Ext(path) != ".jsonl" {
		return
	}
	a := &s.activity
	a.mu.Lock()
	delete(a.files, path)
	a.mu.Unlock()
	now := time.Now()
	if info.ModTime().After(now) || now.Sub(info.ModTime()) >= journalLifetime {
		return
	}
	var first, last string
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT MIN(provider), MAX(provider), MAX(ts) FROM events
		WHERE file=? AND input+output+unsplit>0`, key).Scan(&first, &last, &at)
	source := activitySource(first)
	if err != nil || first != last || source == "" || at > now.Unix() || at <= now.Add(-journalLifetime).Unix() {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.files == nil {
		a.files = make(map[string]watchedJournal)
	}
	// Appends alone cannot renew a provider attribution indefinitely.
	a.files[path] = watchedJournal{info: info, source: source, until: time.Unix(at, 0).Add(journalLifetime)}
	if len(a.files) > maxJournals {
		oldest := path
		for candidate, file := range a.files {
			if file.info.ModTime().Before(a.files[oldest].info.ModTime()) {
				oldest = candidate
			}
		}
		delete(a.files, oldest)
	}
}

func (a *journalActivity) growth(now time.Time, active map[string]bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for path, file := range a.files {
		if !now.Before(file.until) {
			delete(a.files, path)
			continue
		}
		prev := file.info
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, prev) || info.Size() < prev.Size() ||
			info.ModTime().After(now) || info.ModTime().Before(prev.ModTime()) {
			delete(a.files, path)
			continue
		}
		if info.Size() > prev.Size() && info.ModTime().After(prev.ModTime()) {
			file.grew = info.ModTime()
		}
		file.info = info
		a.files[path] = file
		if !file.grew.After(now) && now.Sub(file.grew) < activityWindow {
			active[file.source] = true
		}
	}
}
