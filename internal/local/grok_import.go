package local

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"
	"time"

	"leftcue/internal/collect"
)

type grokRow struct {
	agent, model                      string
	at, input, cached, output         int64
	readKnown, writeKnown, plainKnown bool
	write, plain                      int64
}

var errReceiptConflict = errors.New("同一计费条目的用量不一致")

// ImportGrokArchive keeps a local original for later limited-history scans.
func (s *Store) ImportGrokArchive(ctx context.Context, dir string) (int, error) {
	if s.Status().CacheOnly {
		return 0, errors.New("仅查看缓存时无法导入")
	}
	paths, err := collect.GrokFiles(dir)
	if err != nil {
		return 0, errors.New("无法读取 Grok 归档目录")
	}
	updated := 0
	var failed bool
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return updated, err
		}
		ranges := s.wantedHistory().forScan(calendarDay(time.Now()))
		created := false
		if !ranges.covers(dayRange{0, forever}) {
			path, created, err = s.localGrokOriginal(path)
			if err != nil {
				failed = true
				continue
			}
		}
		changed, err := s.importRange(ctx, collect.Source{Agent: collect.GrokExport}, path, ranges)
		if err != nil && created {
			os.Remove(path)
		}
		if err != nil {
			failed = true
		} else if changed {
			updated++
		}
	}
	if updated > 0 {
		s.updateHours(ctx)
	}
	if failed {
		return updated, errors.New("部分 Grok 归档未能导入，保留原有记录")
	}
	return updated, nil
}

// Keep only a bounded projection during validation. No database lock is held
// while reading a large file or an HTTP request body.
func readGrok(ctx context.Context, r io.Reader, include func(int64) bool) (map[string]grokRow, error) {
	rows := make(map[string]grokRow)
	conflict := false
	err := collect.ParseGrokWindow(r, include, func(e collect.Event) {
		row := grokRow{e.Agent, e.Model, e.At, e.Input, e.Cached, e.Output,
			e.ReadKnown, e.WriteKnown, e.PlainKnown, e.CacheWrite, e.PlainInput}
		if old, ok := rows[e.ID]; ok && old != row {
			conflict = true
		}
		rows[e.ID] = row
	})
	if err != nil {
		return nil, err
	}
	if conflict {
		return nil, errReceiptConflict
	}
	return rows, ctx.Err()
}

// A matching ID can belong to an older Cursor shard. Validate every
// existing copy before enriching its cache, without creating another event.
func writeGrokBatch(ctx context.Context, tx *sql.Tx, rows map[string]grokRow, ids []string) (int, error) {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	existing, err := tx.QueryContext(ctx, `SELECT e.id,e.agent,e.ts,e.model,e.input,e.cached,e.output,e.unsplit,
		c.cache_write,c.plain_input FROM events e
		LEFT JOIN event_cache c ON c.file='grok-import' AND c.id=e.id
		WHERE e.id IN (?`+strings.Repeat(",?", len(ids)-1)+")", args...)
	if err != nil {
		return 0, err
	}
	defer existing.Close()
	seen := make(map[string]bool, len(ids))
	for existing.Next() {
		var id string
		var prev grokRow
		var unsplit int64
		var write, plain sql.NullInt64
		if err := existing.Scan(&id, &prev.agent, &prev.at, &prev.model, &prev.input, &prev.cached, &prev.output,
			&unsplit, &write, &plain); err != nil {
			return 0, err
		}
		r := rows[id]
		if prev.agent != r.agent || prev.at != r.at || prev.model != r.model || prev.input != r.input ||
			prev.cached != r.cached || prev.output != r.output || unsplit != 0 ||
			(r.writeKnown && write.Valid && write.Int64 != r.write) ||
			(r.plainKnown && plain.Valid && plain.Int64 != r.plain) {
			return 0, errReceiptConflict
		}
		seen[id] = true
	}
	if err := existing.Err(); err != nil {
		return 0, err
	}
	var batch usageBatch
	for _, id := range ids {
		r := rows[id]
		e := collect.Event{
			ID: id, At: r.at, Agent: r.agent, Provider: "未识别", Model: r.model,
			Input: r.input, Cached: r.cached, Output: r.output,
			ReadKnown: r.readKnown, WriteKnown: r.writeKnown, PlainKnown: r.plainKnown,
			CacheWrite: r.write, PlainInput: r.plain,
		}
		if seen[id] {
			batch.observe("grok-import", e)
		} else {
			batch.add("grok-import", e)
		}
	}
	added := batch.events.rows
	return added, batch.write(ctx, tx, false)
}

