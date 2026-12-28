package local

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"leftcue/internal/collect"
)

const journalSchema = `
CREATE TABLE IF NOT EXISTS journal_progress (
 file TEXT PRIMARY KEY, state BLOB NOT NULL
);
`

// This is a disposable, authenticated parser checkpoint, not a journal
// copy. It may contain directory and session metadata, so never store the
// plaintext. Bind it to the exact committed file stamp and schema version.
type journalProgress struct {
	Parser       collect.Checkpoint
	Offset       int64
	Size         int64
	Guard        string
	Unterminated bool
	Mutable      map[string]string
	Paths        map[string]bool
}

func progressAAD(key, stamp string) []byte {
	return []byte("LeftCue/journal/v1\x00" + key + "\x00" + stamp)
}

func (s *Store) readProgress(ctx context.Context, key, stamp string) (*journalProgress, error) {
	if stamp == "" {
		return nil, nil
	}
	var sealed []byte
	err := s.db.QueryRowContext(ctx, "SELECT state FROM journal_progress WHERE file=?", key).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	data, err := s.accountCipher.Open(nil, nil, sealed, progressAAD(key, stamp))
	var p journalProgress
	if err != nil || json.Unmarshal(data, &p) != nil || p.Offset < 0 || p.Offset > p.Size || len(p.Parser.State) == 0 {
		return nil, nil // old version, corrupt or migrated by another build
	}
	return &p, nil
}

