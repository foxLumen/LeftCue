package collect

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func Gemini(home string) []Source {
	source := Source{Agent: "Gemini CLI", Parse: parseGemini, Incremental: resumeGemini}
	if dir := sessionDir(home, ".gemini", "tmp"); dir != "" {
		source.Files = FilesUnder(dir, func(path string) bool {
			name := filepath.Base(path)
			return filepath.Base(filepath.Dir(path)) == "chats" &&
				strings.HasPrefix(name, "session-") && strings.HasSuffix(name, ".jsonl")
		})
	}
	return []Source{source}
}

// A project directory name can be a slug. Accept its local path only when it
// matches the project hash that was recorded with this particular session.
func geminiProject(path, projectHash string) string {
	if len(projectHash) != sha256.Size*2 {
		return ""
	}
	root, err := os.OpenRoot(filepath.Dir(filepath.Dir(path)))
	if err != nil {
		return ""
	}
	defer root.Close()
	info, err := root.Lstat(".project_root")
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return ""
	}
	b, err := root.ReadFile(".project_root")
	if err != nil {
		return ""
	}
	dir := strings.TrimSpace(string(b))
	sum := sha256.Sum256([]byte(dir))
	if filepath.IsAbs(dir) && hex.EncodeToString(sum[:]) == projectHash {
		return dir
	}
	return ""
}

// Optional route metadata must never invalidate a token record. A non-string
// is a marker of unknown meaning, while an absent, null or empty field is not.
type geminiMarker string

func (m *geminiMarker) UnmarshalJSON(data []byte) error {
	var value string
	if json.Unmarshal(data, &value) != nil {
		value = "unknown"
	}
	*m = geminiMarker(value)
	return nil
}

type geminiBilling struct {
	Provider, AuthType geminiMarker
	LogAuthType        geminiMarker `json:"auth_type"`
}

type geminiMetadata struct {
	geminiBilling
	SessionID, ProjectHash string
}

func (m geminiMetadata) updateSession(base *Event, path string) {
	if m.SessionID == "" {
		return
	}
	if id := Hash("gemini", m.SessionID); id != base.Session {
		base.Session, base.Dir, base.Provider = id, "", "未识别"
		base.GeminiBillingMarked = false
	}
	if m.ProjectHash != "" {
		base.Dir = geminiProject(path, m.ProjectHash)
	}
}

// Function responses can be recorded as user messages. Only count text.
type geminiRecord struct {
	geminiMetadata
	ID, Timestamp, Type, Model string
	Set                        *geminiMetadata `json:"$set"`
	Content                    messageParts
	ToolCalls                  []struct{}
	Tokens                     struct {
		Input, Output, Thoughts, Tool, Total int64
		Cached                               *int64
	}
}

// A personal Google login does not establish a paid plan. Keep unrecognized
// message markers distinct from no marker, which can inherit the session.
type geminiEvidence struct {
	Marked, API, Subscription bool
}

func (e geminiEvidence) with(b geminiBilling) geminiEvidence {
	e.Marked = e.Marked || b != (geminiBilling{})
	e.API = e.API || b.Provider == "gemini-api" || b.AuthType == "gemini-api-key" || b.LogAuthType == "gemini-api-key"
	e.Subscription = e.Subscription || b.Provider == "google-ai-ultra"
	return e
}

func (e geminiEvidence) apply(event *Event) {
	if !e.Marked {
		return
	}
	event.GeminiBillingMarked = true
	switch {
	case e.API && !e.Subscription:
		event.Provider = "Gemini API"
	case e.Subscription && !e.API:
		event.Provider = "Google 订阅"
	default:
		event.Provider = "未识别"
	}
}

func parseGemini(path string, r io.Reader, emit func(Event), _ func(Quota)) error {
	return resumeGemini(path, r, nil, emit, nil)
}

// Gemini appends corrections to any prior message ID, sometimes with just
// billing evidence. Retain the original order and the pre-attribution projection.
type geminiState struct {
	Base    Event
	Billing map[string]geminiEvidence
	Events  []Event
}

