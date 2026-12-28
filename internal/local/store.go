// Package local owns LeftCue's private database. It never attaches a source database.
package local

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"leftcue/internal/collect"
	"leftcue/internal/pricing"
	_ "modernc.org/sqlite"
)

// Version 2 replays each available journal once for cache coverage. The
// original file key is unchanged. Missing files retain their earlier totals.
const version = "2"
const workspaceVersion = ":workspace-v2"
const providerVersion = ":provider-v1"

// Keep the legacy provider check and the partial index on the same predicate.
const unresolvedUsage = `provider='未识别' AND input+output+unsplit>0`
const needsProviderUpgrade = `SELECT EXISTS (SELECT 1 FROM events WHERE file=? AND ` + unresolvedUsage + `)`
const schema = `
PRAGMA busy_timeout = 3000;
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
CREATE TABLE IF NOT EXISTS files (
 file TEXT PRIMARY KEY, stamp TEXT NOT NULL, agent TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS gemini_provider_evidence (
 id TEXT PRIMARY KEY, confirmed INTEGER NOT NULL CHECK(confirmed IN (0,1)),
 session TEXT, ts INTEGER, model TEXT, input INTEGER, cached INTEGER, output INTEGER, unsplit INTEGER
);
CREATE TABLE IF NOT EXISTS directory_moves (
 old_id TEXT PRIMARY KEY, new_id TEXT NOT NULL, before_ts INTEGER NOT NULL, new_name TEXT
);
CREATE TABLE IF NOT EXISTS orca_worktrees (
 tree_id TEXT PRIMARY KEY, root_id TEXT NOT NULL, root_name TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS events (
 file TEXT NOT NULL, id TEXT NOT NULL, ts INTEGER NOT NULL, agent TEXT NOT NULL,
 provider TEXT NOT NULL, model TEXT NOT NULL, dir TEXT NOT NULL, dir_id TEXT NOT NULL,
 input INTEGER NOT NULL, cached INTEGER NOT NULL, output INTEGER NOT NULL, unsplit INTEGER NOT NULL,
 session TEXT NOT NULL, effort TEXT NOT NULL, fast INTEGER, users INTEGER, replies INTEGER,
 caller TEXT NOT NULL DEFAULT '', bridge TEXT NOT NULL DEFAULT '', unpriced_tier INTEGER NOT NULL DEFAULT 0,
 source_agent TEXT NOT NULL DEFAULT '', invocation_start INTEGER NOT NULL DEFAULT 0, pi_response_key TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(file,id)
);
CREATE INDEX IF NOT EXISTS event_ids ON events(id);
CREATE INDEX IF NOT EXISTS unresolved_events ON events(file) WHERE ` + unresolvedUsage + `;
CREATE INDEX IF NOT EXISTS event_activity ON events(ts) WHERE input+output+unsplit>0;
CREATE TABLE IF NOT EXISTS usage_revision (
 id INTEGER PRIMARY KEY CHECK(id=1), revision INTEGER NOT NULL
);
INSERT OR IGNORE INTO usage_revision VALUES (1,0);
CREATE VIEW IF NOT EXISTS unique_events AS
 SELECT * FROM events WHERE rowid IN (SELECT MIN(rowid) FROM events GROUP BY id);
CREATE TABLE IF NOT EXISTS event_timings (
 file TEXT NOT NULL, id TEXT NOT NULL, ttft_ms INTEGER, generation_ms INTEGER,
 generated_tokens INTEGER NOT NULL, estimated INTEGER NOT NULL,
 PRIMARY KEY(file,id)
);
CREATE INDEX IF NOT EXISTS timing_ids ON event_timings(id);
CREATE TABLE IF NOT EXISTS quotas (
 file TEXT NOT NULL, id TEXT NOT NULL, ts INTEGER NOT NULL, payload TEXT NOT NULL, PRIMARY KEY(file,id)
);
CREATE TABLE IF NOT EXISTS preferences (
 id INTEGER PRIMARY KEY CHECK(id=1), revision INTEGER NOT NULL, payload TEXT NOT NULL
);
INSERT OR IGNORE INTO preferences(id, revision, payload) VALUES (1,0,'[]');
-- This database has one local collection source. Reusing the label for a
-- different installation must not conflate their histories.
CREATE TABLE IF NOT EXISTS local_device (
 id INTEGER PRIMARY KEY CHECK(id=1), source_id TEXT NOT NULL, name TEXT NOT NULL
);
INSERT OR IGNORE INTO local_device VALUES (1,lower(hex(randomblob(16))),'');
CREATE TABLE IF NOT EXISTS alias_seed (
 id INTEGER PRIMARY KEY CHECK(id=1), seed BLOB NOT NULL
);
INSERT OR IGNORE INTO alias_seed VALUES (1,randomblob(32));
CREATE TABLE IF NOT EXISTS browser_sources (
 source TEXT PRIMARY KEY, checked INTEGER NOT NULL, synced INTEGER NOT NULL, state TEXT NOT NULL, identity TEXT NOT NULL, failures INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS cursor_switch (
 id INTEGER PRIMARY KEY CHECK(id=1), at_text TEXT NOT NULL, cutoff INTEGER,
 build_at TEXT NOT NULL, build_cutoff INTEGER
);
INSERT OR IGNORE INTO cursor_switch(id, at_text, build_at) VALUES (1,'','');
`

