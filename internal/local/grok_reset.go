package local

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"leftcue/internal/collect"
)

type grokResetInput struct {
	ID, Email, ResetDayUTC, Clock string
}

// A missing clock must not behave like an explicit request to clear it.
// Require exactly four separately named string fields, each once.
func (v *grokResetInput) decode(r io.Reader) bool {
	fields := map[string]*string{
		"id": &v.ID, "email": &v.Email, "resetDayUTC": &v.ResetDayUTC, "clock": &v.Clock,
	}
	if decodeStringFields(r, fields) != 4 {
		return false
	}
	if !strings.HasPrefix(v.ID, "cursor-") || !detectedID.MatchString(v.ID) || v.Email == "" ||
		strings.Contains(v.Email, "*") || !collect.ValidEmail(v.Email) {
		return false
	}
	if _, err := time.Parse(time.DateOnly, v.ResetDayUTC); err != nil {
		return false
	}
	if v.Clock == "" {
		return true
	}
	_, _, ok := v.parseReset()
	return ok
}

// The clock format determines the precision. Do not accept a precision field
// from the client, or treat an explicit HH:mm:00 as an estimated minute.
func (v grokResetInput) parseReset() (time.Time, string, bool) {
	layout, precision := time.DateTime, ""
	switch len(v.Clock) {
	case len("15:04"):
		layout, precision = time.DateOnly+" 15:04", "minute"
	case len("15:04:05.000"):
		layout = time.DateTime + ".000"
	}
	utc := v.ResetDayUTC + " " + v.Clock
	at, err := time.Parse(layout, utc)
	return at, precision, err == nil && at.Format(layout) == utc
}

func (q *QuotaSync) changeGrokReset(w http.ResponseWriter, r *http.Request) {
	if q == nil || q.ctx.Err() != nil || q.store.Status().CacheOnly {
		http.Error(w, "当前无法核对账号", http.StatusConflict)
		return
	}
	if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "application/json" {
		http.Error(w, "需要 JSON", http.StatusUnsupportedMediaType)
		return
	}
	var v grokResetInput
	if !v.decode(http.MaxBytesReader(w, r.Body, 2048)) {
		http.Error(w, "请检查账号、重置日期和 UTC 时间", http.StatusBadRequest)
		return
	}
	err := q.store.setGrokReset(r.Context(), v, q.now())
	if errors.Is(err, errSubscriptionMismatch) || errors.Is(err, errGrokLimits) {
		http.Error(w, "无法修改重置时间，请刷新后核对账号、重置日和 UTC 时间", http.StatusConflict)
		return
	}
	reply(w, map[string]bool{"ok": err == nil}, err)
}

func (s *Store) setGrokReset(ctx context.Context, v grokResetInput, now time.Time) error {
	return s.editGrokQuota(ctx, v.Email, now, func(q *collect.Quota) error {
		l, ok := storedGrokWindow(*q)
		if !ok || q.ID != v.ID || v.ResetDayUTC == "" || l.ResetDayUTC != v.ResetDayUTC ||
			l.ResetDayUTC < now.UTC().Format(time.DateOnly) || l.Reset != 0 && (!l.ResetManual || !grokResetInstant(l).After(now)) {
			return errGrokLimits
		}
		l.Reset, l.ResetAtMs, l.ResetManual, l.ResetPrecision = 0, 0, false, ""
		if v.Clock != "" {
			at, precision, ok := v.parseReset()
			if !ok || !at.After(now) || at.After(now.Add(8*24*time.Hour)) {
				return errGrokLimits
			}
			l.Reset, l.ResetManual, l.ResetPrecision = at.Unix(), true, precision
			if len(v.Clock) == len("15:04:05.000") {
				l.ResetAtMs = at.UnixMilli()
			}
		}
		q.Limits[0] = l
		return nil
	})
}