func resumeGemini(path string, r io.Reader, c *Checkpoint, emit func(Event), _ func(Quota)) error {
	state := geminiState{Base: Event{Agent: "Gemini CLI", Provider: "未识别", Session: Hash("gemini", path)}, Billing: map[string]geminiEvidence{}}
	if err := c.restore(&state); err != nil {
		return err
	}
	base, billing, events := state.Base, state.Billing, state.Events
	// Old checkpoints store the client name on both the base and earlier messages.
	base.NormalizeAgent()
	// Gemini CLI getInitialChatHistory inserts deriveStableId(["environment-context"]).
	sum := sha256.Sum256([]byte("environment-context"))
	environmentID := hex.EncodeToString(sum[:16])
	// The journal can rewrite a message in place by appending its ID again,
	// e.g. when tokens or tool calls become available after the initial entry.
	indices := make(map[string]int)
	for i := range events {
		events[i].NormalizeAgent()
		indices[events[i].ID] = i
	}
	err := scanSessionLines(r, func(record geminiRecord) {
		// Inline session IDs establish the project for later messages, but
		// only session metadata can set their default billing route.
		if record.Type != "user" && record.Type != "gemini" {
			header := record.ProjectHash != "" || record.Type == "session" || (record.Type == "" && record.ID == "")
			if record.SessionID != "" && header {
				record.updateSession(&base, path)
				geminiEvidence{}.with(record.geminiBilling).apply(&base)
			}
			if record.Set != nil && record.Type == "" && record.ID == "" {
				record.Set.updateSession(&base, path)
				geminiEvidence{}.with(record.Set.geminiBilling).apply(&base)
			}
			return
		}
		if record.ID == "" || record.ID == environmentID {
			return
		}
		e := base
		record.updateSession(&e, path)
		id := Hash("gemini", record.Type, record.ID)
		// A marker alone can refine the same message, never create a call.
		if record.geminiBilling != (geminiBilling{}) {
			key := e.Session + id
			billing[key] = billing[key].with(record.geminiBilling)
		}
		at, err := time.Parse(time.RFC3339Nano, record.Timestamp)
		if err != nil {
			return
		}
		base = e
		e.ID = id
		e.At = at.Unix()
		e.Model = record.Model
		if record.Type == "user" {
			if !record.Content.Text {
				return
			}
			e.Users = 1
		} else {
			u := record.Tokens
			// promptTokenCount includes cached tokens. Tool prompts are input,
			// while thoughts are generated alongside the candidate response.
			cached, known := tokenCounter(u.Cached)
			if min(u.Input, u.Output, cached, u.Tool, u.Thoughts, u.Total) < 0 {
				return
			}
			e.Input, e.Output = u.Input+u.Tool, u.Output+u.Thoughts
			e.ToolInput, e.Reasoning, e.RawTotal = u.Tool, u.Thoughts, u.Total
			if known && cached <= u.Input {
				e.Cached, e.ReadKnown = cached, true
			}
			if e.Input+e.Output == 0 {
				e.Unsplit = u.Total
			}
			if len(record.ToolCalls) == 0 && record.Content.Text && !record.Content.Tool {
				e.Replies = 1
			}
		}
		if i, ok := indices[e.ID]; ok {
			prev := events[i]
			if e.Session != prev.Session {
				// Keep one event per original ID. A tokenless entry from another
				// session cannot reassign the previous call or borrow its tokens.
				if e.Input+e.Output+e.Unsplit != 0 || prev.Input+prev.Output+prev.Unsplit == 0 {
					events[i] = e
				}
				return
			}
			e.Provider, e.GeminiBillingMarked = prev.Provider, prev.GeminiBillingMarked
			if e.Input+e.Output+e.Unsplit == 0 {
				e.Input, e.Cached, e.Output, e.Unsplit = prev.Input, prev.Cached, prev.Output, prev.Unsplit
				e.ToolInput, e.Reasoning, e.RawTotal = prev.ToolInput, prev.Reasoning, prev.RawTotal
				e.ReadKnown = prev.ReadKnown
			}
			events[i] = e
		} else {
			indices[e.ID] = len(events)
			events = append(events, e)
		}
	})
	if err != nil {
		return err
	}
	if err := c.save(geminiState{base, billing, events}); err != nil {
		return err
	}
	var pending pendingQuestions
	for _, e := range events {
		if len(pending) > 0 && pending[0].Session != e.Session {
			pending.flush(Event{}, emit)
		}
		billing[e.Session+e.ID].apply(&e)
		if e.Users != 0 {
			pending = append(pending, e)
		} else {
			// Record the direct association before flushing. A later billing
			// confirmation must not reclassify every prompt in this session.
			if e.Provider == "未识别" && !e.GeminiBillingMarked && e.Input+e.Output+e.Unsplit > 0 {
				for i := range pending {
					if !pending[i].GeminiBillingMarked {
						pending[i].GeminiReceipt = e.ID
					}
				}
			}
			pending.flush(e, emit)
			if e.Input+e.Output+e.Unsplit+e.Replies > 0 {
				emit(e)
			}
		}
	}
	pending.flush(base, emit)
	return err
}