type SourceStatus struct {
	Agent       string `json:"agent"`
	SourceAgent string `json:"sourceAgent,omitempty"`
	Found       int    `json:"found"`
	Updated     int    `json:"updated"`
	Failed      int    `json:"failed"`
}
type Status struct {
	PriceRevision int64          `json:"priceRevision,omitempty"`
	WaitForScan   bool           `json:"waitForScan,omitempty"`
	History       historyRanges  `json:"history"`
	Backfill      bool           `json:"backfill,omitempty"`
	CacheOnly     bool           `json:"cacheOnly"`
	Running       bool           `json:"running"`
	Last          int64          `json:"last"`
	Done          int            `json:"done"`
	Files         int            `json:"files"`
	Sources       []SourceStatus `json:"sources"`
}
type Store struct {
	priceRevision atomic.Int64
	scanFinished  time.Time
	updates       accountUpdates
	dir           string
	db            *sql.DB
	reader        *sql.DB
	accountReader *sql.DB
	accountCipher accountVault
	rollup        atomic.Pointer[usageRollup]
	chatNames     atomic.Pointer[map[string]string]
	paths         atomic.Pointer[map[string]directoryPath]
	missing       atomic.Pointer[map[string]bool]
	resolved      sync.Map // file key -> journal stamp checked in this process
	activity      journalActivity
	mu            sync.Mutex
	upload        sync.Mutex
	status        Status
	scanDone      chan struct{}
	wanted        historyRanges
	catalog       []collect.ModelSpec
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "leftcue.sqlite")
	if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
		return nil, errors.New("数据文件不可用")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	f.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(schema + historySchema + quotaSchema + journalSchema + hoursSchema + hourChangeSchema + priceSchema); err != nil {
		db.Close()
		return nil, err
	}
	// Existing moves always had equal basenames. A NULL name preserves them.
	var hasName bool
	err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('directory_moves') WHERE name='new_name')").Scan(&hasName)
	if err == nil && !hasName {
		_, err = db.Exec("ALTER TABLE directory_moves ADD COLUMN new_name TEXT")
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	if err = initPrices(db); err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db, dir: dir}
	if err := s.initHistory(time.Now()); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.initAccountCipher(path); err != nil {
		db.Close()
		return nil, err
	}
	if err = initAttribution(db); err != nil {
		db.Close()
		return nil, err
	}
	var hasTier bool
	err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('events') WHERE name='unpriced_tier')").Scan(&hasTier)
	if err == nil && !hasTier {
		_, err = db.Exec("ALTER TABLE events ADD COLUMN unpriced_tier INTEGER NOT NULL DEFAULT 0")
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	reader, err := openSnapshotReader(path)
	if err != nil {
		db.Close()
		return nil, err
	}
	accounts, err := openSnapshotReader(path)
	if err != nil {
		reader.Close()
		db.Close()
		return nil, err
	}
	s.reader, s.accountReader = reader, accounts
	return s, nil
}
func (s *Store) Close() error {
	return errors.Join(s.accountReader.Close(), s.reader.Close(), s.db.Close())
}

// SetCatalog publishes a new immutable slice. It is not part of the usage
// database and readers never need to wait for directory scans.
func (s *Store) SetCatalog(catalog []collect.ModelSpec) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.catalog = catalog
}

// UseCacheOnly disables discovery for the lifetime of this instance.
func (s *Store) UseCacheOnly() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.CacheOnly = true
}
func (s *Store) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.status
	out.PriceRevision = s.priceRevision.Load()
	out.WaitForScan = s.scanDone != nil
	out.Sources = append([]SourceStatus{}, out.Sources...)
	return out
}
func (s *Store) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.beginLocked()
}
func (s *Store) beginLocked() bool {
	if s.status.Running || s.status.CacheOnly {
		return false
	}
	s.scanDone = make(chan struct{})
	s.resetScan()
	return true
}
func (s *Store) resetScan() {
	s.status = Status{Running: true, Last: s.status.Last, History: s.status.History, Backfill: s.status.Backfill}
}
func (s *Store) Refresh(ctx context.Context, discover func() []collect.Source) bool {
	if !s.begin() {
		return false
	}
	go s.runScan(ctx, discover)
	return true
}

// RefreshIfDue returns the delay before the next timer check. A manual
// scan can move the deadline while the previous timer is already firing.
func (s *Store) RefreshIfDue(ctx context.Context, discover func() []collect.Source) time.Duration {
	const interval = 30 * time.Minute
	s.mu.Lock()
	defer s.mu.Unlock()
	if remaining := time.Until(s.scanFinished.Add(interval)); remaining > 0 {
		return remaining
	}
	if ctx.Err() == nil && s.beginLocked() {
		go s.runScan(ctx, discover)
	}
	return interval
}

