package local

import "leftcue/internal/collect"

// Observations supplement an existing event. The view selects one compatible
// observation after event deduplication. A Grok receipt takes precedence over a
// legacy CSV which sometimes filled absent read counters with zero. Matching the
// original totals prevents attaching an incompatible breakdown to a reused ID.
const cacheSchema = `
CREATE TABLE IF NOT EXISTS event_cache (
 file TEXT NOT NULL, id TEXT NOT NULL, priority INTEGER NOT NULL,
 source_input INTEGER NOT NULL, source_read INTEGER NOT NULL, source_output INTEGER NOT NULL,
 read_known INTEGER NOT NULL, cache_write INTEGER, plain_input INTEGER,
 tool_input INTEGER NOT NULL, reasoning INTEGER NOT NULL, raw_total INTEGER NOT NULL,
 PRIMARY KEY(file,id)
);
CREATE INDEX IF NOT EXISTS cache_ids ON event_cache(id,priority DESC);
CREATE VIEW IF NOT EXISTS measured_events AS ` + measuredQuery + `;`

const measuredQuery = `
 WITH observations AS (
 SELECT e.*,
  -- A command launched by another agent is not a human turn. Preserve
  -- the raw counter for reconciliation. Interactive launchers stay human.
  CASE WHEN e.caller IN ('Codex','ChatGPT Work','Antigravity') OR e.source_agent='Pi CLI' THEN 0 ELSE e.users END AS user_turns,
  COALESCE(c.read_known,e.cached>0 AND e.source_agent!='Gemini CLI') OR COALESCE(x.read_known,0) AS read_known,
  COALESCE(c.cache_write,x.cache_write) AS observed_write,
  COALESCE(c.plain_input,x.plain_input) AS observed_plain,
  COALESCE(c.tool_input,0) AS tool_input, COALESCE(c.reasoning,0) AS reasoning,
  COALESCE(c.raw_total,0) AS raw_total
 FROM counted_events e
 LEFT JOIN event_cache c ON c.rowid=(
  SELECT rowid FROM event_cache WHERE id=e.id AND source_input=e.input
   AND source_read=e.cached AND source_output=e.output
  ORDER BY priority DESC LIMIT 1
 )
 -- Only borrow missing counters from a unique Pi/receipt pair whose
 -- output matches exactly. The looser timing/size heuristic only dedups.
 LEFT JOIN cursor_matches pair ON pair.local_id=e.id
 LEFT JOIN event_cache x ON x.id=pair.csv_id AND x.file='grok-import'
  AND x.source_input=e.input AND x.source_read=e.cached AND x.source_output=e.output
  AND (c.cache_write IS NULL OR x.cache_write IS NULL OR c.cache_write=x.cache_write)
  AND (c.plain_input IS NULL OR x.plain_input IS NULL OR c.plain_input=x.plain_input)
 )
 SELECT observations.*,
  CASE WHEN read_known THEN input-tool_input ELSE 0 END AS cache_input,
  observed_write IS NOT NULL AS write_known, COALESCE(observed_write,0) AS cache_write,
  observed_plain IS NOT NULL AS plain_known, COALESCE(observed_plain,0) AS plain_input
 FROM observations`

// Cache writes, ordinary input and reasoning are subsets, never additions to
// token totals. NULL represents an unreported field, including in old caches.
const insertCache = `INSERT INTO event_cache
 (file,id,priority,source_input,source_read,source_output,read_known,cache_write,plain_input,tool_input,reasoning,raw_total)
 VALUES `

const upgradeCache = ` ON CONFLICT(file,id) DO UPDATE SET
 priority=excluded.priority,read_known=excluded.read_known,cache_write=excluded.cache_write,
 plain_input=excluded.plain_input,tool_input=excluded.tool_input,reasoning=excluded.reasoning,raw_total=excluded.raw_total
 WHERE excluded.priority>event_cache.priority AND excluded.source_input=event_cache.source_input
 AND excluded.source_read=event_cache.source_read AND excluded.source_output=event_cache.source_output`

func (b *usageBatch) observe(key string, e collect.Event) {
	if e.Input+e.Output+e.Unsplit <= 0 {
		return
	}
	if e.ToolInput < 0 || e.ToolInput > e.Input-e.Cached {
		return
	}
	read := e.ReadKnown || e.Cached > 0
	remaining := e.Input - e.ToolInput - e.Cached
	var write, plain any
	rank := 0
	if read {
		rank += 4
	}
	if e.WriteKnown && e.CacheWrite >= 0 && e.CacheWrite <= remaining {
		write = e.CacheWrite
		remaining -= e.CacheWrite
		rank += 2
	}
	if read && write != nil && key != "grok-import" {
		plain = remaining
	} else if e.PlainKnown && e.PlainInput >= 0 && e.PlainInput <= remaining {
		plain = e.PlainInput
	}
	if plain != nil {
		rank++
	}
	if key == "grok-import" {
		rank += 8
	}
	b.observations.add(key, e.ID, rank, e.Input, e.Cached, e.Output, read, write, plain, e.ToolInput, e.Reasoning, e.RawTotal)
}
