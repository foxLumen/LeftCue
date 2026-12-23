package local

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"mime"
	"net/http"
	"slices"
	"sort"
	"time"

	"leftcue/internal/collect"
)

// A stable origin for hourly buckets, independent of the user's first
// import. Align the bucket grid to local hours, including fractional zones.
func hourEpoch() int64 {
	_, offset := time.Now().Zone()
	return -int64((offset%3600 + 3600) % 3600)
}

func calendarDay(t time.Time) int {
	y, m, d := t.Date()
	return int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

func firstDay(rows []Row, now int64) int {
	if len(rows) > 0 {
		return rows[0].Day
	}
	return calendarDay(time.Unix(now, 0)) - 6
}

// Inclusive local civil days. The stored plan stays open across restarts.
type dayRange struct {
	First int `json:"first"`
	Last  int `json:"last"`
}
type historyRanges []dayRange

const forever = 1 << 30

// Bound each limited scan by the local day without changing the stored plan.
// Legacy and explicit all-history imports retain their unrestricted behavior.
func (h historyRanges) forScan(today int) historyRanges {
	if len(h) == 0 || h.covers(dayRange{0, forever}) {
		return h
	}
	out := slices.Clone(h)
	for i := range out {
		out[i].Last = min(out[i].Last, today)
	}
	return out
}

func (h historyRanges) covers(r dayRange) bool {
	for _, span := range h {
		if span.First <= r.First && r.Last <= span.Last {
			return true
		}
	}
	return false
}
func (h historyRanges) include(r dayRange) historyRanges {
	out := make(historyRanges, 0, len(h)+1)
	for _, span := range h {
		switch {
		case span.Last+1 < r.First:
			out = append(out, span)
		case r.Last+1 < span.First:
			out = append(out, r)
			r = span
		default:
			r = dayRange{min(span.First, r.First), max(span.Last, r.Last)}
		}
	}
	return append(out, r)
}

const historySchema = `
CREATE TABLE IF NOT EXISTS history_plan (
    id INTEGER PRIMARY KEY CHECK(id=1), wanted TEXT NOT NULL, completed TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS history_skips (
    file TEXT PRIMARY KEY, days TEXT NOT NULL
);`

func (s *Store) initHistory(now time.Time) error {
	fresh, _ := json.Marshal(historyRanges{{calendarDay(now) - 6, forever}})
	all, _ := json.Marshal(historyRanges{{0, forever}})
	// A pre-upgrade store has already scanned without a date filter.
	// Never apply the fresh-install predicate to retained data.
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO history_plan
      SELECT 1,CASE WHEN legacy THEN ?1 ELSE ?2 END,CASE WHEN legacy THEN ?1 ELSE '[]' END
      FROM (SELECT EXISTS(SELECT 1 FROM events) OR EXISTS(SELECT 1 FROM files) AS legacy)`, string(all), string(fresh)); err != nil {
		return err
	}
	var wanted, completed string
	if err := s.db.QueryRow("SELECT wanted,completed FROM history_plan").Scan(&wanted, &completed); err != nil {
		return err
	}
	if json.Unmarshal([]byte(wanted), &s.wanted) != nil || len(s.wanted) == 0 ||
		json.Unmarshal([]byte(completed), &s.status.History) != nil {
		return errors.New("历史采集范围无效")
	}
	return nil
}

// Completed ranges are published only after the scan. A request arriving
// mid-scan extends the next pass without launching a competing importer.
func (s *Store) historyHandler(refresh func() bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct{ First, Last *int }
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256))
		dec.DisallowUnknownFields()
		today := calendarDay(time.Now())
		if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" || dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF || in.First == nil || in.Last == nil || *in.First < 0 || *in.First > *in.Last || *in.Last > today {
			http.Error(w, "请选择有效的历史日期", 400)
			return
		}
		span := dayRange{*in.First, *in.Last}
		s.mu.Lock()
		if s.status.CacheOnly {
			s.mu.Unlock()
			http.Error(w, "仅查看缓存时无法补充历史", 403)
			return
		}
		done := s.status.History.covers(span)
		if !s.wanted.covers(span) {
			next := s.wanted.include(span)
			encoded, _ := json.Marshal(next)
			if _, err := s.db.ExecContext(r.Context(), "UPDATE history_plan SET wanted=?", string(encoded)); err != nil {
				s.mu.Unlock()
				http.Error(w, "无法保存历史采集进度", 500)
				return
			}
			s.wanted = next
		}
		start := !done && !s.status.Running
		if !done {
			s.status.Backfill = true
		}
		s.mu.Unlock()
		if start {
			refresh()
		}
		reply(w, s.Status(), nil)
	}
}

// Remember the absolute boundaries of each skipped local day, not the
// events. A different time zone can split that day across two new dates.
type skippedDays map[int64]int64 // local midnight -> next midnight (exclusive)

func (days skippedDays) skip(h historyRanges, ts int64) bool {
	if len(h) == 0 || len(h) == 1 && h[0] == (dayRange{0, forever}) {
		return false
	}
	t := time.Unix(ts, 0)
	d := calendarDay(t)
	if h.covers(dayRange{d, d}) {
		return false
	}
	y, m, day := t.Date()
	midnight := time.Date(y, m, day, 0, 0, 0, 0, t.Location())
	if _, ok := days[midnight.Unix()]; !ok {
		days[midnight.Unix()] = time.Date(y, m, day+1, 0, 0, 0, 0, t.Location()).Unix()
	}
	return true
}

func (days skippedDays) intersects(h historyRanges) bool {
	for start, end := range days {
		first, last := calendarDay(time.Unix(start, 0)), calendarDay(time.Unix(end-1, 0))
		if len(h) == 0 || slices.ContainsFunc(h, func(r dayRange) bool { return first <= r.Last && last >= r.First }) {
			return true
		}
	}
	return false
}

// A replay of an unchanged CSV only needs previously omitted rows. Match
// the original intervals before applying the new local date selection.
func (days skippedDays) containsTime() func(int64) bool {
	starts := slices.Sorted(maps.Keys(days))
	return func(ts int64) bool {
		i := sort.Search(len(starts), func(i int) bool { return starts[i] > ts })
		return i > 0 && ts < days[starts[i-1]]
	}
}

func (days skippedDays) save(ctx context.Context, tx *sql.Tx, key string) error {
	if len(days) == 0 {
		_, err := tx.ExecContext(ctx, "DELETE FROM history_skips WHERE file=?", key)
		return err
	}
	raw, _ := json.Marshal(days)
	_, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO history_skips VALUES(?,?)", key, string(raw))
	return err
}

// Discovery can return an empty list when the original directory is
// unavailable. Do not publish a successful backfill over known gaps.
func (s *Store) completeHistory(ctx context.Context, ranges historyRanges) error {
	rows, err := s.reader.QueryContext(ctx, `SELECT days FROM history_skips JOIN files USING(file) WHERE agent=?`, collect.GrokExport)
	if err != nil {
		return err
	}
	defer rows.Close()
	active := ranges.forScan(calendarDay(time.Now()))
	for rows.Next() {
		var data string
		var days skippedDays
		if err := rows.Scan(&data); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(data), &days); err != nil {
			return err
		}
		if days.intersects(active) {
			return errors.New("Grok 归档仍有未补齐的日期")
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	encoded, _ := json.Marshal(ranges)
	_, err = s.db.ExecContext(ctx, "UPDATE history_plan SET completed=?", string(encoded))
	return err
}

func (s *Store) finishScan(ctx context.Context, ranges historyRanges) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() == nil {
		if !slices.Equal(s.wanted, ranges) {
			s.resetScan()
			return true
		}
		if !slices.Equal(s.status.History, ranges) && !slices.ContainsFunc(s.status.Sources, func(src SourceStatus) bool { return src.Failed > 0 }) {
			if err := s.completeHistory(ctx, ranges); err == nil {
				s.status.History = ranges
			} else {
				s.status.Sources = append(s.status.Sources, SourceStatus{Agent: "历史采集", Failed: 1})
			}
		}
		s.scanFinished = time.Now()
		s.status.Last = s.scanFinished.Unix()
	}
	if s.scanDone != nil {
		close(s.scanDone)
		s.scanDone = nil
	}
	s.status.Running = false
	s.status.Backfill = false
	return false
}
