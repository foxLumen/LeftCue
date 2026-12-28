package local

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"
)

// The persisted table is a projection of queryRows, before directory display
// names, deletion checks or parent-path disambiguation. Store neither full
// paths nor precomputed ratios. A bucket is relative to hourEpoch, even
// in time zones whose UTC offset is not an integral hour.
const hoursSchema = `
CREATE TABLE IF NOT EXISTS hourly_state (
 id INTEGER PRIMARY KEY CHECK(id=1), epoch INTEGER NOT NULL, format INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS hourly_dirty (bucket INTEGER PRIMARY KEY);
CREATE TABLE IF NOT EXISTS hourly_rows (bucket INTEGER PRIMARY KEY, payload BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS event_questions ON events(ts) WHERE users>0 AND input+output+unsplit=0;
CREATE INDEX IF NOT EXISTS work_detail_sessions ON events(session) WHERE agent='ChatGPT Work' AND input+output>0;
CREATE INDEX IF NOT EXISTS work_summary_sessions ON events(session) WHERE agent='ChatGPT Work' AND unsplit>0;
`

// Scan the disjoint activity and detached question indexes. Only
// candidate IDs need a global winner lookup; applying the time constraint
// to all copies would double-count archived forks and API receipts.
const changedHoursQuery = `WITH candidates AS MATERIALIZED (
 SELECT e.rowid AS rid,e.* FROM hourly_dirty d CROSS JOIN events e
 WHERE e.ts>=?1+d.bucket*3600 AND e.ts<?1+(d.bucket+1)*3600 AND e.input+e.output+e.unsplit>0
 UNION ALL
 SELECT e.rowid AS rid,e.* FROM hourly_dirty d CROSS JOIN events e
 WHERE e.ts>=?1+d.bucket*3600 AND e.ts<?1+(d.bucket+1)*3600 AND e.users>0 AND e.input+e.output+e.unsplit=0
), counted_events AS (
 SELECT * FROM candidates c WHERE
 (c.rid=(SELECT min(rowid) FROM events WHERE id=c.id) AND ` + countedPredicate + `)
 OR (c.provider='Grok API' AND c.session<>'' AND c.rid=(
   SELECT min(rowid) FROM events WHERE id=c.id AND provider='Grok API' AND session<>''
 ))
), measured_events AS (` + measuredQuery + `) `

// Dirty markers and the source writes share a transaction. This covers CLI
// imports, enrichment without a new event, removals and attribution changes.
// Do not pay the per-event cost until the first materialization exists.
func hourTriggers(replace bool) string {
	var b strings.Builder
	trigger := func(table, op, body string) {
		if replace {
			fmt.Fprintf(&b, "DROP TRIGGER IF EXISTS hourly_v1_%s_%s;\n", table, op)
		}
		fmt.Fprintf(&b, `CREATE TRIGGER IF NOT EXISTS hourly_v1_%s_%s AFTER %s ON %s
 WHEN EXISTS (SELECT 1 FROM hourly_state) BEGIN %s END;
`, table, op, op, table, body)
	}
	mark := func(from, condition string) string {
		return `INSERT INTO hourly_dirty SELECT (e.ts-h.epoch)/3600 FROM hourly_state h CROSS JOIN ` + from + ` e
 WHERE e.ts>=h.epoch AND (` + condition + `) ON CONFLICT DO NOTHING;
`
	}
	// Cursor/Pi matching has a +/-10 s window and requires a unique match
	// on BOTH sides. An ambiguous third observation can change a neighbour
	// two edges away. Mark the adjacent hour only at actual boundaries.
	nearCursor := func(from, condition string) string {
		return `INSERT INTO hourly_dirty SELECT (e.ts+hops.dt-h.epoch)/3600
		FROM hourly_state h CROSS JOIN ` + from + ` e CROSS JOIN (SELECT -20 AS dt UNION ALL SELECT 20) hops
		WHERE (e.agent='Cursor' OR e.bridge='cursor-agent') AND e.ts+hops.dt>=h.epoch AND (` + condition + `) ON CONFLICT DO NOTHING;
`
	}
	for _, op := range []string{"INSERT", "DELETE", "UPDATE"} {
		refs := []string{"NEW"}
		if op == "DELETE" {
			refs = []string{"OLD"}
		} else if op == "UPDATE" {
			refs = []string{"OLD", "NEW"}
		}
		var events, related, trees, moves string
		for _, ref := range refs {
			// An archived copy or a preferred native Grok record may win
			// in a different hour. Work detail can hide a summary anywhere.
			related += mark("events", "e.id="+ref+".id")
			related += nearCursor("events", "e.id="+ref+".id")
			events += nearCursor("(SELECT "+ref+".ts AS ts,"+ref+".agent AS agent,"+ref+".bridge AS bridge)", "1")
			events += mark("(SELECT "+ref+".ts AS ts)", "1")
			// A native response can replace a receipt in a different hour.
			events += mark("events", "e.invocation_start>0 AND e.session="+ref+".session AND "+ref+".agent='Codex' AND "+ref+".ts BETWEEN e.invocation_start AND e.ts")
			events += mark("events", ref+".pi_response_key<>'' AND e.id="+ref+".pi_response_key")
			events += mark("events", ref+".agent='ChatGPT Work' AND e.agent='ChatGPT Work' AND e.unsplit>0 AND e.session="+ref+".session")
			trees += mark("events", "e.dir_id="+ref+".tree_id")
			moves += mark("events", "e.dir_id IN ("+ref+".old_id,"+ref+".new_id)")
		}
		trigger("events", op, events+related)
		for _, table := range []string{"event_cache", "event_timings", "gemini_provider_evidence"} {
			trigger(table, op, related)
		}
		trigger("orca_worktrees", op, trees)
		trigger("directory_moves", op, moves)
	}
	// A NULL subscription boundary means unknown on both sides. Unlike
	// the display rename, setting it also changes events before the cutoff.
	trigger("cursor_switch", "UPDATE", mark("events", `e.provider='未识别' AND (
	 (`+cursorBillingRoute+` AND (e.ts>=OLD.cutoff) IS NOT (e.ts>=NEW.cutoff))
	 OR (e.agent='Cursor' AND (e.ts>=coalesce(OLD.build_cutoff,9223372036854775807))<>(e.ts>=coalesce(NEW.build_cutoff,9223372036854775807))))`))
	trigger("files", "UPDATE", `DELETE FROM hourly_state WHERE OLD.agent<>NEW.agent
 OR (instr(OLD.stamp, '`+workspaceVersion+`')>0)<>(instr(NEW.stamp, '`+workspaceVersion+`')>0);`)
	return b.String()
}

