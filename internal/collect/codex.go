package collect

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

func codexProvider(provider string, subscribed bool) string {
	switch provider {
	case "openai-api", "openai_api":
		return "OpenAI API"
	case "openai-codex", "chatgpt":
		return "ChatGPT 订阅"
	case "openai", "":
		// "openai" alone is shared between API and ChatGPT logins.
		if subscribed {
			return "ChatGPT 订阅"
		}
	}
	return "未识别"
}

type codexWindow struct {
	Used    *float64 `json:"used_percent"`
	Minutes int      `json:"window_minutes"`
	Reset   int64    `json:"resets_at"`
}
type codexLimits struct {
	ID                 string `json:"limit_id"`
	Plan               string `json:"plan_type"`
	Primary, Secondary *codexWindow
}

// Old token_count records can omit the plan but still report both Codex
// subscription windows. Credits describe the balance, not the billing route.
func (l *codexLimits) legacySubscription(at int64) bool {
	if l == nil || l.ID != "codex" || l.Plan != "" {
		return false
	}
	valid := func(w *codexWindow, minutes int) bool {
		return w != nil && w.Minutes == minutes && w.Used != nil && *w.Used >= 0 && *w.Used <= 100 &&
			w.Reset > at && w.Reset-at <= int64(minutes)*60
	}
	return valid(l.Primary, 300) && valid(l.Secondary, 10080)
}

func (l codexLimits) quota(at int64) Quota {
	q := Quota{ID: "codex", Provider: "ChatGPT", Tier: l.Plan, At: at}
	for i, w := range []*codexWindow{l.Primary, l.Secondary} {
		if w == nil || w.Used == nil || *w.Used < 0 {
			continue
		}
		name := []string{"主窗口", "次窗口"}[i]
		switch {
		case w.Minutes <= 0:
		case w.Minutes%1440 == 0:
			name = fmt.Sprintf("%d 天", w.Minutes/1440)
		case w.Minutes%60 == 0:
			name = fmt.Sprintf("%d 小时", w.Minutes/60)
		default:
			name = fmt.Sprintf("%d 分钟", w.Minutes)
		}
		q.Limits = append(q.Limits, Limit{Name: name, Left: max(0, 100-*w.Used), Reset: w.Reset})
	}
	return q
}

// Optional metadata must not make a valid input/output record unreadable.
// Older rollouts can omit these counters, which differs from an explicit 0.
type codexCount struct {
	n     int64
	known bool
}

func (c codexCount) MarshalJSON() ([]byte, error) {
	if !c.known {
		return []byte("null"), nil
	}
	return strconv.AppendInt(nil, c.n, 10), nil
}

func (c *codexCount) UnmarshalJSON(raw []byte) error {
	n, err := strconv.ParseUint(string(raw), 10, 63)
	*c = codexCount{}
	if err == nil {
		*c = codexCount{int64(n), true}
	}
	return nil
}

func (c codexCount) delta(before codexCount, limit int64, fallback codexCount) codexCount {
	if c.known && before.known && c.n >= before.n && c.n-before.n <= limit {
		return codexCount{c.n - before.n, true}
	}
	return fallback
}

// Cached input and reasoning output are already included in the respective
// totals. A repeated snapshot after compaction is not another model call.
type codexUsage struct {
	Input     int64      `json:"input_tokens"`
	Read      codexCount `json:"cached_input_tokens"`
	Write     codexCount `json:"cache_write_input_tokens"`
	Output    int64      `json:"output_tokens"`
	Reasoning codexCount `json:"reasoning_output_tokens"`
	Total     codexCount `json:"total_tokens"`
}

// Keep the original three-counter fingerprint for legacy snapshot IDs,
// response fallbacks, and matching a turn against a single timed request.
type codexCounters struct{ Input, Cached, Output int64 }

func (u codexUsage) counters() codexCounters {
	return codexCounters{Input: u.Input, Cached: u.Read.n, Output: u.Output}
}

func (u codexUsage) matchesRequest(c codexCounters, total int64) bool {
	sum := c.Input + c.Output
	return u.counters() == c && (u.Total.n == 0 || u.Total.n == sum) && (total == 0 || total == sum)
}

