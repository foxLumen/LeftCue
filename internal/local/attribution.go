package local

import "database/sql"

// The old Agent field held either a caller or a bridge, never both.
// Recover the executor from the journal type even if the file is gone.
// Use the CLI fallback only for standalone Grok receipts. Preserve all rowids,
// request IDs and measurements, including copies that lost deduplication.
const migrateAttribution = `
ALTER TABLE events ADD COLUMN caller TEXT NOT NULL DEFAULT '';
ALTER TABLE events ADD COLUMN bridge TEXT NOT NULL DEFAULT '';
DELETE FROM hourly_state;
UPDATE events SET caller='Orca',
 agent=COALESCE((SELECT agent FROM files WHERE file=events.file AND agent IN ('Pi','Codex')),
  CASE WHEN provider='Grok API' AND session='' THEN 'Grok CLI' ELSE '未识别' END)
 WHERE lower(trim(agent))='orca';
UPDATE events SET agent='Pi', bridge='cursor-agent'
 WHERE agent='Cursor' AND session<>'' AND file IN (SELECT file FROM files WHERE agent='Pi');
-- Codex checkpoints may still contain an Orca session header or an
-- unfinished turn. Leave unrelated large rollouts ready to resume.
DELETE FROM journal_progress WHERE file IN (
 SELECT file FROM files f WHERE f.agent='Codex' AND (
  EXISTS (SELECT 1 FROM events e WHERE e.file=f.file AND e.caller='Orca')
  OR NOT EXISTS (SELECT 1 FROM events e WHERE e.file=f.file)
 ));
-- Some legacy databases kept a standalone copy of the old match query.
DROP VIEW IF EXISTS cursor_overlap;
DROP VIEW IF EXISTS cursor_matches;
DROP INDEX IF EXISTS cursor_local;
UPDATE usage_revision SET revision=revision+1;
`

// The event label came from the client metadata. A journal may be copied
// between clients, so files.agent cannot reconstruct this distinction.
// Keep file keys, rowids and request/session identities intact.
const migrateProductAgents = `
ALTER TABLE events ADD COLUMN source_agent TEXT NOT NULL DEFAULT '';
DELETE FROM hourly_state;
DROP VIEW IF EXISTS measured_events;
DROP TRIGGER IF EXISTS gemini_question_delete;
DROP TRIGGER IF EXISTS gemini_link_events_INSERT;
DROP TRIGGER IF EXISTS gemini_link_events_UPDATE;
DROP TRIGGER IF EXISTS gemini_link_events_DELETE;
UPDATE events SET source_agent=agent,
 agent=CASE agent WHEN 'Gemini CLI' THEN 'Gemini' ELSE 'Antigravity' END
 WHERE agent IN ('Gemini CLI','Antigravity','Antigravity CLI');
UPDATE usage_revision SET revision=revision+1;
`

// Install the matching view and dirty-hour triggers in the same transaction
// as the backfill. Cache-only readers must see the new attribution immediately.
func initAttribution(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var legacy, splitSource, addReceipts bool
	if err = tx.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM pragma_table_info('events') WHERE name='caller'),
  NOT EXISTS(SELECT 1 FROM pragma_table_info('events') WHERE name='source_agent'),
  NOT EXISTS(SELECT 1 FROM pragma_table_info('events') WHERE name='invocation_start')`).Scan(&legacy, &splitSource, &addReceipts); err != nil {
		return err
	}
	if legacy {
		if _, err = tx.Exec(migrateAttribution); err != nil {
			return err
		}
	}
	if splitSource {
		if _, err = tx.Exec(migrateProductAgents); err != nil {
			return err
		}
	}
	if addReceipts {
		if _, err = tx.Exec(`
   ALTER TABLE events ADD COLUMN invocation_start INTEGER NOT NULL DEFAULT 0;
   ALTER TABLE events ADD COLUMN pi_response_key TEXT NOT NULL DEFAULT '';
   DROP VIEW IF EXISTS measured_events;
   DROP VIEW IF EXISTS counted_events;
   DELETE FROM hourly_state;
   UPDATE usage_revision SET revision=revision+1;
  `); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(coverageSchema + cacheSchema + hourTriggers(legacy || addReceipts) + geminiQuestionSchema); err != nil {
		return err
	}
	return tx.Commit()
}
