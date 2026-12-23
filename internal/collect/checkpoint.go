package collect

import (
	"encoding/json"
	"io"
)

// Incremental receives complete new JSONL records, or the path of a changed
// SQLite snapshot. A nil State means the caller needs a fresh baseline.
type Incremental func(path string, r io.Reader, c *Checkpoint, emit func(Event), report func(Quota)) error

// State holds only usage metadata. A non-nil Tail identifies provisional
// events emitted at EOF. On resume, replace just these and append new events.
// A nil Tail means the adapter projects the entire current set (mutable IDs).
type Checkpoint struct {
	State json.RawMessage
	Tail  []string
}

func (c *Checkpoint) restore(v any) error {
	if c == nil || len(c.State) == 0 {
		return nil
	}
	return json.Unmarshal(c.State, v)
}

func (c *Checkpoint) save(v any) error {
	if c == nil {
		return nil
	}
	state, err := json.Marshal(v)
	c.State, c.Tail = state, nil
	return err
}

// Save before EOF flushing mutates the turn, counters or pending questions.
// A later completion can revise an earlier provisional reply or timing.
func (c *Checkpoint) finish(v any, emit func(Event), flush func(func(Event))) error {
	if c == nil {
		flush(emit)
		return nil
	}
	if err := c.save(v); err != nil {
		return err
	}
	c.Tail = []string{}
	flush(func(e Event) {
		c.Tail = append(c.Tail, e.ID)
		emit(e)
	})
	return nil
}
