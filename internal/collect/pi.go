package collect

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Sessions can be large and still being appended. Decode only the requested
// metadata fields. A partial last line is retried when the file changes.
func scanSessionLines[T any](r io.Reader, visit func(T)) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64<<10), 64<<20)
	for scanner.Scan() {
		var entry T
		if json.Unmarshal(scanner.Bytes(), &entry) == nil {
			visit(entry)
		}
	}
	return scanner.Err()
}

func sessionDir(home string, parts ...string) string {
	dir := home
	for _, name := range parts {
		dir = filepath.Join(dir, name)
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			return ""
		}
	}
	return dir
}

// Missing and null counters carry no information about cache coverage.
func tokenCounter(n *int64) (int64, bool) {
	if n == nil {
		return 0, false
	}
	return *n, *n >= 0
}

// These formats report cache reads and cache writes outside uncached input.
// Cache creation is input, but is not a cache hit. Never add reasoning twice.
func addTokenBuckets(e *Event, input, read, write, output, total int64) {
	if min(input, read, write, output, total) < 0 {
		return
	}
	e.Input = input + read + write
	e.Cached, e.CacheWrite = read, write
	e.Output, e.RawTotal = output, total
	if e.Input == 0 && e.Output == 0 {
		e.Unsplit = total
	}
}

// Hold only question metadata until the first response identifies its route.
// In particular, Harness writes the first request header after user/message.
type pendingQuestions []Event

func (q *pendingQuestions) flush(route Event, emit func(Event)) {
	for _, question := range *q {
		if route.Agent != "" {
			question.Bridge = route.Bridge
			question.PiResponseKey = route.PiResponseKey
		}
		if route.Model != "" {
			question.Model, question.Provider, question.Effort = route.Model, route.Provider, route.Effort
		}
		emit(question)
	}
	*q = nil
}

func Pi(home string) []Source {
	orca := orcaPiSessions(home)
	caller := func(path string) string {
		if orca[filepath.Clean(path)] {
			return "Orca"
		}
		return ""
	}
	source := Source{Agent: "Pi", Resolver: caller}
	source.Incremental = func(path string, r io.Reader, c *Checkpoint, emit func(Event), _ func(Quota)) error {
		return resumePi(path, r, c, emit, caller)
	}
	source.Parse = func(path string, r io.Reader, emit func(Event), _ func(Quota)) error {
		return parsePi(path, r, emit, caller)
	}
	// A second profile (e.g. a desktop client) can store independent sessions.
	if root := sessionDir(home, ".pi"); root != "" {
		profiles, _ := os.ReadDir(root)
		for _, profile := range profiles {
			if !profile.IsDir() {
				continue
			}
			if dir := sessionDir(root, profile.Name(), "sessions"); dir != "" {
				source.Files = append(source.Files, FilesUnder(dir, func(path string) bool {
					return filepath.Ext(path) == ".jsonl"
				})...)
			}
		}
	}
	return []Source{source}
}

func piProvider(provider string) string {
	switch provider {
	case "openai-codex":
		return "ChatGPT 订阅"
	case "openai":
		return "OpenAI API"
	case "google-ai-ultra":
		return "Google 订阅"
	case "google":
		return "Gemini API"
	case "deepseek":
		return "DeepSeek API"
	case "xai", "xai-api", "grok-api":
		return grokAPIProvider
	case "dgx-qwen":
		return "DGX 本地"
	case "zai":
		return "Z.ai"
	case "zhipu-api":
		return "智谱 API"
	default:
		return "未识别"
	}
}

// Inspect only the shape of the content. Do not decode or retain message text.
type nonemptyText bool

func (s *nonemptyText) UnmarshalJSON(b []byte) error {
	*s = len(b) > 2 && b[0] == '"'
	return nil
}

type messageParts struct{ Text, Tool bool }

func (p *messageParts) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || b[0] != '[' {
		p.Text = len(b) > 2 && b[0] == '"'
		return nil
	}
	var parts []struct {
		Type string
		Text nonemptyText
	}
	if err := json.Unmarshal(b, &parts); err != nil {
		return err
	}
	for _, part := range parts {
		if (part.Type == "" || part.Type == "text") && part.Text {
			p.Text = true
		}
		if part.Type == "toolCall" || part.Type == "tool-call" {
			p.Tool = true
		}
	}
	return nil
}

type piUsage struct {
	Input, Output, CacheRead, CacheWrite, TotalTokens, Reasoning int64
	InputKnown, ReadKnown, WriteKnown                            bool
}

func (u *piUsage) UnmarshalJSON(data []byte) error {
	var counters struct {
		Output, TotalTokens, Reasoning int64
		Input, CacheRead, CacheWrite   *int64
	}
	if err := json.Unmarshal(data, &counters); err != nil {
		return err
	}
	u.Output, u.TotalTokens, u.Reasoning = counters.Output, counters.TotalTokens, counters.Reasoning
	u.Input, u.InputKnown = tokenCounter(counters.Input)
	u.CacheRead, u.ReadKnown = tokenCounter(counters.CacheRead)
	u.CacheWrite, u.WriteKnown = tokenCounter(counters.CacheWrite)
	return nil
}

