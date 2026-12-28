package local

import (
	"context"
	"database/sql"
	"encoding/json"

	"leftcue/internal/collect"
)

// Apply verified calls to the selected turn only. Time narrows a match on
// the target's own session ID, and never establishes a link by itself.
// Keep earlier positive evidence when the caller later prunes its history.
func (s *Store) linkCallers(ctx context.Context, sources []collect.Source) error {
	var links []collect.CallerLink
	for _, source := range sources {
		links = append(links, source.CallerLinks...)
	}
	data, err := json.Marshal(links)
	if err != nil {
		return err
	}
	tx, before, err := s.beginUsage(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = applyCallerLinks(ctx, tx, string(data)); err != nil {
		return err
	}
	// A Pi --no-session transcript can omit the session header. Its exact
	// provider-scoped response digest still identifies the individual reply.
	if _, err = tx.ExecContext(ctx, `UPDATE events AS native SET caller=r.caller, source_agent='Pi CLI'
 FROM events r WHERE native.pi_response_key<>'' AND native.pi_response_key=r.id
 AND native.agent='Pi' AND native.caller='' AND native.source_agent=''
 AND r.agent='Pi' AND r.source_agent='Pi CLI' AND r.pi_response_key=''`); err != nil {
		return err
	}
	return commitUsage(ctx, tx, before)
}

// The sparse receipt index also supplies provenance when a native rollout
// arrives later. Exclude ambiguous owners and retain direct journal evidence.
func applyCallerLinks(ctx context.Context, tx *sql.Tx, data string) error {
	_, err := tx.ExecContext(ctx, `WITH links(agent,source,session,caller,start,finish) AS MATERIALIZED (
  SELECT value->>'Agent',value->>'SourceAgent',value->>'Session',value->>'Caller',
         value->>'StartedAt',value->>'EndedAt' FROM json_each(?) WHERE value->>'StartedAt'>0
  UNION ALL
  SELECT agent,source_agent,session,caller,invocation_start,ts FROM events WHERE invocation_start>0
 ), candidates(rid,owner,client) AS (
  SELECT e.rowid,l.caller,l.source
  FROM links l CROSS JOIN events e INDEXED BY event_activity
  WHERE e.ts BETWEEN l.start AND l.finish AND e.input+e.output+e.unsplit>0
    AND e.session=l.session AND e.agent=l.agent
  UNION ALL
  SELECT e.rowid,l.caller,l.source
  FROM links l CROSS JOIN events e INDEXED BY event_questions
  WHERE e.ts BETWEEN l.start AND l.finish AND e.users>0 AND e.input+e.output+e.unsplit=0
    AND e.session=l.session AND e.agent=l.agent
 ), matched AS MATERIALIZED (
  SELECT rid,min(c.owner) AS owner,min(c.client) AS client
  FROM candidates c JOIN events e ON e.rowid=c.rid
  WHERE e.session<>'' AND c.owner<>'' AND e.invocation_start=0
    AND e.caller='' AND (e.source_agent='' OR e.source_agent=c.client)
  GROUP BY rid
  HAVING min(c.owner)=max(c.owner) AND min(c.client)=max(c.client)
 )
 UPDATE events SET caller=owner, source_agent=client
 FROM matched WHERE events.rowid=matched.rid`, data)
	return err
}

// A caller index or an additional copy with a session header may appear
// later. Fill gaps only when the response and all original counters agree.
func updatePiEvidence(ctx context.Context, tx *sql.Tx, key string, events []collect.Event) error {
	for _, e := range events {
		if e.Caller == "" && e.Session == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE events SET
     caller=CASE WHEN caller='' THEN ?1 ELSE caller END,
     session=CASE WHEN session='' THEN ?2 ELSE session END
     WHERE file=?3 AND id=?4 AND agent='Pi' AND source_agent='Pi CLI'
       AND (ts,model,provider,input,cached,output)=(?5,?6,?7,?8,?9,?10)
       AND ((caller='' AND ?1<>'') OR (session='' AND ?2<>''))`,
			e.Caller, e.Session, key, e.ID, e.At, e.Model, e.Provider, e.Input, e.Cached, e.Output); err != nil {
			return err
		}
	}
	return nil
}
