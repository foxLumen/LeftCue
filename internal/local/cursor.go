package local

import (
	"context"
	"mime"
	"net/http"
	"time"

	"leftcue/internal/collect"
)

// Import only normalized events. No filename, local path or raw CSV is
// persisted. Each selected file appends to the same idempotent event set.
func (s *Store) importCursor(w http.ResponseWriter, r *http.Request) {
	if s.Status().CacheOnly {
		http.Error(w, "仅查看缓存时无法导入", http.StatusForbidden)
		return
	}
	if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "text/csv" {
		http.Error(w, "请选择 CSV 文件", http.StatusUnsupportedMediaType)
		return
	}
	if r.ContentLength > collect.MaxCursorBytes {
		http.Error(w, "CSV 文件不能超过 8 MB", http.StatusRequestEntityTooLarge)
		return
	}
	if !s.upload.TryLock() {
		http.Error(w, "已有导入任务，请稍后再试", http.StatusConflict)
		return
	}
	defer s.upload.Unlock()
	var events []collect.Event
	err := collect.ParseCursorCSV("", r.Body, func(e collect.Event) { events = append(events, e) }, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	added, err := s.appendCursor(r.Context(), events)
	if err != nil {
		http.Error(w, "未能保存 Cursor 用量", http.StatusInternalServerError)
		return
	}
	s.updateHours(r.Context())
	s.mu.Lock()
	s.status.Last = time.Now().Unix()
	s.mu.Unlock()
	reply(w, map[string]int{"added": added, "records": len(events)}, nil)
}

func (s *Store) appendCursor(ctx context.Context, events []collect.Event) (int, error) {
	tx, changes, err := s.beginUsage(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	// Count distinct IDs across uploads and local export files, including
	// overlapping periods. A repeated upload reports no new usage.
	const count = `SELECT COUNT(DISTINCT id) FROM events WHERE agent='Cursor'
		AND input+output+unsplit>0 AND id NOT IN (SELECT csv_id FROM cursor_overlap)`
	var before, after int
	if err = tx.QueryRowContext(ctx, count).Scan(&before); err != nil {
		return 0, err
	}
	if err = insertEvents(ctx, tx, "cursor-import", events); err != nil {
		return 0, err
	}
	if err = tx.QueryRowContext(ctx, count).Scan(&after); err != nil {
		return 0, err
	}
	return after - before, commitUsage(ctx, tx, changes)
}