func (s *Store) runScan(ctx context.Context, discover func() []collect.Source) {
	for {
		ranges := s.wantedHistory()
		s.scanFiles(ctx, discover(), ranges.forScan(calendarDay(time.Now())))
		if !s.finishScan(ctx, ranges) {
			return
		}
	}
}
func (s *Store) scanFiles(ctx context.Context, sources []collect.Source, ranges historyRanges) {
	s.mu.Lock()
	for _, source := range sources {
		s.status.Files += len(source.Files)
		// Keep the collector key stable for file identity and journal checkpoints.
		status := SourceStatus{Agent: collect.ProductAgent(source.Agent), Found: len(source.Files)}
		if source.ReceiptsOnly {
			status.SourceAgent = "Pi CLI"
		} else if status.Agent != source.Agent || source.Agent == "Antigravity" {
			status.SourceAgent = source.Agent
		}
		s.status.Sources = append(s.status.Sources, status)
	}
	s.mu.Unlock()
	for i, src := range sources {
		for _, path := range src.Files {
			if ctx.Err() != nil {
				return
			}
			changed, err := s.importRange(ctx, src, path, ranges)
			s.mu.Lock()
			s.status.Done++
			if err != nil {
				s.status.Sources[i].Failed++
			} else if changed {
				s.status.Sources[i].Updated++
			}
			s.mu.Unlock()
		}
	}
	if err := s.linkCallers(ctx, sources); err != nil && ctx.Err() == nil {
		log.Print("本轮跨 Agent 调用归属未能更新，保留原有记录")
	}
	s.refreshMissingDirectories(ctx)
	s.updateHours(ctx)
}

