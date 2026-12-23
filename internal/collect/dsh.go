package collect

import (
	"encoding/json"
	"io"
	"strconv"
	"strings"

	"github.com/klauspost/compress/zstd"
)

func DSH(home string) []Source {
	source := Source{Agent: "DeepSeek Harness", Parse: parseDSH, Incremental: resumeDSH}
	// Only the session journal is authoritative. The storages tree repeats
	// cumulative totals and cannot identify individual model requests.
	if dir := sessionDir(home, ".dsh", "sessions"); dir != "" {
		source.Files = FilesUnder(dir, func(path string) bool {
			return strings.HasSuffix(path, ".jsonl.zstd") || strings.HasSuffix(path, ".jsonl")
		})
	}
	return []Source{source}
}

func dshProvider(provider string) string {
	switch provider {
	case "deepseek-account":
		return "DeepSeek 账号"
	case "deepseek-official", "deepseek-api":
		return "DeepSeek API"
	case "deepseek-subscription":
		return "DeepSeek 订阅"
	default:
		return "未识别"
	}
}

type dshModel struct {
	Provider, Model, ReasoningEffort string
}

type dshEntry struct {
	Type, ID, Cwd string
	Time, Seq     int64
	Data          struct {
		dshModel
		Turn   int64
		ID     string
		Source struct{ Kind string }
		// request/header sends a string here, while turn/end sends
		// an object. Decode only the completion shape when it matters.
		Reason  json.RawMessage
		Header  struct{ Config dshModel }
		Message struct {
			ID      string
			Source  dshModel
			Content messageParts
		}
		Usage struct {
			OutputTokens, TotalTokens                      int64
			InputTokens, CacheReadTokens, CacheWriteTokens *int64
		}
	}
}

func parseDSH(path string, r io.Reader, emit func(Event), _ func(Quota)) error {
	if strings.HasSuffix(path, ".zstd") {
		zr, err := zstd.NewReader(r, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(128<<20))
		if err != nil {
			return err
		}
		defer zr.Close()
		r = zr
	}
	return resumeDSH(path, r, nil, emit, nil)
}

type dshState struct {
	Base, Last Event
	Pending    pendingQuestions
	Turn       int64
}

func resumeDSH(path string, r io.Reader, c *Checkpoint, emit func(Event), _ func(Quota)) error {
	state := dshState{Base: Event{Agent: "DeepSeek Harness", Provider: "未识别", Session: Hash("dsh", path)}}
	if err := c.restore(&state); err != nil {
		return err
	}
	base, last, pending, turn := state.Base, state.Last, state.Pending, state.Turn
	update := func(cfg dshModel) {
		if cfg.Provider != "" {
			base.Provider = dshProvider(cfg.Provider)
		}
		if cfg.Model != "" {
			base.Model = cfg.Model
		}
		if cfg.ReasoningEffort != "" {
			base.Effort = cfg.ReasoningEffort
		}
	}
	flush := func(completed bool) {
		if last.ID != "" {
			if completed {
				last.Replies = 1
			}
			if last.Input+last.Output+last.Unsplit+last.Replies > 0 {
				emit(last)
			}
			last = Event{}
		}
	}
	err := scanSessionLines(r, func(entry dshEntry) {
		d := entry.Data
		switch entry.Type {
		case "session":
			base.Dir = entry.Cwd
			if entry.ID != "" {
				base.Session = Hash("dsh", entry.ID)
			}
		case "request/header":
			base.Effort = ""
			update(d.Header.Config)
		case "model/selection", "request/context":
			if entry.Type == "model/selection" {
				base.Effort = ""
			}
			update(d.dshModel)
		case "user/message", "assistant/message":
			if entry.Time <= 0 {
				return
			}
			e := base
			e.At = entry.Time / 1000
			id := d.ID
			if entry.Type == "assistant/message" {
				id = d.Message.ID
			}
			if id == "" {
				id = Hash(base.Session, strconv.FormatInt(entry.Seq, 10))
			}
			e.ID = Hash("dsh", entry.Type, id, strconv.FormatInt(entry.Time, 10))
			if entry.Type == "user/message" {
				// Runtime hints and the skill catalog also have a user role.
				if d.Source.Kind == "user" {
					e.Users = 1
					pending = append(pending, e)
				}
				return
			}
			flush(false)
			update(d.Message.Source)
			e.Provider, e.Model, e.Effort = base.Provider, base.Model, base.Effort
			pending.flush(e, emit)
			u := d.Usage
			e.PlainInput, e.PlainKnown = tokenCounter(u.InputTokens)
			read, readKnown := tokenCounter(u.CacheReadTokens)
			write, writeKnown := tokenCounter(u.CacheWriteTokens)
			addTokenBuckets(&e, e.PlainInput, read, write, u.OutputTokens, u.TotalTokens)
			e.ReadKnown, e.WriteKnown = readKnown, writeKnown
			last, turn = e, d.Turn
			if !d.Message.Content.Text || d.Message.Content.Tool {
				flush(false)
			}
		case "turn/end":
			var reason struct{ Kind string }
			flush(turn == d.Turn && json.Unmarshal(d.Reason, &reason) == nil && reason.Kind == "completed")
			pending.flush(base, emit)
		}
	})
	if err != nil {
		return err
	}
	return c.finish(dshState{base, last, pending, turn}, emit, func(out func(Event)) {
		emit = out
		flush(false)
		pending.flush(base, emit)
	})
}