func (u codexUsage) valid() bool {
	return u.Input >= 0 && u.Output >= 0 && u.Input+u.Output > 0
}

type codexSettings struct {
	Model, Cwd, Effort string
	Reasoning          string `json:"reasoning_effort"`
	ProviderID         string `json:"model_provider_id"`
	ServiceTier        string `json:"service_tier"`
	Fast               *bool
}

func (s codexSettings) apply(e *Event) {
	if s.Model != "" {
		e.Model = s.Model
	}
	if s.Cwd != "" {
		e.Dir = s.Cwd
	}
	if s.Effort != "" {
		e.Effort = s.Effort
	} else if s.Reasoning != "" {
		e.Effort = s.Reasoning
	}
	s.applyTier(e)
}

func (s codexSettings) applyTier(e *Event) {
	switch s.ServiceTier {
	case "":
		if s.Fast == nil {
			return
		}
	case "priority", "fast", "default", "standard", "auto":
	default:
		// A generic fast=false flag does not identify the cost of Flex,
		// Batch or a service tier introduced after this version.
		e.Fast, e.UnpricedTier = nil, true
		return
	}
	e.UnpricedTier = false
	e.Fast = s.Fast
	if e.Fast == nil {
		fast := s.ServiceTier == "priority" || s.ServiceTier == "fast"
		e.Fast = &fast
	}
}

// Deliberately omit message content, instructions, identifiers of accounts,
// nested replacement history and all tool arguments and results.
type codexEntry struct {
	Type      string
	Timestamp time.Time
	Payload   struct {
		codexSettings
		Type, ID, Originator, Phase string
		Provider                    string      `json:"model_provider"`
		Scoped                      bool        `json:"account_scoped"`
		ThreadSource                codexOrigin `json:"thread_source"`
		Source                      codexOrigin
		HistoryStart                int           `json:"subagent_history_start_ordinal"`
		Fork                        string        `json:"forked_from_id"`
		Thread                      string        `json:"thread_id"`
		Turn                        string        `json:"turn_id"`
		Response                    string        `json:"response_id"`
		TTFT                        milliseconds  `json:"time_to_first_token_ms"`
		Duration                    milliseconds  `json:"duration_ms"`
		Generation                  milliseconds  `json:"generation_ms"`
		TurnUsage                   *codexUsage   `json:"turn_token_usage"`
		Settings                    codexSettings `json:"thread_settings"`
		Attribution                 struct {
			Trigger string `json:"turn_trigger"`
		} `json:"turn_attribution"`
		Usage codexUsage
		Info  struct {
			Total *codexUsage `json:"total_token_usage"`
			Last  *codexUsage `json:"last_token_usage"`
		}
		Limits *codexLimits `json:"rate_limits"`
	}
}

// Session metadata has used both a string and a tagged object for
// delegated work. Inspect the discriminator, never retain its payload.
type codexOrigin bool

func automatedTurn(kind string) bool {
	switch kind {
	case "subagent", "guardian_review", "automation", "automation_run", "scheduled", "scheduled_task", "heartbeat", "cron":
		return true
	}
	return false
}

func (o *codexOrigin) UnmarshalJSON(data []byte) error {
	var kind string
	if json.Unmarshal(data, &kind) == nil {
		*o = codexOrigin(automatedTurn(kind))
		return nil
	}
	var tagged map[string]json.RawMessage
	if json.Unmarshal(data, &tagged) == nil {
		for tag := range tagged {
			if automatedTurn(tag) {
				*o = true
			}
		}
	}
	return nil
}

// Only the legacy window fallback needs all provider hints to agree.
func (e *codexEntry) conflictsWithOpenAI() bool {
	p := &e.Payload
	return (p.Provider != "" && p.Provider != "openai") ||
		(p.ProviderID != "" && p.ProviderID != "openai") ||
		(p.Settings.ProviderID != "" && p.Settings.ProviderID != "openai")
}

type codexTurn struct {
	ID                  string
	Native, User, Reply bool
	Automatic, Foreign  bool
	UserAt              int64
	Events              []Event
	Covered             int // records already included in the cumulative baseline
	StartedID           string
	Completed, Unsafe   bool
	TTFT, Duration      milliseconds
	Total               *codexUsage
}