const hourFormat = 8

type hourRow struct {
	Row
	ID string
}

func hourState(ctx context.Context, tx *sql.Tx) (ready, dirty bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM hourly_state WHERE epoch=? AND format=?),
 EXISTS(SELECT 1 FROM hourly_dirty)`, hourEpoch(), hourFormat).Scan(&ready, &dirty)
	return
}

// A read concurrent with a scan sees one consistent WAL snapshot, including
// invalidations. Never serve stale buckets and never acquire a writer on GET.
func readHours(ctx context.Context, tx *sql.Tx) ([]Row, error) {
	ready, dirty, err := hourState(ctx, tx)
	if err != nil {
		return nil, err
	}
	if !ready {
		return queryRows(ctx, tx)
	}
	rows, err := tx.QueryContext(ctx, `SELECT bucket,payload FROM hourly_rows
	WHERE bucket NOT IN (SELECT bucket FROM hourly_dirty) ORDER BY bucket`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Row{}
	for rows.Next() {
		var bucket int64
		var data []byte
		if err := rows.Scan(&bucket, &data); err != nil {
			return nil, err
		}
		entries := decodeHour(bucket, data)
		if entries == nil {
			rows.Close()
			return queryRows(ctx, tx)
		}
		out = append(out, entries...)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if dirty {
		fresh, err := queryUsageRows(ctx, tx, true)
		if err != nil {
			return nil, err
		}
		out = append(out, fresh...)
		slices.SortStableFunc(out, func(a, b Row) int { return int(a.bucket - b.bucket) })
	}
	return out, nil
}

func (r *Row) setBucket(bucket int64) {
	r.bucket = bucket
	t := time.Unix(hourEpoch()+bucket*3600, 0).Local()
	r.Day, r.Hour = calendarDay(t), t.Hour()
}

type hourVersion struct {
	revision int64
	switches CursorSwitch
}

func readHourVersion(ctx context.Context, tx *sql.Tx) (hourVersion, error) {
	var v hourVersion
	err := tx.QueryRowContext(ctx, `SELECT revision,at_text,build_at
		FROM usage_revision CROSS JOIN cursor_switch`).Scan(&v.revision, &v.switches.At, &v.switches.BuildAt)
	return v, err
}

// Compute once per batch outside the write transaction. Refuse to clear
// markers if any import or setting changed while we were aggregating.
func (s *Store) rebuildHours(ctx context.Context) error {
	read, err := s.reader.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer read.Rollback()
	ready, dirty, err := hourState(ctx, read)
	if err != nil || (ready && !dirty) {
		return err
	}
	version, err := readHourVersion(ctx, read)
	if err != nil {
		return err
	}
	rows, err := queryUsageRows(ctx, read, ready)
	if err != nil {
		return err
	}
	if err = read.Rollback(); err != nil {
		return err
	}
	groups := map[int64][]hourRow{}
	for _, r := range rows {
		groups[r.bucket] = append(groups[r.bucket], hourRow{r, r.dirID})
	}
	payloads := make(map[int64][]byte, len(groups))
	for k, v := range groups {
		payloads[k], err = json.Marshal(v)
		if err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := readHourVersion(ctx, tx)
	if err != nil || current != version {
		return err
	}
	// Another batch may already have published this very snapshot.
	stillReady, stillDirty, err := hourState(ctx, tx)
	if err != nil || ready != stillReady || dirty != stillDirty {
		return err
	}
	if ready {
		_, err = tx.ExecContext(ctx, "DELETE FROM hourly_rows WHERE bucket IN (SELECT bucket FROM hourly_dirty)")
	} else {
		_, err = tx.ExecContext(ctx, "DELETE FROM hourly_rows")
	}
	if err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO hourly_rows(bucket,payload) VALUES(?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for bucket, data := range payloads {
		if _, err := stmt.ExecContext(ctx, bucket, data); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM hourly_dirty"); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO hourly_state VALUES(1,?,?)", hourEpoch(), hourFormat); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) updateHours(ctx context.Context) {
	if err := s.rebuildHours(ctx); err != nil && !errors.Is(err, context.Canceled) {
		log.Print("未能更新小时汇总，将按已提交的用量重新计算：", err)
	}
}