type piEntry struct {
	Type, ID, Timestamp, Cwd, Provider, ModelID, ThinkingLevel string
	ParentSession                                              string
	Message                                                    struct {
		Role, Provider, Model, ThinkingLevel, StopReason string
		ResponseID                                       json.RawMessage `json:"responseId"`
		DurationMs, GenerationMs, Duration, TTFT         milliseconds
		Content                                          messageParts
		Usage                                            piUsage
	}
}

func parsePi(path string, r io.Reader, emit func(Event), caller func(string) string) error {
	return resumePi(path, r, nil, emit, caller)
}

type piState struct {
	Base                   Event
	Pending                pendingQuestions
	Provider, ParentCaller string
	ForkedAt               time.Time
}

func resumePi(path string, r io.Reader, c *Checkpoint, emit func(Event), caller func(string) string) error {
	state := piState{Base: Event{Agent: "Pi", Caller: caller(path), Session: Hash("pi", path)}}
	if err := c.restore(&state); err != nil {
		return err
	}
	base, pending, provider, parentCaller, forkedAt := state.Base, state.Pending, state.Provider, state.ParentCaller, state.ForkedAt
	err := scanSessionLines(r, func(entry piEntry) {
		switch entry.Type {
		case "session":
			if entry.ID != "" {
				base.Session = Hash("pi", entry.ID)
			}
			base.Dir = entry.Cwd
			if entry.ParentSession != "" {
				parentCaller = caller(entry.ParentSession)
				forkedAt, _ = time.Parse(time.RFC3339Nano, entry.Timestamp)
			}
		case "model_change":
			provider, base.Model = entry.Provider, entry.ModelID
			base.Provider = piProvider(provider)
		case "thinking_level_change":
			base.Effort = entry.ThinkingLevel
		case "message":
			m := entry.Message
			if m.Role != "assistant" && m.Role != "user" {
				return
			}
			at, err := time.Parse(time.RFC3339Nano, entry.Timestamp)
			if err != nil || entry.ID == "" {
				return
			}
			e := base
			// Forks copy complete entries into a new session. The preserved
			// entry ID and timestamp identify the same underlying request;
			// copied history retains its original caller even in a Pi fork.
			if at.Before(forkedAt) {
				e.Caller = parentCaller
			}
			e.ID = Hash("pi", m.Role, entry.ID, entry.Timestamp)
			e.At = at.Unix()
			if m.Role == "user" {
				if provider == "cursor-agent" {
					e.Bridge = provider
				}
				e.Users = 1
				pending = append(pending, e)
				return
			}
			if m.Provider != "" {
				provider = m.Provider
			}
			e.Provider = piProvider(provider)
			if m.Model != "" {
				e.Model = m.Model
			}
			if m.ThinkingLevel != "" {
				e.Effort = m.ThinkingLevel
			}
			if provider == "cursor-agent" {
				cursorPiUsage(&e, entry)
				// The Cursor bridge reports duration and ttft in milliseconds.
				duration := m.DurationMs
				if duration == 0 {
					duration = m.Duration
				}
				e.recordTiming(m.TTFT, duration, m.GenerationMs)
			} else {
				u := m.Usage
				addTokenBuckets(&e, u.Input, u.CacheRead, u.CacheWrite, u.Output, u.TotalTokens)
				e.PlainInput, e.PlainKnown = u.Input, u.InputKnown
				e.ReadKnown, e.WriteKnown = u.ReadKnown, u.WriteKnown
				// Pi's reasoning counter is already part of output.
				if u.Reasoning > 0 && u.Reasoning <= e.Output {
					e.Reasoning = u.Reasoning
				}
				// Pi can record the same final response as an API export. Keep
				// the Pi identity, but use their shared response identity.
				if e.Input+e.Output+e.Unsplit > 0 {
					var responseID string
					if json.Unmarshal(m.ResponseID, &responseID) == nil && strings.TrimSpace(responseID) != "" && len(responseID) <= 256 {
						if e.Provider == grokAPIProvider {
							if id := grokResponseID(responseID); id != "" {
								e.ID = id
							}
						} else {
							e.PiResponseKey = Hash("pi-response", provider, responseID)
						}
					}
				}
				// Pi times each assistant response separately. The following
				// toolResult has its own duration and never enters this branch.
				e.recordTiming(m.TTFT, m.DurationMs, m.GenerationMs)
			}
			pending.flush(e, emit)
			if m.Content.Text && !m.Content.Tool && m.StopReason == "stop" {
				e.Replies = 1
			}
			if e.Input+e.Output+e.Unsplit+e.Replies > 0 {
				emit(e)
			}
		}
	})
	if err != nil {
		return err
	}
	return c.finish(piState{base, pending, provider, parentCaller, forkedAt}, emit, func(out func(Event)) {
		pending.flush(Event{}, out)
	})
}