// For old logs that only have token_count, use cumulative differences unless
// the counters rolled over. A fork's initial total includes its parent's work.
func codexSnapshot(before, total, last *codexUsage, inherited bool) codexUsage {
	if total != nil && before != nil {
		// Updating or omitting a breakdown alone isn't another request.
		if total.Input == before.Input && total.Output == before.Output {
			return codexUsage{}
		}
		diff := codexUsage{Input: total.Input - before.Input, Output: total.Output - before.Output}
		// A missing intermediate counter breaks its cumulative series. Only
		// use last_token_usage when it describes exactly this increment.
		if last != nil && last.Input == diff.Input && last.Output == diff.Output {
			diff = *last
		}
		diff.Read = total.Read.delta(before.Read, diff.Input, diff.Read)
		diff.Write = total.Write.delta(before.Write, diff.Input, diff.Write)
		diff.Reasoning = total.Reasoning.delta(before.Reasoning, diff.Output, diff.Reasoning)
		if before.Total.n > 0 && total.Total.n > before.Total.n {
			diff.Total = codexCount{total.Total.n - before.Total.n, true}
		}
		if diff.valid() {
			return diff
		}
	}
	if last != nil && last.valid() {
		return *last
	}
	if total != nil && before == nil && !inherited {
		return *total
	}
	return codexUsage{}
}

func (t *codexTurn) add(e Event, u codexUsage, native bool) {
	if !u.valid() {
		return
	}
	if native && !t.Native {
		// Rollouts can include the same response in token_usage_record and
		// token_count. Prefer native per-response records for this turn.
		t.Native = true
		t.Events = nil
	}
	e.Input, e.Output = u.Input, u.Output
	if u.Read.known && u.Read.n <= e.Input {
		e.Cached, e.ReadKnown = u.Read.n, true
	}
	if u.Write.known && u.Write.n <= e.Input-e.Cached {
		e.CacheWrite, e.WriteKnown = u.Write.n, true
	}
	e.RawTotal = u.Total.n
	if u.Reasoning.n <= e.Output {
		e.Reasoning = u.Reasoning.n
	}
	t.Events = append(t.Events, e)
}

func rolloutName(path string) string {
	if ext := filepath.Ext(path); ext == ".zst" || ext == ".zstd" {
		return strings.TrimSuffix(path, ext)
	}
	return path
}

func rolloutThread(path string) string {
	name := strings.TrimSuffix(filepath.Base(rolloutName(path)), ".jsonl")
	// Native rollout filenames end with the 36-byte session UUID.
	if len(name) >= 36 {
		return name[len(name)-36:]
	}
	return name
}

// A rollout is still one source file even when multiple clients take turns
// on it. Invalidate just the files whose external caller evidence changed.
func codexSource(turns map[string]map[string]bool) Source {
	stamps := make(map[string]string, len(turns))
	for session, ids := range turns {
		stamps[session] = Hash(slices.Sorted(maps.Keys(ids))...)
	}
	return Source{
		Agent: "Codex",
		Resolver: func(path string) string {
			return stamps[rolloutThread(path)]
		},
		Incremental: func(path string, r io.Reader, c *Checkpoint, emit func(Event), report func(Quota)) error {
			return resumeCodex(path, r, c, emit, report, turns)
		},
		Parse: func(path string, r io.Reader, emit func(Event), report func(Quota)) error {
			// Older rollouts are transparently compressed by Codex. Reuse
			// the journal parser and event identities across both copies.
			if name := rolloutName(path); name != path {
				zr, err := zstd.NewReader(r, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(128<<20))
				if err != nil {
					return err
				}
				defer zr.Close()
				path, r = name, zr
			}
			return parseCodex(path, r, emit, report, turns)
		},
	}
}

func parseCodex(path string, r io.Reader, emit func(Event), report func(Quota), orca map[string]map[string]bool) error {
	return resumeCodex(path, r, nil, emit, report, orca)
}