func (s *Store) saveProgress(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, key, stamp string, p *journalProgress) error {
	if p == nil || len(p.Parser.State) == 0 {
		return nil
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	sealed := s.accountCipher.Seal(nil, nil, data, progressAAD(key, stamp))
	_, err = db.ExecContext(ctx, "INSERT OR REPLACE INTO journal_progress(file,state) VALUES(?,?)", key, sealed)
	return err
}

// Only size and mtime may differ. Changes in parser, client ownership,
// provider rules or project mapping require the original evidence.
func sameRules(a, b string) bool {
	x, y := strings.SplitN(a, ":", 4), strings.SplitN(b, ":", 4)
	if len(x) != len(y) || len(x) < 3 || x[0] != y[0] {
		return false
	}
	return len(x) == 3 || x[3] == y[3]
}

// Check file identity and bounded samples of the previous prefix, including
// its end. Small journals are covered in full. Never hash or parse a growing
// file past the scan's original size.
func journalGuard(f *os.File, info os.FileInfo, size int64) (string, error) {
	h := sha256.New()
	const block = 4096
	var buf [block]byte
	for i := int64(0); i <= 4 && size > 0; i++ {
		n := min(size, int64(block))
		offset := (size - n) * i / 4
		if _, err := f.ReadAt(buf[:n], offset); err != nil {
			return "", err
		}
		h.Write(buf[:n])
		if n == size {
			break
		}
	}
	return fmt.Sprintf("%s:%x", journalIdentity(info), h.Sum(nil)), nil
}

// Keep an incomplete final line for the next scan, without storing its
// contents. A valid JSON object at EOF without LF is already a record.
func journalEnd(f *os.File, start, end int64) (int64, bool, error) {
	if end == start {
		return start, false, nil
	}
	var buf [4096]byte
	pos := end
	for pos > start {
		n := min(pos-start, int64(len(buf)))
		pos -= n
		if _, err := f.ReadAt(buf[:n], pos); err != nil {
			return 0, false, err
		}
		if i := bytes.LastIndexByte(buf[:n], '\n'); i >= 0 {
			pos += int64(i + 1)
			break
		}
		if end-pos >= 64<<20 {
			return 0, false, errors.New("日志单行过长")
		}
	}
	if pos == end {
		return end, false, nil
	}
	if end-pos >= 64<<20 {
		return 0, false, errors.New("日志单行过长")
	}
	line := make([]byte, end-pos)
	if _, err := f.ReadAt(line, pos); err != nil {
		return 0, false, err
	}
	if json.Valid(line) {
		return end, true, nil
	}
	return pos, false, nil
}

// The first newline following an already consumed object belongs to the
// previous physical line. Codex uses physical ordinals for fork boundaries.
func resumePosition(f *os.File, info os.FileInfo, prev *journalProgress) (int64, bool, error) {
	if prev == nil || info.Size() <= prev.Size {
		return 0, false, nil
	}
	guard, err := journalGuard(f, info, prev.Size)
	if err != nil || guard != prev.Guard {
		return 0, false, err
	}
	if !prev.Unterminated {
		return prev.Offset, true, nil
	}
	var buf [2]byte
	n := min(info.Size()-prev.Offset, int64(len(buf)))
	if _, err := f.ReadAt(buf[:n], prev.Offset); err != nil {
		return 0, false, err
	}
	switch {
	case buf[0] == '\n':
		return prev.Offset + 1, true, nil
	case buf[0] == '\r' && buf[1] == '\n':
		return prev.Offset + 2, true, nil
	default:
		return 0, false, nil
	}
}

type journalRead struct {
	next *journalProgress
	// nil means a complete replacement. Otherwise these are precisely the
	// prior provisional rows, or all IDs in a mutable SQLite/Gemini snapshot.
	before map[string]string
}

func readJournal(src collect.Source, path string, file *os.File, info os.FileInfo, prev *journalProgress, emit func(collect.Event), report func(collect.Quota)) (journalRead, error) {
	size := info.Size()
	ext := strings.ToLower(filepath.Ext(path))
	if src.Incremental == nil && src.Agent != "Cursor" {
		return journalRead{}, src.Parse(path, io.LimitReader(file, size), emit, report)
	}
	p := &journalProgress{Size: size, Paths: map[string]bool{}}
	start, end := int64(0), size
	if ext == ".jsonl" && src.Incremental != nil {
		offset, ok, err := resumePosition(file, info, prev)
		if err != nil {
			return journalRead{}, err
		}
		if !ok {
			prev = nil
		}
		start = offset
		end, p.Unterminated, err = journalEnd(file, start, size)
		if err != nil {
			return journalRead{}, err
		}
		p.Guard, err = journalGuard(file, info, size)
		if err != nil {
			return journalRead{}, err
		}
	}
	read := journalRead{next: p}
	p.Offset = end
	if prev != nil {
		p.Parser, read.before = prev.Parser, prev.Mutable
		if prev.Parser.Tail != nil {
			p.Paths = prev.Paths
		}
	}
	// Compressed streams and legacy CSV need whole-file validation. Still
	// reconcile only changed request IDs in SQLite.
	if ext == ".zst" || ext == ".zstd" || src.Agent == "Cursor" {
		p.Parser = collect.Checkpoint{State: json.RawMessage("{}")}
		return read, src.Parse(path, io.LimitReader(file, size), emit, report)
	}
	err := src.Incremental(path, io.NewSectionReader(file, start, end-start), &p.Parser, emit, report)
	if err != nil {
		return journalRead{}, err
	}
	if len(p.Parser.State) == 0 {
		return journalRead{}, nil
	}
	return read, nil
}

// Stable responses keep their rowids, so a newly appended turn cannot
// change which copy of an earlier fork wins. Mutable projections include
// timing, directory, provider and cache evidence even at equal token totals.
func (r journalRead) diff(events []collect.Event) (changed []collect.Event, remove, revise []string) {
	if r.next == nil {
		return events, nil, nil
	}
	tail := r.next.Parser.Tail
	mutable := make(map[string]string, len(tail))
	r.next.Mutable = mutable
	for _, id := range tail {
		mutable[id] = ""
	}
	for _, e := range events {
		if e.Dir != "" && (e.Input+e.Output+e.Unsplit > 0 || e.Users > 0) {
			r.next.Paths[e.Dir] = true
		}
		prior, existed := r.before[e.ID]
		_, pending := mutable[e.ID]
		if pending || tail == nil || existed {
			raw, _ := json.Marshal(e)
			digest := collect.Hash(string(raw))
			if pending || tail == nil {
				mutable[e.ID] = digest
			}
			delete(r.before, e.ID)
			if digest == prior {
				continue
			}
			if existed && prior != "" {
				revise = append(revise, e.ID)
			}
		}
		changed = append(changed, e)
	}
	for id, digest := range r.before {
		if digest != "" {
			remove = append(remove, id)
		}
	}
	return changed, remove, revise
}

// Preserve the first copy of a stable request. Replacing only an unfinished
// event's cache and timing also clears measurements retracted by a correction.
func applyJournal(ctx context.Context, tx *sql.Tx, key string, cursor, full bool, delta []collect.Event, remove, revise []string) error {
	replaced := append(remove, revise...)
	affected, _ := json.Marshal(replaced)
	if cursor && (full || len(replaced) > 0) {
		// A Grok upload may be the only remaining copy of a legacy shard.
		scope := ""
		args := []any{key}
		if !full {
			scope = " AND e.id IN (SELECT value FROM json_each(?))"
			args = append(args, string(affected))
		}
		if _, err := tx.ExecContext(ctx, `UPDATE OR IGNORE events AS e SET file='grok-import'
			WHERE file=? AND EXISTS (SELECT 1 FROM event_cache c
			WHERE c.file='grok-import' AND c.id=e.id AND c.source_input=e.input
			AND c.source_read=e.cached AND c.source_output=e.output)`+scope, args...); err != nil {
			return err
		}
	}
	if full {
		for _, table := range []string{"events", "event_timings", "event_cache", "quotas"} {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE file=?", key); err != nil {
				return err
			}
		}
	} else if len(replaced) > 0 {
		if len(remove) > 0 {
			deleted, _ := json.Marshal(remove)
			if _, err := tx.ExecContext(ctx, "DELETE FROM events WHERE file=? AND id IN (SELECT value FROM json_each(?))", key, string(deleted)); err != nil {
				return err
			}
		}
		for _, table := range []string{"event_timings", "event_cache"} {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE file=? AND id IN (SELECT value FROM json_each(?))", key, string(affected)); err != nil {
				return err
			}
		}
	}
	updates := make(map[string]bool, len(revise))
	for _, id := range revise {
		updates[id] = true
	}
	return writeEvents(ctx, tx, key, delta, updates)
}