// A billing export is an append-only receipt set. Adjacent export windows
// overlap, and the legacy Cursor shards use the same normalized receipt ID.
// Keep only new IDs, and advance the file stamp in the same transaction.
func (s *Store) saveGrok(ctx context.Context, rows map[string]grokRow, key, stamp string) (int, error) {
	return s.saveGrokRange(ctx, rows, key, stamp, nil)
}
func (s *Store) saveGrokRange(ctx context.Context, rows map[string]grokRow, key, stamp string, skipped skippedDays) (int, error) {
	tx, changes, err := s.beginUsage(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var before, after, added int
	const overlap = "SELECT COUNT(*) FROM cursor_overlap"
	if err = tx.QueryRowContext(ctx, overlap).Scan(&before); err != nil {
		return 0, err
	}
	ids := make([]string, 0, usageBatchSize)
	remaining := len(rows)
	for id := range rows {
		ids = append(ids, id)
		remaining--
		if len(ids) < usageBatchSize && remaining > 0 {
			continue
		}
		n, err := writeGrokBatch(ctx, tx, rows, ids)
		if err != nil {
			return 0, err
		}
		added += n
		ids = ids[:0]
	}
	if key != "" {
		if err = skipped.save(ctx, tx, key); err != nil {
			return 0, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO files(file,stamp,agent) VALUES(?,?,?) ON CONFLICT(file) DO UPDATE SET stamp=excluded.stamp WHERE files.stamp<>excluded.stamp", key, stamp, collect.GrokExport); err != nil {
			return 0, err
		}
	}
	if err = tx.QueryRowContext(ctx, overlap).Scan(&after); err != nil {
		return 0, err
	}
	return added - (after - before), commitUsage(ctx, tx, changes)
}

func (s *Store) importGrok(w http.ResponseWriter, r *http.Request) {
	if s.Status().CacheOnly {
		http.Error(w, "仅查看缓存时无法导入", http.StatusForbidden)
		return
	}
	if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "text/csv" {
		http.Error(w, "请选择 Grok CSV 文件", http.StatusUnsupportedMediaType)
		return
	}
	if r.ContentLength > collect.MaxGrokBytes {
		http.Error(w, "CSV 文件不能超过 64 MiB", http.StatusRequestEntityTooLarge)
		return
	}
	if !s.upload.TryLock() {
		http.Error(w, "已有导入任务，请稍后再试", http.StatusConflict)
		return
	}
	defer s.upload.Unlock()
	path, created, err := s.archiveGrokFile(r.Body)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, errGrokArchive) {
			code = 500
		}
		http.Error(w, err.Error(), code)
		return
	}
	// Keep even an entirely deferred original. Invalid and conflicting
	// uploads must not become recurring background scan failures.
	committed := false
	defer func() {
		if created && !committed {
			os.Remove(path)
		}
	}()
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, errGrokArchive.Error(), 500)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.Error(w, errGrokArchive.Error(), 500)
		return
	}
	ranges := s.wantedHistory().forScan(calendarDay(time.Now()))
	skipped := skippedDays{}
	deferred := 0
	rows, err := readGrok(r.Context(), f, func(ts int64) bool {
		if skipped.skip(ranges, ts) {
			deferred++
			return false
		}
		return true
	})
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	stamp := fmt.Sprintf("%s:%d:%d", version, info.Size(), info.ModTime().UnixNano())
	key := collect.Hash(collect.GrokExport, path)
	added, err := s.saveGrokRange(r.Context(), rows, key, stamp, skipped)
	if errors.Is(err, errReceiptConflict) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, "未能保存 Grok 用量", http.StatusInternalServerError)
		return
	}
	committed = true
	s.updateHours(r.Context())
	s.mu.Lock()
	s.status.Last = time.Now().Unix()
	s.mu.Unlock()
	reply(w, map[string]int{"added": added, "records": len(rows), "deferred": deferred}, nil)
}
