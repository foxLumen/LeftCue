package local

import (
	"context"
	"database/sql"
	"strings"

	"leftcue/internal/collect"
)

// Even the widest statement uses only 32 * 23 bound parameters. All chunks
// run in the caller's single file transaction, including the hour triggers.
const usageBatchSize = 32

type valueBatch struct {
	args []any
	rows int
}

func (b *valueBatch) add(values ...any) {
	b.args = append(b.args, values...)
	b.rows++
}

func (b *valueBatch) flush(ctx context.Context, tx *sql.Tx, prefix, row, suffix string) error {
	if b.rows == 0 {
		return nil
	}
	// Only repeat a fixed placeholder tuple. All source values stay bound.
	query := prefix + strings.Repeat(row+",", b.rows-1) + row + suffix
	_, err := tx.ExecContext(ctx, query, b.args...)
	b.args, b.rows = b.args[:0], 0
	return err
}

type usageBatch struct {
	events, observations, timings valueBatch
}

func (b *usageBatch) add(key string, e collect.Event) {
	dir, dirID := directoryIdentity(e.Dir)
	b.events.add(key, e.ID, e.At, e.Agent, e.Provider, e.Model, dir, dirID, e.Input, e.Cached,
		e.Output, e.Unsplit, e.Session, e.Effort, e.Fast, e.Users, e.Replies, e.Caller, e.Bridge, e.UnpricedTier, e.SourceAgent, e.InvocationStart, e.PiResponseKey)
	b.observe(key, e)
	// Each generation duration must stay paired with that request's output.
	ttft, ms, tokens := max(e.TTFTms, 0), e.GenerationMS, e.Output
	if ms <= 0 || tokens <= 0 {
		ms, tokens = 0, 0
	}
	if ttft != 0 || ms != 0 {
		b.timings.add(key, e.ID, ttft, ms, tokens, ms > 0 && e.Estimated)
	}
}

func (b *usageBatch) write(ctx context.Context, tx *sql.Tx, revise bool) error {
	const insert = `INSERT OR IGNORE INTO events(
		file,id,ts,agent,provider,model,dir,dir_id,input,cached,output,unsplit,
		session,effort,fast,users,replies,caller,bridge,unpriced_tier,source_agent,invocation_start,pi_response_key) VALUES `
	var conflict string
	if revise {
		conflict = ` ON CONFLICT(file,id) DO UPDATE SET ts=excluded.ts,agent=excluded.agent,source_agent=excluded.source_agent,invocation_start=excluded.invocation_start,pi_response_key=excluded.pi_response_key,
			provider=excluded.provider,model=excluded.model,dir=excluded.dir,dir_id=excluded.dir_id,
			input=excluded.input,cached=excluded.cached,output=excluded.output,unsplit=excluded.unsplit,
			session=excluded.session,effort=excluded.effort,fast=excluded.fast,users=excluded.users,replies=excluded.replies,
			caller=excluded.caller,bridge=excluded.bridge,unpriced_tier=excluded.unpriced_tier`
	}
	if err := b.events.flush(ctx, tx, insert, "(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)", conflict); err != nil {
		return err
	}
	if err := b.observations.flush(ctx, tx, insertCache, "(?,?,?,?,?,?,?,?,?,?,?,?)", upgradeCache); err != nil {
		return err
	}
	return b.timings.flush(ctx, tx, `INSERT OR IGNORE INTO event_timings(
		file,id,ttft_ms,generation_ms,generated_tokens,estimated) VALUES `,
		"(?,?,NULLIF(?,0),NULLIF(?,0),?,?)", "")
}

func insertEvents(ctx context.Context, tx *sql.Tx, key string, events []collect.Event) error {
	return writeEvents(ctx, tx, key, events, nil)
}

func writeEvents(ctx context.Context, tx *sql.Tx, key string, events []collect.Event, revise map[string]bool) error {
	// Never sort by ID or move revisions to the end: rowid breaks ties
	// across copies. Only the first occurrence of a revised ID may replace it.
	var batch usageBatch
	for len(events) > 0 {
		update := revise[events[0].ID]
		for len(events) > 0 && batch.events.rows < usageBatchSize && revise[events[0].ID] == update {
			e := events[0]
			if update {
				delete(revise, e.ID)
			}
			e.NormalizeAgent()
			if e.SourceAgent == "Gemini CLI" && e.Users > 0 {
				if err := linkGeminiQuestion(ctx, tx, key, e); err != nil {
					return err
				}
			}
			batch.add(key, e)
			events = events[1:]
		}
		if err := batch.write(ctx, tx, update); err != nil {
			return err
		}
	}
	return nil
}
