package local

import (
	"context"
	"crypto/rand"
	"database/sql"
	"net/url"
	"path/filepath"
	"time"
)

// Read from the same WAL without occupying the single ingestion connection.
// Only the persisted usage database is opened here, never an agent journal.
func openSnapshotReader(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: "mode=ro&_pragma=busy_timeout(3000)"}
	reader, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	// Separate single-connection pools keep account reads independent of a
	// cold usage aggregation while still serializing concurrent aggregations.
	reader.SetMaxOpenConns(1)
	return reader, nil
}

// total_changes() is local to this transaction's reserved connection. Take
// the baseline inside the transaction so replaying identical uploads is free.
func (s *Store) beginUsage(ctx context.Context) (*sql.Tx, int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, err
	}
	var before int64
	if err = tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&before); err != nil {
		tx.Rollback()
		return nil, 0, err
	}
	return tx, before, nil
}

// Enriching an old receipt can change the rollup without adding a record.
// Advance the revision in the same transaction so a failed import preserves it.
func commitUsage(ctx context.Context, tx *sql.Tx, before int64) error {
	if _, err := tx.ExecContext(ctx, "UPDATE usage_revision SET revision=revision+1 WHERE total_changes()>?", before); err != nil {
		return err
	}
	return tx.Commit()
}

type usageKey struct {
	revision int64
	switches CursorSwitch
	zone     *time.Location
	directoryIndex
}

// Published rows are immutable. Status, current time, catalog, accounts and
// quotas have their own lifetimes and must never be cached in this object.
type usageRollup struct {
	version        string
	delta          *rowDelta
	hours          *hourCache
	key            usageKey
	rows           []Row
	directoryPaths map[string]string
}

func (s *Store) usage(ctx context.Context) (*usageRollup, error) {
	tx, err := s.reader.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Read the key and group events in a single SQLite snapshot. A concurrent
	// commit will be observed by the next reader, even for same-second changes.
	version, err := readHourVersion(ctx, tx)
	if err != nil {
		return nil, err
	}
	key := usageKey{revision: version.revision, switches: version.switches, zone: time.Local, directoryIndex: s.directoryIndex()}
	prev := s.rollup.Load()
	var hours *hourCache
	if prev != nil {
		if prev.key == key {
			return prev, nil
		}
		if prev.key.zone == key.zone {
			hours = prev.hours
		}
	}
	rows, hours, err := loadHours(ctx, tx, hours)
	if err != nil {
		return nil, err
	}
	paths := key.display(rows)
	// Opaque per-snapshot token. A restart or a new directory index can
	// invalidate rows even when the SQLite revision has not changed.
	result := &usageRollup{version: rand.Text(), key: key, hours: hours, rows: rows, directoryPaths: paths}
	if prev != nil {
		result.delta = diffRows(prev, rows)
	}
	s.rollup.Store(result)
	return result, nil
}
