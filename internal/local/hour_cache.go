package local

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
)

// Keep the latest change per bucket, including deletion of its last row.
// REPLACE allocates a new sequence even if the same bucket changes twice.
// An existing database starts with an empty index and a full first read.
// Triggers also cover writes from another process, in its own transaction.
const hourChangeSchema = `
CREATE TABLE IF NOT EXISTS hourly_changes (
 seq INTEGER PRIMARY KEY AUTOINCREMENT, bucket INTEGER NOT NULL UNIQUE
);
CREATE TRIGGER IF NOT EXISTS hourly_changes_insert AFTER INSERT ON hourly_rows BEGIN
 INSERT OR REPLACE INTO hourly_changes(bucket) VALUES(NEW.bucket);
END;
CREATE TRIGGER IF NOT EXISTS hourly_changes_delete AFTER DELETE ON hourly_rows BEGIN
 INSERT OR REPLACE INTO hourly_changes(bucket) VALUES(OLD.bucket);
END;
CREATE TRIGGER IF NOT EXISTS hourly_changes_update AFTER UPDATE ON hourly_rows BEGIN
 INSERT OR REPLACE INTO hourly_changes(bucket) VALUES(OLD.bucket),(NEW.bucket);
END;
`

// Cached entries precede directory labeling. A single rename can change
// the display names of unrelated rows in otherwise unchanged hours.
type hourCache struct {
	seq    int64
	byHour map[int64][]Row
	count  int
}

func decodeHour(bucket int64, data []byte) []Row {
	var entries []hourRow
	if json.Unmarshal(data, &entries) != nil || len(entries) == 0 {
		return nil
	}
	out := make([]Row, len(entries))
	for i, e := range entries {
		out[i] = e.Row
		out[i].dirID = e.ID
		out[i].setBucket(bucket)
	}
	return out
}

// The version, changed payloads and deletion markers must come from the
// same read transaction. Never advance the cursor on a failed read.
func loadHours(ctx context.Context, tx *sql.Tx, previous *hourCache) ([]Row, *hourCache, error) {
	ready, dirty, err := hourState(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	if !ready || dirty {
		// An in-progress scan can have live changes not yet published to hourly_rows.
		rows, err := readHours(ctx, tx)
		return rows, nil, err
	}
	next := &hourCache{}
	if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(seq),0) FROM hourly_changes").Scan(&next.seq); err != nil {
		return nil, nil, err
	}
	if previous == nil || next.seq < previous.seq {
		next.byHour = make(map[int64][]Row)
		err = next.read(ctx, tx, "SELECT bucket,payload,0 FROM hourly_rows")
	} else if previous.seq == next.seq {
		next = previous
	} else {
		next.byHour = maps.Clone(previous.byHour)
		next.count = previous.count
		err = next.read(ctx, tx, `SELECT c.bucket,h.payload,h.bucket IS NULL FROM hourly_changes c
			LEFT JOIN hourly_rows h ON h.bucket=c.bucket WHERE c.seq>?`, previous.seq)
	}
	if errors.Is(err, errInvalidHour) {
		full, err := queryRows(ctx, tx)
		return full, nil, err
	}
	if err != nil {
		return nil, nil, err
	}
	out := make([]Row, 0, next.count)
	for _, bucket := range slices.Sorted(maps.Keys(next.byHour)) {
		out = append(out, next.byHour[bucket]...)
	}
	return out, next, nil
}

var errInvalidHour = errors.New("invalid stored hour")

func (c *hourCache) read(ctx context.Context, tx *sql.Tx, query string, args ...any) error {
	changes, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer changes.Close()
	for changes.Next() {
		var bucket int64
		var data []byte
		var deleted bool
		if err := changes.Scan(&bucket, &data, &deleted); err != nil {
			return err
		}
		c.count -= len(c.byHour[bucket])
		if deleted {
			delete(c.byHour, bucket)
			continue
		}
		rows := decodeHour(bucket, data)
		if rows == nil {
			return errInvalidHour
		}
		c.byHour[bucket] = rows
		c.count += len(rows)
	}
	return changes.Err()
}