// Read only the original length. Never hold the cache transaction while parsing.
func (s *Store) importFile(ctx context.Context, src collect.Source, path string) (bool, error) {
	return s.importRange(ctx, src, path, nil)
}
func (s *Store) importRange(ctx context.Context, src collect.Source, path string, ranges historyRanges) (bool, error) {
	if src.Agent == collect.GrokExport {
		// Read the checkpoint only after any concurrent upload has committed.
		s.upload.Lock()
		defer s.upload.Unlock()
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false, errors.New("非普通文件")
	}
	key := collect.Hash(src.Agent, path)
	stamp := fmt.Sprintf("%s:%d:%d", version, info.Size(), info.ModTime().UnixNano())
	if src.Resolver != nil {
		// Invalidate pre-attribution Pi/Codex entries without invalidating
		// unrelated adapters or changing the key used for replacement.
		stamp += ":client-v1:" + collect.Hash(src.Resolver(path))
	}
	// Keep event identities stable across changes in caller evidence.
	if src.Agent == "Codex" || src.Agent == "Pi" {
		stamp += ":timing-v1"
	}
	if src.Agent == "Codex" {
		stamp += ":work-journal-v1"
	}
	if src.Agent == "Pi" {
		// Older Pi checkpoints can carry a fork parent or a pending
		// question with the caller or bridge stored as its agent.
		stamp += ":grok-v1:caller-v1"
	}
	if src.Agent == "DeepSeek Harness" {
		stamp += ":header-effort-v1"
	}
	const turnVersion = ":turns-v1"
	if src.Agent == "Codex" || src.Agent == "Gemini CLI" {
		stamp += turnVersion
	}
	const tierVersion = ":tier-v1"
	if src.Agent == "Codex" || src.Agent == "Grok API" {
		stamp += tierVersion
	}
	antigravity := src.Agent == "Antigravity" || src.Agent == "Antigravity CLI"
	const receiptVersion = ":exec-receipt-v1"
	receiptUpgrade := (antigravity || src.Agent == "Pi") && src.Incremental != nil
	if receiptUpgrade {
		stamp += receiptVersion
	}
	originalStamp := stamp
	if src.Workspace != nil || antigravity {
		stamp += workspaceVersion
		if src.WorkspaceStamp != nil {
			stamp += ":" + src.WorkspaceStamp(path)
		}
	}
	var old, omitted string
	err = s.db.QueryRowContext(ctx, "SELECT stamp,coalesce(days,'') FROM files LEFT JOIN history_skips USING(file) WHERE file=?", key).Scan(&old, &omitted)
	// Skip unopened old journals, never skip a tracked file, even if its
	// timestamp moved backwards. A recent file may hold very old events.
	if src.Agent != collect.GrokExport && errors.Is(err, sql.ErrNoRows) && len(ranges) > 0 && calendarDay(info.ModTime()) < ranges[0].First {
		return false, nil
	}
	skipped := skippedDays{}
	if omitted != "" {
		if err := json.Unmarshal([]byte(omitted), &skipped); err != nil {
			return false, err
		}
	}
	replay := skipped.intersects(ranges)
	// Refresh tier and turn evidence in place when the underlying journal
	// is unchanged. Preserve rowids, original ownership and historical routes.
	oldStamp := strings.TrimSuffix(old, providerVersion)
	oldBase, _, _ := strings.Cut(oldStamp, workspaceVersion)
	withoutTier := strings.TrimSuffix(originalStamp, tierVersion)
	withoutTurns := strings.TrimSuffix(withoutTier, turnVersion)
	rulesChanged := !replay && oldBase != originalStamp &&
		((receiptUpgrade && oldBase == strings.TrimSuffix(originalStamp, receiptVersion)) ||
			oldBase == withoutTier || oldBase == withoutTurns || (src.Agent == "Codex" && oldBase == withoutTurns+tierVersion))
	// Re-read workspace changes even when a pricing or turn upgrade is
	// happening on the same scan. A pure rules change keeps the old path.
	rulesOnly := rulesChanged && strings.TrimPrefix(oldStamp, oldBase) == strings.TrimPrefix(stamp, originalStamp)
	providerOnly := false
	if src.Agent == "Codex" || src.Agent == "Gemini CLI" {
		// Only replay legacy journals that actually have unclassified usage.
		// Keep the old stamp on already classified files to avoid a data rewrite.
		upgrade := old != stamp
		if !upgrade {
			if err := s.db.QueryRowContext(ctx, needsProviderUpgrade, key).Scan(&upgrade); err != nil {
				return false, err
			}
		}
		if upgrade {
			providerOnly = old == stamp
			stamp += providerVersion
		}
	}
	unchanged := err == nil && stamp == old
	cached := unchanged && !replay
	if cached {
		s.trackJournal(ctx, src.Agent, path, key, info)
		if (src.Workspace == nil && src.Agent != "Grok API") || !s.needsDirectory(ctx, key, stamp, src.Workspace != nil) {
			return false, nil
		}
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	var prev *journalProgress
	if !replay && (src.Incremental != nil || src.Agent == "Cursor") && sameRules(old, stamp) {
		prev, err = s.readProgress(ctx, key, old)
		if err != nil {
			return false, err
		}
		if cached && prev != nil {
			s.addPaths(src.Workspace != nil, slices.Collect(maps.Keys(prev.Paths)))
			s.resolved.Store(key, stamp)
			return false, nil
		}
	}
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer file.Close()
	check, err := file.Stat()
	if err != nil || !os.SameFile(check, info) {
		return false, errors.New("文件已更换")
	}
	if src.Agent == collect.GrokExport {
		var previous func(int64) bool
		if unchanged {
			previous = skipped.containsTime()
		}
		skipped = skippedDays{}
		batch, err := readGrok(ctx, io.LimitReader(file, info.Size()), func(ts int64) bool {
			if previous != nil && !previous(ts) {
				return false
			}
			return !skipped.skip(ranges, ts)
		})
		if err != nil {
			return false, err
		}
		if after, statErr := file.Stat(); statErr != nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
			return false, errors.New("扫描期间文件有变化")
		}
		_, err = s.saveGrokRange(ctx, batch, key, stamp, skipped)
		return err == nil, err
	}
	if prev == nil {
		skipped = skippedDays{}
	}
	var events []collect.Event
	chatPaths := make(map[int]string)
	quotas := map[string]collect.Quota{}
	read, err := readJournal(src, path, file, info, prev, func(e collect.Event) {
		if e.ID == "" || e.At <= 0 || e.At > time.Now().Unix()+86400 || e.Input < 0 || e.Output < 0 || e.Unsplit < 0 || e.Cached < 0 || e.Cached > e.Input || e.Input+e.Output+e.Unsplit <= 0 && e.Users <= 0 && e.Replies <= 0 {
			return
		}
		if skipped.skip(ranges, e.At) {
			return
		}
		if e.Agent == "" {
			e.Agent = src.Agent
		}
		e.NormalizeAgent()
		if e.Model == "" {
			e.Model = "未识别"
		}
		if e.Provider == "" {
			e.Provider = "未识别"
		}
		if src.Workspace != nil {
			original := e.Dir
			e.Dir = src.Workspace(e)
			if e.Dir == "" && original != "" && e.Session != "" && (e.Agent == "Codex" || e.Agent == "ChatGPT Work") {
				_, chatPaths[len(events)] = directoryIdentity(original)
			}
		}
		events = append(events, e)
	}, func(q collect.Quota) {
		if q.ID != "" && q.At > quotas[q.ID].At {
			quotas[q.ID] = q
		}
	})
	if err != nil {
		return false, err
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, after) || after.Size() < info.Size() || (after.Size() == info.Size() && !after.ModTime().Equal(info.ModTime())) ||
		(after.Size() != info.Size() && read.next != nil && !strings.EqualFold(filepath.Ext(path), ".jsonl")) {
		return false, errors.New("扫描期间文件被替换或改写")
	}
	delta, remove, revise := read.diff(events)
	if cached {
		if err := s.saveProgress(ctx, s.db, key, stamp, read.next); err != nil {
			return false, err
		}
		// Recover path hints without replaying historical receipts or quotas.
		s.rememberJournal(key, stamp, events, src.Workspace != nil)
		return false, nil
	}
	tx, changes, err := s.beginUsage(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if err = skipped.save(ctx, tx, key); err != nil {
		return false, err
	}
	if err = s.saveProgress(ctx, tx, key, stamp, read.next); err != nil {
		return false, err
	}
	if src.ReceiptsOnly {
		if err = updatePiEvidence(ctx, tx, key, delta); err != nil {
			return false, err
		}
	}
	if src.Agent == "Gemini CLI" {
		if err = noteGeminiMarkers(ctx, tx, delta); err != nil {
			return false, err
		}
	}
	if src.Agent == "Codex" {
		if err = correctCodexTurns(ctx, tx, key, delta); err != nil {
			return false, err
		}
	}
	if providerOnly || rulesOnly {
		// A metadata-only upgrade must never rewrite historical directory evidence.
		chatPaths = nil
	}
	// A rollout may have been archived before its chat mapping appeared.
	// Apply that evidence to the same event in earlier copies only if the
	// original directory also matches. Other turns can have a selected cwd.
	for i, originalID := range chatPaths {
		e := events[i]
		dir, id := directoryIdentity("")
		if _, err := tx.ExecContext(ctx, `UPDATE events SET dir=?, dir_id=?
			WHERE id=? AND dir_id=? AND file<>? AND agent=? AND session=? AND ts=?
			AND input=? AND cached=? AND output=? AND unsplit=?`,
			dir, id, e.ID, originalID, key, e.Agent, e.Session, e.At, e.Input, e.Cached, e.Output, e.Unsplit); err != nil {
			return false, err
		}
	}
	if !replay && (rulesChanged || old == originalStamp || old == originalStamp+providerVersion || (antigravity && old == originalStamp+":workspace-v1") ||
		strings.HasPrefix(old, originalStamp+workspaceVersion)) {
		// Apply new evidence in place, preserving rowids, fork precedence
		// and measurements. A journal may have different routes on each turn.
		update, err := tx.PrepareContext(ctx, "UPDATE events SET dir=?, dir_id=? WHERE file=? AND id=? AND dir_id<>?")
		if err != nil {
			return false, err
		}
		defer update.Close()
		for _, e := range events {
			if (e.Agent == "Codex" || e.SourceAgent == "Gemini CLI") && e.Provider != "未识别" {
				_, err = tx.ExecContext(ctx, `UPDATE events SET provider=?
					WHERE file=? AND id=? AND agent=? AND session=? AND ts=? AND model=?
					  AND input=? AND cached=? AND output=? AND unsplit=? AND provider='未识别'`,
					e.Provider, key, e.ID, e.Agent, e.Session, e.At, e.Model, e.Input, e.Cached, e.Output, e.Unsplit)
				if err != nil {
					return false, err
				}
			}
			if rulesChanged && e.PiResponseKey != "" {
				if _, err = tx.ExecContext(ctx, "UPDATE events SET pi_response_key=? WHERE file=? AND id=? AND agent='Pi' AND pi_response_key=''", e.PiResponseKey, key, e.ID); err != nil {
					return false, err
				}
			}
			if rulesChanged && (e.InvocationStart > 0 || (!receiptUpgrade && e.Users > 0 && e.Input+e.Output+e.Unsplit == 0)) {
				if err = insertEvents(ctx, tx, key, []collect.Event{e}); err != nil {
					return false, err
				}
			}
			if rulesChanged && !receiptUpgrade && src.Agent != "Gemini CLI" && e.Input+e.Output+e.Unsplit > 0 {
				if _, err = tx.ExecContext(ctx, `UPDATE events SET fast=?1,unpriced_tier=?2
     WHERE file=?3 AND id=?4 AND ts=?5 AND model=?6 AND input=?7 AND cached=?8 AND output=?9
       AND (fast IS NOT ?1 OR unpriced_tier<>?2)`,
					e.Fast, e.UnpricedTier, key, e.ID, e.At, e.Model, e.Input, e.Cached, e.Output); err != nil {
					return false, err
				}
			}
			if providerOnly || rulesOnly {
				continue
			}
			dir, id := directoryIdentity(e.Dir)
			if _, err = update.ExecContext(ctx, dir, id, key, e.ID, id); err != nil {
				return false, err
			}
		}
		if _, err = tx.ExecContext(ctx, "UPDATE files SET stamp=? WHERE file=?", stamp, key); err != nil {
			return false, err
		}
		if err = commitUsage(ctx, tx, changes); err != nil {
			return false, err
		}
		s.rememberJournal(key, stamp, events, src.Workspace != nil)
		s.trackJournal(ctx, src.Agent, path, key, info)
		return true, nil
	}
	if err = applyJournal(ctx, tx, key, src.Agent == "Cursor" && old != "", !src.ReceiptsOnly && read.before == nil && !(replay && unchanged), delta, remove, revise); err != nil {
		return false, err
	}
	for _, q := range quotas {
		b, err := s.encodeQuota(q)
		if err != nil {
			return false, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO quotas(file, id, ts, payload) VALUES(?,?,?,?) ON CONFLICT(file,id) DO UPDATE SET ts=excluded.ts,payload=excluded.payload WHERE ts<>excluded.ts OR payload<>excluded.payload", key, q.ID, q.At, string(b)); err != nil {
			return false, err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO files(file,stamp,agent) VALUES(?,?,?) ON CONFLICT(file) DO UPDATE SET stamp=excluded.stamp,agent=excluded.agent`, key, stamp, src.Agent); err != nil {
		return false, err
	}
	if err = commitUsage(ctx, tx, changes); err != nil {
		return true, err
	}
	if src.Workspace != nil || src.Agent == "Grok API" {
		if read.next != nil {
			s.addPaths(src.Workspace != nil, slices.Collect(maps.Keys(read.next.Paths)))
			s.resolved.Store(key, stamp)
		} else {
			s.rememberJournal(key, stamp, events, src.Workspace != nil)
		}
	}
	s.trackJournal(ctx, src.Agent, path, key, info)
	return true, nil
}

// An older copy can still win deduplication after a journal is moved.
// Reconcile explicit evidence only, without replacing its measurements,
// directory or rowid. A partial export without a turn is not evidence.
func correctCodexTurns(ctx context.Context, tx *sql.Tx, key string, delta []collect.Event) error {
	for _, e := range delta {
		if !e.CodexTurnMarked || e.Session == "" {
			continue
		}
		if e.Users > 0 {
			// The first copy of the prompt may still be pending. Fill its
			// missing route when a second copy has the first receipt.
			if _, err := tx.ExecContext(ctx, `UPDATE events SET
 model=CASE WHEN model='未识别' THEN ?1 ELSE model END,
 provider=CASE WHEN provider='未识别' THEN ?2 ELSE provider END,
 effort=CASE WHEN effort='' THEN ?3 ELSE effort END, fast=COALESCE(fast,?4)
 WHERE id=?5 AND file<>?6 AND agent=?7 AND session=?8 AND ts=?9 AND users=1
 AND input+output+unsplit=0 AND ((model='未识别' AND ?1<>'未识别') OR (provider='未识别' AND ?2<>'未识别'))`,
				e.Model, e.Provider, e.Effort, e.Fast, e.ID, key, e.Agent, e.Session, e.At); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE events SET users=0,replies=?
 WHERE id=? AND agent=? AND session=? AND ts=?
 AND input=? AND cached=? AND output=? AND unsplit=? AND users>0`,
			e.Replies, e.ID, e.Agent, e.Session, e.At, e.Input, e.Cached, e.Output, e.Unsplit); err != nil {
			return err
		}
	}
	return nil
}

func directoryIdentity(path string) (string, string) {
	path = strings.TrimRight(path, "/")
	dir := filepath.Base(strings.TrimSpace(path))
	if dir == "." || dir == "/" || dir == "" {
		return "未识别", collect.Hash("")
	}
	if strings.Contains(filepath.ToSlash(path), "/.chatgpt-projects/") {
		dir = "ChatGPT 项目"
	}
	return dir, collect.Hash(path)
}

type Row struct {
	pricing.Estimate
	// Distinct keys can be unioned across hours, dimensions and time ranges.
	// Only sessions with a user prompt contribute a key.
	SessionKeys      string `json:"sessionKeys,omitempty"`
	Questions        int64  `json:"questions,omitempty"`
	TurnsKnown       int64  `json:"turnsKnown,omitempty"`
	TurnsUnknown     int64  `json:"turnsUnknown,omitempty"`
	MissingSession   int64  `json:"missingSession,omitempty"`
	Day              int    `json:"day"`
	Hour             int    `json:"hour"`
	Agent            string `json:"agent"`
	Provider         string `json:"provider"`
	Model            string `json:"model"`
	CursorModel      bool   `json:"cursorModel,omitempty"`
	Effort           string `json:"effort"`
	Fast             *bool  `json:"fast"` // nil means the source did not report this setting.
	Dir              string `json:"dir"`
	Input            int64  `json:"input"`
	Cached           int64  `json:"cached"`
	CacheInput       int64  `json:"cacheInput"`
	CacheReadCalls   int64  `json:"cacheReadCalls"`
	CacheWrite       int64  `json:"cacheWrite"`
	CacheWriteCalls  int64  `json:"cacheWriteCalls"`
	PlainInput       int64  `json:"plainInput"`
	PlainCalls       int64  `json:"plainCalls"`
	SplitCalls       int64  `json:"splitCalls"`
	ToolInput        int64  `json:"toolInput"`
	Output           int64  `json:"output"`
	Unsplit          int64  `json:"unsplit"`
	Calls            int64  `json:"calls"`
	Total            int64  `json:"total"`
	TTFTms           int64  `json:"ttftMs"`
	TTFTSamples      int64  `json:"ttftSamples"`
	GenerationMS     int64  `json:"generationMs"`
	GeneratedTokens  int64  `json:"generatedTokens"`
	TPSSamples       int64  `json:"tpsSamples"`
	EstimatedSamples int64  `json:"estimatedSamples"`
	dirID            string
	bucket           int64
}

func (s *Store) Rows(ctx context.Context) ([]Row, error) {
	tx, err := s.reader.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := queryRows(ctx, tx)
	if err == nil {
		s.directoryIndex().display(rows)
	}
	return rows, err
}

type usageQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func queryRows(ctx context.Context, db usageQuerier) ([]Row, error) {
	return queryUsageRows(ctx, db, false)
}

func queryUsageRows(ctx context.Context, db usageQuerier, dirty bool) ([]Row, error) {
	book, err := loadPrices(ctx, db)
	if err != nil {
		return nil, err
	}
	prefix := ""
	if dirty {
		prefix = changedHoursQuery
	}
	// Apply the cutoff at query time so cached and re-imported data use
	// the same window. Anchor hour buckets to midnight, including in
	// zones whose UTC offset is not a whole number of hours.
	start := hourEpoch()
	legacyMultiID := collect.Hash("多工作区")
	emptyID := collect.Hash("")
	// Deduplicate observations by the same identity used for tokens. An
	// older archived copy can lack timings even when a re-read fork has them.
	// A Work summary is a fallback. Match against ALL raw journal entries
	// before filtering dates or picking a single copy of a forked response.
	// Resolve both switches against the original event before grouping:
	// either boundary can split an hour, and neither changes an explicit route.
	rows, err := db.QueryContext(ctx, prefix+`SELECT (ts-?1)/3600 AS bucket,
 CASE WHEN e.agent='Cursor' AND e.provider='未识别' AND e.ts>=cs.build_cutoff
      THEN 'Grok Build' ELSE e.agent END AS effective_agent,
 `+effectiveProviderSQL+` AS effective_provider,
 model,effort,fast,e.bridge='cursor-agent' AS cursor_model,COALESCE(m.new_name,w.root_name,fork_dir,dir) AS effective_dir,
 COALESCE(m.new_id,w.root_id,fork_id,dir_id) AS effective_dir_id,
 SUM(input),SUM(CASE WHEN read_known THEN cached ELSE 0 END),SUM(output),SUM(unsplit),COUNT(*) FILTER (WHERE input+output+unsplit>0),
 COALESCE(SUM(e.user_turns) FILTER (WHERE e.user_turns>0),0),
 COALESCE(SUM(e.user_turns) FILTER (WHERE e.user_turns>0 AND e.session=''),0),
 json_group_array(DISTINCT e.session) FILTER (WHERE e.user_turns>0 AND e.session<>''),
 -- A zero user count is meaningful in a journal. An imported bill, a
 -- thread-level Work summary, or a NULL counter does not establish zero.
 COUNT(*) FILTER (WHERE e.user_turns>0 OR (e.user_turns=0 AND (e.session<>'' OR e.source_agent='Pi CLI') AND
   (e.agent IN ('Codex','Pi','Antigravity','Gemini','DeepSeek Harness')
     OR (e.agent='ChatGPT Work' AND e.unsplit=0)))),COUNT(*),
 SUM(cache_input), SUM(read_known), SUM(cache_write), SUM(write_known),
 SUM(plain_input), SUM(plain_known), SUM(read_known AND write_known AND plain_known), SUM(tool_input),
 COALESCE(SUM(ttft_ms),0),COUNT(ttft_ms),COALESCE(SUM(generation_ms),0),
 COALESCE(SUM(generated_tokens),0),COUNT(generation_ms),COALESCE(SUM(estimated),0),
 -- Per-request billing data stays inside this local query. Only the aggregate
 -- amounts and coverage enter the hour cache or the browser.
 json_group_array(json_array(e.ts,input,CASE WHEN read_known THEN cached ELSE -1 END,cache_write,output,
  -- Keep the native Pi agent/directory while using compatible final receipt
  -- evidence for Grok API. -1 is an explicit conflict, 2 is an absent tier.
  COALESCE(CASE WHEN e.provider='Grok API' THEN (
    SELECT CASE WHEN MAX(g.unpriced_tier)=1 OR MIN(g.fast)<>MAX(g.fast) THEN -1 ELSE MAX(g.fast) END
     FROM events g WHERE g.id=e.id AND g.provider=e.provider AND g.model=e.model
       AND g.input=e.input AND g.cached=e.cached AND g.output=e.output
   ) ELSE fast END,2)))
 FILTER (WHERE input+output>0 AND unsplit=0 AND unpriced_tier=0 AND invocation_start=0)
 FROM measured_events e LEFT JOIN cursor_switch cs ON cs.id=1
 -- A deleted journal can still win deduplication. Borrow only the directory
 -- from matching copies, and only when they agree on a single path.
 LEFT JOIN (SELECT rowid AS ref, dir AS fork_dir, dir_id AS fork_id FROM events)
 ON ref=CASE WHEN (e.dir_id=?2 AND e.agent='Antigravity')
  OR e.file IN (SELECT file FROM files WHERE instr(stamp,?4)=0 AND agent IN
    ('Codex','ChatGPT Work','Pi','Antigravity','Antigravity CLI','Gemini CLI','DeepSeek Harness')) THEN (
  SELECT MIN(f.rowid) FROM events f
  WHERE f.id=e.id AND f.agent=e.agent AND f.source_agent=e.source_agent AND f.session=e.session AND f.ts=e.ts
   AND f.input=e.input AND f.output=e.output AND f.cached=e.cached AND f.unsplit=e.unsplit
   AND f.dir_id NOT IN (?2,'')
   AND ((e.dir_id=?2 AND f.dir_id<>?3)
        OR f.file IN (SELECT file FROM files WHERE instr(stamp,?4)>0))
  HAVING COUNT(DISTINCT f.dir_id)=1
 ) END
 -- A checkout may also have been used through another local client.
 -- Never project a workspace root onto an imported billing receipt.
 LEFT JOIN orca_worktrees w ON w.tree_id=COALESCE(fork_id,e.dir_id)
  -- A manual rule owns both paths, including reuse after the cutoff.
  AND NOT EXISTS (SELECT 1 FROM directory_moves x WHERE w.tree_id IN (x.old_id,x.new_id))
  AND e.file IN (SELECT file FROM files WHERE agent IN
    ('Codex','ChatGPT Work','Pi','Antigravity','Antigravity CLI','Gemini CLI','DeepSeek Harness'))
 -- Confirmed moves are time bounded. The original receipt stays
 -- intact and each old path can join at most one rule.
 LEFT JOIN directory_moves m ON m.old_id=COALESCE(w.root_id,fork_id,e.dir_id) AND e.ts<m.before_ts
 LEFT JOIN event_timings t ON input+output+unsplit>0 AND t.rowid = (
  SELECT MIN(rowid) FROM event_timings WHERE id=e.id
 )
 WHERE ts>=?1 AND (input+output+unsplit>0 OR e.user_turns>0)
 AND (e.agent!='ChatGPT Work' OR e.unsplit=0 OR NOT EXISTS (
  SELECT 1 FROM events w WHERE w.session=e.session AND w.agent='ChatGPT Work' AND w.input+w.output>0
 ))
 GROUP BY bucket,effective_agent,effective_provider,model,effort,fast,cursor_model,effective_dir,effective_dir_id ORDER BY 1`, start, legacyMultiID, emptyID, workspaceVersion)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Row{}
	unknownIDs := map[string]bool{
		"": true, emptyID: true, collect.Hash("."): true, collect.Hash("/"): true,
	}
	for rows.Next() {
		var r Row
		var bucket int64
		var charges, sessionData []byte
		var observations int64
		if err = rows.Scan(&bucket, &r.Agent, &r.Provider, &r.Model, &r.Effort, &r.Fast, &r.CursorModel, &r.Dir, &r.dirID,
			&r.Input, &r.Cached, &r.Output, &r.Unsplit, &r.Calls,
			&r.Questions, &r.MissingSession, &sessionData, &r.TurnsKnown, &observations,
			&r.CacheInput, &r.CacheReadCalls, &r.CacheWrite, &r.CacheWriteCalls,
			&r.PlainInput, &r.PlainCalls, &r.SplitCalls, &r.ToolInput, &r.TTFTms, &r.TTFTSamples,
			&r.GenerationMS, &r.GeneratedTokens, &r.TPSSamples, &r.EstimatedSamples, &charges); err != nil {
			return nil, err
		}
		r.TurnsUnknown = observations - r.TurnsKnown
		if r.Questions > r.MissingSession {
			// Source adapters already namespace and hash the session. Send a
			// separate opaque key, never a database value or a journal ID.
			var keys []string
			if err := json.Unmarshal(sessionData, &keys); err != nil {
				return nil, err
			}
			for i, key := range keys {
				keys[i] = collect.Hash("usage-session", key)[:20]
			}
			slices.Sort(keys)
			r.SessionKeys = strings.Join(keys, ",")
		}
		var requests [][6]int64
		if err := json.Unmarshal(charges, &requests); err != nil {
			return nil, err
		}
		// SQLite may encounter duplicates in a different order on the
		// incremental path. Keep floating point accumulation deterministic.
		if len(requests) > 1 {
			slices.SortFunc(requests, func(a, b [6]int64) int { return slices.Compare(a[:], b[:]) })
		}
		for _, q := range requests {
			if q[5] < 0 {
				continue
			}
			count, approx := max(r.PricedCNY, r.PricedUSD), r.Inferred
			book.Charge(&r.Estimate, r.Provider, r.Model, q[5] == 1, pricing.Request(q[:5]))
			if q[5] == 2 && max(r.PricedCNY, r.PricedUSD) > count && approx == r.Inferred {
				r.Inferred++
			}
		}
		// Keep the original receipt intact. Use its path hash to distinguish
		// placeholders from real folders with the same basename. Old multi-root
		// receipts may survive after their original journal has disappeared.
		if (r.Dir == "未识别" && unknownIDs[r.dirID]) ||
			(r.Dir == "多工作区" && r.dirID == legacyMultiID && r.Agent == "Antigravity") {
			r.Dir, r.dirID = defaultDir, ""
			// Missing client receipts do not establish a filesystem deletion.
			// Classify by effective client, independently of the model and billing route.
			switch r.Agent {
			case "Grok Bot":
				r.Dir = automationDir
			case "Cursor", "Grok Build", "Grok", "Grok CLI":
				r.Dir = deletedDir
			}
		}
		r.setBucket(bucket)
		r.Total = r.Input + r.Output + r.Unsplit
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) Quotas(ctx context.Context) ([]collect.Quota, error) {
	return s.quotasAt(ctx, time.Now().Unix())
}

func (s *Store) quotasAt(ctx context.Context, now int64) ([]collect.Quota, error) {
	// Random per database, stable across browsers, account switches and
	// restarts. Never display a substring of the provider or local ID.
	var seed []byte
	if err := s.accountReader.QueryRowContext(ctx, "SELECT seed FROM alias_seed WHERE id=1").Scan(&seed); err != nil {
		return nil, err
	}
	// Only fall back to the anonymous Codex journal when no live identity
	// has been observed. A log file cannot identify the CLI's current login.
	// A newer Google callback supersedes a failed manual reading without
	// changing the independent retry deadline, including after a restart.
	rows, err := s.accountReader.QueryContext(ctx, `
	SELECT a.payload,active.id IS NULL,`+snapshotFailedSQL+`,a.ts FROM account_snapshots a
	JOIN current_polls p USING(source,id)
	LEFT JOIN active_accounts active ON active.source=a.source AND active.id=a.id
	UNION ALL
	SELECT q.payload,0,0,q.ts FROM quotas q WHERE
	  (q.id!='codex' OR NOT EXISTS(SELECT 1 FROM account_snapshots WHERE source='codex'))
	ORDER BY 2,4 DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []collect.Quota{}
	seen := map[string]bool{}
	for rows.Next() {
		var b string
		var q collect.Quota
		var inactive, failed bool
		var at int64
		if err = rows.Scan(&b, &inactive, &failed, &at); err != nil {
			return nil, err
		}
		if err = s.decodeQuota([]byte(b), &q); err != nil {
			return nil, err
		}
		if !seen[q.ID] {
			q.Inactive = inactive
			q.Failed = failed && !inactive
			q.Stale = inactive || q.Failed || now-at >= int64((2*quotaInterval)/time.Second)
			if q.ID == "codex" {
				q.Unidentified = true
			}
			const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
			digest := sha256.Sum256(append(seed, q.ID...))
			q.Suffix = string([]byte{alphabet[digest[0]&31], alphabet[digest[1]&31], alphabet[digest[2]&31]})
			out = append(out, q)
			seen[q.ID] = true
		}
	}
	return out, rows.Err()
}
