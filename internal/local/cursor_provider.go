package local

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"
)

// CursorSwitch preserves the user's local date or minute precision for editing.
type CursorSwitch struct {
	At      string `json:"at"`
	BuildAt string `json:"buildAt"`
}

func (s *Store) cursorSwitch(ctx context.Context) (CursorSwitch, error) {
	var v CursorSwitch
	err := s.db.QueryRowContext(ctx, "SELECT at_text,build_at FROM cursor_switch WHERE id=1").Scan(&v.At, &v.BuildAt)
	return v, err
}

// A NULL cutoff leaves that dimension untouched. Interpret both boundaries
// in Beijing time even when the system time zone or the browser changes.
func cursorCutoff(at string) (sql.NullInt64, bool) {
	if at == "" {
		return sql.NullInt64{}, true
	}
	layout := "2006-01-02T15:04"
	if len(at) == len(time.DateOnly) {
		layout = time.DateOnly
	}
	t, err := time.ParseInLocation(layout, at, time.FixedZone("UTC+8", 8*3600))
	if err != nil || t.Year() == 0 || t.Format(layout) != at {
		return sql.NullInt64{}, false
	}
	return sql.NullInt64{Int64: t.Unix(), Valid: true}, true
}

func (s *Store) writeCursorSwitch(w http.ResponseWriter, r *http.Request) {
	if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "application/json" {
		http.Error(w, "需要 JSON", http.StatusUnsupportedMediaType)
		return
	}
	// An omitted or null value must never silently clear a saved switch.
	var req struct {
		At      *string `json:"at"`
		BuildAt *string `json:"buildAt"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil || !errors.Is(d.Decode(&struct{}{}), io.EOF) || req.At == nil || req.BuildAt == nil {
		http.Error(w, "请提供订阅和 Agent 的切换时间", http.StatusBadRequest)
		return
	}

	v := CursorSwitch{At: *req.At, BuildAt: *req.BuildAt}
	cutoff, ok := cursorCutoff(v.At)
	build, buildOK := cursorCutoff(v.BuildAt)
	if !ok || !buildOK {
		http.Error(w, "请按北京时间填写 YYYY-MM-DD 或 YYYY-MM-DDTHH:mm", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	tx, before, err := s.beginUsage(ctx)
	if err == nil {
		defer tx.Rollback()
		_, err = tx.ExecContext(ctx, `UPDATE cursor_switch SET
			at_text=?1,cutoff=?2,build_at=?3,build_cutoff=?4 WHERE id=1 AND (at_text<>?1 OR build_at<>?3)`, v.At, cutoff, v.BuildAt, build)
		if err == nil {
			err = commitUsage(ctx, tx, before)
		}
	}
	if err != nil {
		http.Error(w, "保存切换时间失败", http.StatusInternalServerError)
		return
	}
	s.updateHours(r.Context())
	reply(w, v, nil)
}
