package local

// An export has no Pi message ID. Match only a one-to-one signature in a
// small window, preferring the local event (directory and timing included).
// A small output discrepancy is allowed only with a strong cache signature.
// Resolve at read time, so scan order and later overlapping exports do not
// affect the winner. The input tables remain available for reconciliation.
const coverageSchema = `
CREATE INDEX IF NOT EXISTS cursor_local ON events(id)
 WHERE bridge='cursor-agent' AND input>0;
CREATE INDEX IF NOT EXISTS cursor_export ON events(model,input,cached,ts)
 WHERE agent='Cursor' AND session='';
CREATE VIEW IF NOT EXISTS cursor_matches AS
 WITH matches AS MATERIALIZED (
  SELECT DISTINCT p.id AS local_id, c.id AS csv_id
  FROM events p CROSS JOIN events c
  WHERE p.bridge='cursor-agent' AND p.agent='Pi' AND p.provider='未识别' AND p.session<>'' AND p.input>0
    AND c.agent='Cursor' AND c.provider='未识别' AND c.session='' AND c.model=p.model
    AND c.input=p.input AND c.cached=p.cached
    AND c.ts BETWEEN p.ts-10 AND p.ts+10
    AND (c.output=p.output OR
      (p.input>=1024 AND p.cached>0 AND abs(c.output-p.output)<=16))
 )
 SELECT local_id,csv_id FROM matches
 WHERE local_id IN (SELECT local_id FROM matches GROUP BY local_id HAVING COUNT(*)=1)
   AND csv_id IN (SELECT csv_id FROM matches GROUP BY csv_id HAVING COUNT(*)=1);
CREATE VIEW IF NOT EXISTS cursor_overlap AS SELECT csv_id FROM cursor_matches;
CREATE INDEX IF NOT EXISTS native_api ON events(id)
 WHERE provider='Grok API' AND session<>'';
-- A CLI receipt covers one completed, ephemeral execution.
-- Match the original usage time, never the later time of ingestion. A
-- prompt alone or an unrelated continuation cannot replace a receipt.
CREATE INDEX IF NOT EXISTS exec_receipts ON events(session) WHERE invocation_start>0;
CREATE INDEX IF NOT EXISTS pi_native_response ON events(pi_response_key) WHERE pi_response_key<>'';
CREATE VIEW IF NOT EXISTS covered_exec_receipts AS
 SELECT r.id FROM events r WHERE r.invocation_start>0 AND EXISTS (
  SELECT 1 FROM events n WHERE n.agent=r.agent AND n.session=r.session
   AND n.input+n.output+n.unsplit>0 AND n.input+n.output>0 AND n.invocation_start=0
   AND n.ts BETWEEN r.invocation_start AND r.ts
 );
CREATE VIEW IF NOT EXISTS counted_events AS
 SELECT * FROM unique_events
 WHERE ` + countedPredicate + `
 UNION ALL
 -- Prefer the native Pi agent and directory, even if an API export
 -- arrived first or a later refresh replaced the journal's SQLite row.
 SELECT * FROM events WHERE rowid IN (
   SELECT MIN(rowid) FROM events WHERE provider='Grok API' AND session<>'' GROUP BY id
 );
`

const countedPredicate = `(invocation_start=0 OR id NOT IN (SELECT id FROM covered_exec_receipts))
   AND (source_agent!='Pi CLI' OR id NOT IN (SELECT pi_response_key FROM events WHERE pi_response_key<>'' AND input+output>0))
   AND (agent!='Cursor' OR id NOT IN (SELECT csv_id FROM cursor_overlap))
   AND (provider!='Grok API' OR id NOT IN (
     SELECT id FROM events WHERE provider='Grok API' AND session<>''
   ))`
