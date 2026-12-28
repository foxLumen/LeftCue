package collect

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const grokAPIProvider = "Grok API"

// The Grok desktop daemon can hold migrated Cursor sessions. Its project
// transcripts and context snapshots are not independent API receipts.
// Native Pi calls are handled by Pi. Only look here for explicit local exports.
func GrokAPI(_ string, dataDir string) []Source {
	src := Source{Agent: grokAPIProvider, Parse: parseGrokAPI, Incremental: resumeGrokAPI}
	if root := sessionDir(dataDir, "imports", "grok-api"); root != "" {
		entries, _ := os.ReadDir(root)
		for _, f := range entries {
			if f.Type().IsRegular() && !strings.HasPrefix(f.Name(), ".") && strings.EqualFold(filepath.Ext(f.Name()), ".jsonl") {
				src.Files = append(src.Files, filepath.Join(root, f.Name()))
			}
		}
	}
	return []Source{src}
}

func grokResponseID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 256 || strings.ContainsAny(id, "\x00\r\n") {
		return ""
	}
	return Hash("grok-api", id)
}

// Responses reports cache reads inside input and reasoning inside output.
// No cache-write or tool-input meter is documented in this receipt. In
// particular, num_server_side_tools_used is a call count, not a token count.
type grokUsage struct {
	Input   *int64 `json:"input_tokens"`
	Output  *int64 `json:"output_tokens"`
	Total   *int64 `json:"total_tokens"`
	Details struct {
		Cached *int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputDetails struct {
		Reasoning int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

func (u grokUsage) apply(e *Event) bool {
	const maxTokens = 100_000_000_000
	var cached int64
	if u.Details.Cached != nil {
		cached = *u.Details.Cached
	}
	reasoning := u.OutputDetails.Reasoning
	if u.Input == nil && u.Output == nil && u.Total != nil && cached == 0 && reasoning == 0 {
		e.Unsplit, e.RawTotal = *u.Total, *u.Total
		return e.Unsplit > 0 && e.Unsplit <= maxTokens
	}
	if u.Input == nil || u.Output == nil {
		return false
	}
	input, output := *u.Input, *u.Output
	if min(input, output, cached, reasoning) < 0 || cached > input || reasoning > output || max(input, output) > maxTokens {
		return false
	}
	total := input + output
	if total == 0 || total > maxTokens || (u.Total != nil && *u.Total != total) {
		return false
	}
	e.Input, e.Output, e.Cached = input, output, cached
	e.ReadKnown, e.Reasoning = u.Details.Cached != nil, reasoning
	if u.Total != nil {
		e.RawTotal = *u.Total
	}
	return true
}

// Do not decode headers, request contents, generated output or tool calls.
type grokResponse struct {
	ID, Model, Status, Object string
	CreatedAt                 int64  `json:"created_at"`
	ServiceTier               string `json:"service_tier"`
	Reasoning                 struct{ Effort string }
	Usage                     grokUsage
}

type grokReceipt struct {
	grokResponse
	Provider, Agent, Cwd, Type, Timestamp string
	RequestID                             string `json:"request_id"`
	Response                              *grokResponse
	TTFT                                  milliseconds `json:"ttft_ms"`
	Generation                            milliseconds `json:"generation_ms"`
}

var (
	grokAgent = regexp.MustCompile(`^[\pL\pN][\pL\pN_. +\-]{0,63}$`)
	grokModel = regexp.MustCompile(`^grok(?:[-_.][a-zA-Z0-9]+)*$`)
)

func (r grokReceipt) event() (Event, bool) {
	var e Event
	if piProvider(r.Provider) != grokAPIProvider || !grokAgent.MatchString(r.Agent) {
		return e, false
	}
	// Ignore response.created, deltas and interim usage snapshots even
	// when they have a nonzero counter. A plain response has no event type.
	if r.Type != "" && r.Type != "response.completed" {
		return e, false
	}
	resp := r.grokResponse
	if r.Response != nil {
		resp = *r.Response
	}
	if (resp.Status != "" && resp.Status != "completed") || (resp.Object != "" && resp.Object != "response") {
		return e, false
	}
	e.ID = grokResponseID(resp.ID)
	if e.ID == "" {
		e.ID = grokResponseID(r.RequestID)
	}
	if e.ID == "" || len(resp.Model) > 160 || !grokModel.MatchString(resp.Model) {
		return e, false
	}
	e.At = resp.CreatedAt
	if e.At == 0 {
		at, err := time.Parse(time.RFC3339Nano, r.Timestamp)
		if err != nil {
			return e, false
		}
		e.At = at.Unix()
	}
	if e.At <= 0 || e.At > time.Now().Unix()+86400 || !resp.Usage.apply(&e) {
		return e, false
	}
	e.Agent, e.Provider, e.Model = r.Agent, grokAPIProvider, resp.Model
	if strings.EqualFold(strings.TrimSpace(e.Agent), "Orca") {
		// Legacy standalone Orca receipts use the Grok CLI route.
		// A native response with the same ID still takes precedence.
		e.Caller, e.Agent = "Orca", "Grok CLI"
	}
	if filepath.IsAbs(r.Cwd) && !strings.ContainsAny(r.Cwd, "\x00\r\n") {
		e.Dir = r.Cwd
	}
	// Only the final response establishes the service tier. Disregard
	// request settings and any tier on the enclosing stream event.
	switch resp.ServiceTier {
	case "":
	case "priority", "default", "standard":
		priority := resp.ServiceTier == "priority"
		e.Fast = &priority
	default:
		e.UnpricedTier = true
	}
	switch resp.Reasoning.Effort {
	case "off", "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
		e.Effort = resp.Reasoning.Effort
	}
	e.recordTiming(r.TTFT, 0, r.Generation)
	return e, true
}

func parseGrokAPI(_ string, r io.Reader, emit func(Event), _ func(Quota)) error {
	return resumeGrokAPI("", r, nil, emit, nil)
}

func resumeGrokAPI(_ string, r io.Reader, c *Checkpoint, emit func(Event), _ func(Quota)) error {
	seen := make(map[string]bool)
	if err := c.restore(&seen); err != nil {
		return err
	}
	err := scanSessionLines(r, func(line grokReceipt) {
		e, ok := line.event()
		if !ok {
			return
		}
		requestID := grokResponseID(line.RequestID)
		duplicate := seen[e.ID] || seen[requestID]
		seen[e.ID] = true
		if requestID != "" {
			seen[requestID] = true
		}
		if !duplicate {
			emit(e)
		}
	})
	if err != nil {
		return err
	}
	if err := c.save(seen); err != nil {
		return err
	}
	if c != nil {
		c.Tail = []string{}
	}
	return nil
}