type codexState struct {
	Base                              Event
	Owner, Provider                   string
	Inherited, Automation, Subscribed bool
	SessionConflict, TurnConflict     bool
	HistoryStart, Ordinal             int
	Prev                              *codexUsage
	Turn                              codexTurn
	Latest                            Quota
	Seen, Timed                       map[string]bool
}

func resumeCodex(path string, r io.Reader, c *Checkpoint, emit func(Event), report func(Quota), orca map[string]map[string]bool) error {
	s := codexState{Base: Event{Agent: "Codex", Session: Hash("codex", path)}, Seen: map[string]bool{}, Timed: map[string]bool{}}
	if err := c.restore(&s); err != nil {
		return err
	}
	base, owner, provider := s.Base, s.Owner, s.Provider
	inherited, automation, subscribed := s.Inherited, s.Automation, s.Subscribed
	sessionConflict, turnConflict := s.SessionConflict, s.TurnConflict
	historyStart, ordinal, prev, turn, latest, seen, timed := s.HistoryStart, s.Ordinal, s.Prev, s.Turn, s.Latest, s.Seen, s.Timed
	// A last-only or native-only record has already been charged. Advance
	// the input/output baseline so the next cumulative update won't charge
	// it again. Never extrapolate optional breakdowns across a gap.
	advance := func(input, output int64) {
		if prev != nil {
			input += prev.Input
			output += prev.Output
		} else if inherited {
			return // A fork without a baseline may include the parent's usage.
		}
		prev = &codexUsage{Input: input, Output: output}
	}
	flush := func() {
		unique := turn.Events[:0]
		for i, e := range turn.Events {
			if seen[e.ID] {
				continue
			}
			seen[e.ID] = true
			if turn.Native && i >= turn.Covered {
				advance(e.Input, e.Output)
			}
			unique = append(unique, e)
		}
		// One first-token delay per completed turn. Anchor it to the first
		// retained model response, never every token_count or replayed turn.
		if turn.Completed && (turn.ID == "" || !timed[turn.ID]) {
			for i := range unique {
				e := &unique[i]
				if e.Output <= 0 {
					continue
				}
				if turn.ID != "" {
					timed[turn.ID] = true
				}
				if turn.TTFT <= turn.Duration || turn.Duration == 0 {
					e.TTFTms = int64(turn.TTFT)
				}
				// A single observed record is insufficient if the journal
				// omitted another response. Require matching cumulative usage.
				usage := codexCounters{e.Input, e.Cached, e.Output}
				if turn.Native && len(unique) == 1 && !turn.Unsafe && turn.Total != nil && turn.Total.matchesRequest(usage, e.RawTotal) &&
					turn.StartedID != "" && turn.StartedID == turn.ID && e.GenerationMS == 0 {
					e.recordTiming(turn.TTFT, turn.Duration, 0)
				}
				break
			}
		}
		// A prompt has the same ID whether still pending, archived or
		// metered. A foreign receipt in a fork is evidence of replay,
		// not an unanswered question in the child. A few legacy journals
		// lack a start timestamp, so use their first receipt's time.
		prompt := turn.User && (len(unique) > 0 || len(turn.Events) == 0 && !turn.Foreign)
		if prompt {
			e := base
			e.At, e.Users, e.Provider = turn.UserAt, 1, codexProvider(provider, subscribed)
			if len(unique) > 0 {
				first := unique[0]
				e.CodexTurnMarked = true
				if e.At <= 0 {
					e.At = first.At
				}
				e.Model, e.Effort, e.Dir, e.Fast, e.Caller = first.Model, first.Effort, first.Dir, first.Fast, first.Caller
				if first.Provider != "未识别" || !subscribed {
					e.Provider = first.Provider
				}
			}
			if turn.ID != "" {
				e.ID = Hash("codex-prompt", turn.ID)
			} else if turn.UserAt > 0 {
				e.ID = Hash("codex-prompt", base.Session, strconv.FormatInt(turn.UserAt, 10))
			} else if len(unique) > 0 {
				e.ID = Hash("codex-prompt-receipt", unique[0].ID)
			}
			if e.At > 0 && !seen[e.ID] {
				seen[e.ID] = true
				emit(e)
			}
		}
		for i, e := range unique {
			if e.Provider == "未识别" && subscribed {
				e.Provider = codexProvider(provider, true)
			}
			e.CodexTurnMarked = (i == 0 && prompt) || automation || turn.Automatic
			if i == len(unique)-1 && turn.User && turn.Reply {
				e.Replies = 1
			}
			emit(e)
		}
		turn = codexTurn{}
	}

	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 64<<10), 64<<20)
	for ; scan.Scan(); ordinal++ {
		line := scan.Bytes()
		// Most bytes are tool output or response history. Filter on the
		// envelope before decoding and still count every physical ordinal.
		if ordinal < historyStart {
			continue
		}
		head := line[:min(len(line), 180)]
		if bytes.Contains(head, []byte(`"item_completed"`)) || bytes.Contains(head, []byte(`"response_item"`)) {
			// Tool calls and returns make the turn clock unsuitable for
			// speed. Keep skipping bodies, including tool arguments/output.
			if bytes.Contains(head, []byte(`_call`)) || bytes.Contains(head, []byte(`Tool`)) {
				turn.Unsafe = true
			}
			continue
		}
		if !bytes.Contains(head, []byte(`"token_usage_record"`)) &&
			!bytes.Contains(head, []byte(`"event_msg"`)) &&
			!bytes.Contains(head, []byte(`"turn_context"`)) &&
			!bytes.Contains(head, []byte(`"session_meta"`)) {
			continue
		}
		var entry codexEntry
		if json.Unmarshal(line, &entry) != nil {
			continue
		}
		p := entry.Payload
		if entry.Type == "session_meta" {
			// A fork may replay the parent's session_meta and turns verbatim.
			if owner != "" {
				continue
			}
			switch p.Originator {
			case "codex_work_desktop":
				if p.ID == "" {
					if c != nil {
						c.State = nil
						c.Tail = nil
					}
					return nil // Cannot reconcile it with the thread summary.
				}
				base.Agent = "ChatGPT Work"
			case "T3 Code":
				base.Caller = "T3 Code"
			case "orca_desktop":
				base.Caller = "Orca"
			}
			owner, provider, subscribed = p.ID, p.Provider, p.Scoped || base.Agent == "ChatGPT Work"
			sessionConflict = entry.conflictsWithOpenAI()
			if owner != "" {
				base.Session = Hash("codex", owner)
			}
			automation = bool(p.ThreadSource || p.Source) || p.HistoryStart > 0
			historyStart, inherited = p.HistoryStart, p.Fork != "" || p.HistoryStart > 0
			p.codexSettings.apply(&base)
			continue
		}
		kind := entry.Type
		if kind == "event_msg" {
			kind = p.Type
		}
		if p.Thread != "" && owner != "" && p.Thread != owner {
			if (kind == "token_usage_record" || kind == "token_count") && (p.Turn == "" || turn.ID == "" || p.Turn == turn.ID) {
				turn.Foreign = true
			}
			continue
		}
		mismatch := p.Turn != "" && turn.ID != "" && p.Turn != turn.ID
		if mismatch && kind == "task_complete" {
			continue
		}
		// A context can precede task_started for the same turn. Keep its
		// conflict until a different turn or an unlabelled task starts.
		if mismatch || (kind == "task_started" && (turn.ID == "" || p.Turn == "")) {
			turnConflict = false
		}
		if kind == "task_started" || ((kind == "turn_context" || kind == "token_usage_record") && mismatch) {
			flush()
		}
		if p.Turn != "" {
			turn.ID = p.Turn
		}
		at := entry.Timestamp.Unix()
		switch kind {
		case "thread_settings_applied":
			p.Settings.apply(&base)
			if p.Settings.ProviderID != "" {
				provider = p.Settings.ProviderID
			}
		case "turn_context":
			p.codexSettings.apply(&base)
			turnConflict = turnConflict || entry.conflictsWithOpenAI()
		case "task_started":
			turn.StartedID = p.Turn
			turn.Automatic = automation || automatedTurn(p.Attribution.Trigger)
			switch p.Attribution.Trigger {
			case "composer", "exec", "realtime":
				turn.User, turn.UserAt = !turn.Automatic, at
			}
		case "user_message":
			turn.User = !automation && !turn.Automatic
			if turn.UserAt <= 0 {
				turn.UserAt = at
			}
		case "task_complete":
			turn.Reply = true
			if !turn.Completed {
				turn.Completed = true
				turn.TTFT, turn.Duration = p.TTFT, p.Duration
				if p.TurnUsage != nil {
					turn.Total = p.TurnUsage
				}
				if p.Turn == "" {
					turn.Unsafe = true
				}
			}
		case "agent_message":
			turn.Reply = p.Phase == "" || p.Phase == "final_answer"
		case "token_usage_record", "token_count":
			if at <= 0 {
				continue
			}
			if l := p.Limits; l != nil && (l.ID == "" || l.ID == "codex") {
				subscribed = subscribed || (l.Plan != "" && l.Plan != "unknown")
				if at >= latest.At {
					if q := l.quota(at); len(q.Limits) > 0 {
						latest = q
					}
				}
			}
			e := base
			// Receipt-level overrides apply only to this event.
			p.codexSettings.applyTier(&e)
			if base.Agent == "Codex" && orca[owner][turn.ID] {
				e.Caller = "Orca"
			}
			e.At, e.Provider = at, codexProvider(provider, subscribed)
			if kind == "token_usage_record" {
				if p.Turn == "" || !p.Usage.valid() || (p.TurnUsage != nil && !p.TurnUsage.matchesRequest(p.Usage.counters(), p.Usage.Total.n)) {
					turn.Unsafe = true
				}
				if p.TurnUsage != nil && !turn.Completed {
					turn.Total = p.TurnUsage
				}
				if p.Usage.Output > 0 {
					e.GenerationMS = int64(p.Generation)
				}
				if p.Model != "" {
					e.Model = p.Model
				}
				if p.Response != "" {
					e.ID = Hash("codex-response", p.Response)
				} else {
					e.ID = Hash("codex-native", turn.ID, entry.Timestamp.String(), fmt.Sprint(p.Usage.counters()))
				}
				turn.add(e, p.Usage, true)
				continue
			}
			total := p.Info.Total
			if total != nil && !total.valid() {
				total = nil // A metadata-only object cannot reset the baseline.
			}
			u := codexSnapshot(prev, total, p.Info.Last, inherited)
			if total != nil {
				if turn.Native && (prev == nil || prev.Input != total.Input || prev.Output != total.Output) {
					turn.Covered = len(turn.Events)
				}
				prev = total
			}
			if turn.Native || !u.valid() {
				continue
			}
			// This legacy fallback is verified only for direct Codex snapshots.
			// Do not extend it to delegated calls or set subscribed.
			// T3 Code is an interactive launcher. Preserve its existing billing evidence.
			if e.Agent == "Codex" && (e.Caller == "" || e.Caller == "T3 Code") && e.Provider == "未识别" && provider == "openai" &&
				!sessionConflict && !turnConflict && !entry.conflictsWithOpenAI() &&
				p.Limits.legacySubscription(at) {
				e.Provider = "ChatGPT 订阅"
			}
			// A fork can rewrite timestamps but keeps the original turn ID.
			key := turn.ID
			if key == "" || total == nil {
				key += entry.Timestamp.String()
			}
			if total == nil {
				advance(u.Input, u.Output)
				total = &u
			}
			e.ID = Hash("codex-snapshot", key, fmt.Sprint(total.counters()))
			turn.add(e, u, false)
			turn.Covered = len(turn.Events)
		default:
			// Unknown activity (tool, approval, retry, interruption, etc.)
			// does not invalidate token totals or measured first-token time.
			turn.Unsafe = true
		}
	}
	if err := scan.Err(); err != nil {
		return err
	}
	if err := c.finish(codexState{base, owner, provider, inherited, automation, subscribed, sessionConflict, turnConflict, historyStart, ordinal, prev, turn, latest, seen, timed}, emit, func(out func(Event)) {
		emit = out
		flush()
	}); err != nil {
		return err
	}
	if latest.At > 0 && report != nil && base.Agent != "ChatGPT Work" {
		report(latest)
	}
	return nil
}
