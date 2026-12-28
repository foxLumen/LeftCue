package collect

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func grokEvents(t *testing.T, path, records string) []Event {
	t.Helper()
	var got []Event
	err := parseGrokAPI(path, strings.NewReader(records), func(e Event) { got = append(got, e) }, nil)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

const grokFinal = `{"provider":"xai","agent":"Grok CLI","cwd":"/example/project","type":"response.completed","response":{"id":"resp_example","created_at":1775088000,"model":"grok-4.3","status":"completed","usage":{"input_tokens":120,"input_tokens_details":{"cached_tokens":90},"output_tokens":30,"total_tokens":150}}}`

func TestGrokAPIResponseAndStream(t *testing.T) {
	direct := `{"provider":"grok-api","agent":"Orca","request_id":"request-only","timestamp":"2026-04-02T08:00:00+08:00","object":"response","status":"completed","model":"grok-4.3-fast","reasoning":{"effort":"high"},"usage":{"input_tokens":10,"output_tokens":5,"output_tokens_details":{"reasoning_tokens":2},"total_tokens":15},"ttft_ms":200,"generation_ms":600,"headers":{"Authorization":"ignored"},"output":[{"text":"ignored"}]}`
	lines := []string{
		strings.ReplaceAll(grokFinal, "completed", "created"),
		strings.Replace(grokFinal, "response.completed", "response.output_text.delta", 1),
		grokFinal, grokFinal,
		direct, direct,
		`{"provider":"xai-api","agent":"Other Agent","id":"only-total","model":"grok-4","created_at":1775088000,"usage":{"total_tokens":47}}`,
		`{"type":"response.completed","response":`,
	}
	got := grokEvents(t, "a", strings.Join(lines, "\n"))
	want := []Event{
		{ID: Hash("grok-api", "resp_example"), At: 1775088000, Agent: "Grok CLI", Provider: "Grok API", Dir: "/example/project", Model: "grok-4.3", Input: 120, Cached: 90, Output: 30, ReadKnown: true, RawTotal: 150},
		{ID: Hash("grok-api", "request-only"), At: 1775088000, Agent: "Grok CLI", Caller: "Orca", Provider: "Grok API", Model: "grok-4.3-fast", Effort: "high", Input: 10, Output: 5, Reasoning: 2, RawTotal: 15, TTFTms: 200, GenerationMS: 600},
		{ID: Hash("grok-api", "only-total"), At: 1775088000, Agent: "Other Agent", Provider: "Grok API", Model: "grok-4", Unsplit: 47, RawTotal: 47},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	copy := grokEvents(t, "other", strings.Replace(grokFinal, `"type":"response.completed",`, "", 1))
	if len(copy) != 1 || copy[0] != got[0] {
		t.Fatal("file path or stream wrapper changed identity", copy)
	}
}

func TestGrokAPIOptionalBreakdowns(t *testing.T) {
	for _, tc := range []struct {
		cached string
		known  bool
	}{
		{"0", true},
		{"null", false},
	} {
		line := strings.Replace(grokFinal, `"cached_tokens":90`, `"cached_tokens":`+tc.cached, 1)
		line = strings.Replace(line, `"total_tokens":150`, `"num_server_side_tools_used":42,"output_tokens_details":{"reasoning_tokens":23}`, 1)
		events := grokEvents(t, "api", line)
		if len(events) != 1 {
			t.Fatal(events)
		}
		e := events[0]
		if e.Input != 120 || e.Output != 30 || e.Reasoning != 23 || e.ToolInput != 0 || e.RawTotal != 0 ||
			e.ReadKnown != tc.known || e.Cached != 0 || e.WriteKnown || e.CacheWrite != 0 {
			t.Fatal("misclassified breakdown or tool call count", e)
		}
	}
}

func TestGrokAPIRejectsAmbiguousAndInvalidUsage(t *testing.T) {
	for _, change := range [][2]string{
		{`"provider":"xai",`, ""}, {"xai", "cursor-agent"}, {"xai", "openai"},
		{`"agent":"Grok CLI",`, ""}, {"Grok CLI", "private@example.com"},
		{`"id":"resp_example",`, ""}, {"resp_example", " "},
		{`"created_at":1775088000,`, ""}, {"1775088000", "1775088000000"},
		{"grok-4.3", ""}, {"grok-4.3", "gpt-4"}, {"grok-4.3", "grok-4\nprivate"},
		{"response.completed", "response.created"}, {"response.completed", "response.failed"},
		{`"status":"completed"`, `"status":"in_progress"`},
		{"90", "-1"}, {"90", "121"}, {"150", "149"}, {"30", "-30"},
		{`"output_tokens":30`, `"output_tokens":30,"output_tokens_details":{"reasoning_tokens":31}`},
		{`"output_tokens":30`, `"output_tokens":30,"output_tokens_details":{"reasoning_tokens":-2}`},
		{`"output_tokens":30,`, ""}, {"120", "9223372036854775807"},
	} {
		line := strings.Replace(grokFinal, change[0], change[1], 1)
		if line == grokFinal || len(grokEvents(t, "file", line)) != 0 {
			t.Errorf("accepted malformed record when replacing %q with %q", change[0], change[1])
		}
	}
}

func TestPiGrokAPIAttribution(t *testing.T) {
	apiEvents := grokEvents(t, "api", grokFinal)
	if len(apiEvents) != 1 {
		t.Fatal(apiEvents)
	}
	imported := apiEvents[0]
	for _, caller := range []string{"", "Orca"} {
		for _, provider := range []string{"xai", "xai-api", "grok-api", "cursor-agent", "unverified"} {
			records := fmt.Sprintf(`{"type":"model_change","provider":%q,"modelId":"grok-4.3"}
{"type":"message","id":"entry","timestamp":"2026-04-02T00:00:00Z","message":{"role":"assistant","responseId":"resp_example","usage":{"input":30,"cacheRead":90,"output":30,"totalTokens":150}}}`, provider)
			var got []Event
			err := parsePi("journal", strings.NewReader(records), func(e Event) { got = append(got, e) }, func(string) string { return caller })
			if err != nil || len(got) != 1 {
				t.Fatal(got, err)
			}
			e := got[0]
			api := provider != "cursor-agent" && provider != "unverified"
			if api {
				if e.Agent != "Pi" || e.Caller != caller || e.Bridge != "" || e.Provider != "Grok API" || e.ID != imported.ID ||
					e.Input != imported.Input || e.Cached != imported.Cached || e.Output != imported.Output {
					t.Fatal("incorrect API owner, usage or identity", e)
				}
			} else {
				if e.Provider != "未识别" || e.Agent != "Pi" || e.Caller != caller ||
					(e.Bridge == "cursor-agent") != (provider == "cursor-agent") || e.ID == imported.ID {
					t.Fatal("model name alone must not imply API billing", e)
				}
			}
		}
	}
}

func TestGrokAPIDuplicateRequestAndPiFallback(t *testing.T) {
	const request = `"request_id":"original",`
	withBoth := strings.Replace(grokFinal, `"type":`, request+`"type":`, 1)
	withRequestOnly := strings.Replace(withBoth, `"id":"resp_example",`, "", 1)
	records := strings.Join([]string{grokFinal, withBoth, withRequestOnly}, "\n")
	if got := grokEvents(t, "api", records); len(got) != 1 || got[0].ID != Hash("grok-api", "resp_example") {
		t.Fatal("request fallback double counted", got)
	}
	// A non-string response ID must not make Pi drop unrelated usage.
	const pi = `{"type":"message","id":"one","timestamp":"2026-04-02T00:00:00Z","message":{"provider":"google","role":"assistant","responseId":1,"usage":{"input":7}}}
{"type":"message","id":"two","timestamp":"2026-04-02T00:00:00Z","message":{"provider":"xai","model":"grok-4.3","role":"assistant","usage":{"input":4}}}`
	got := parseJournal(t, Pi(t.TempDir())[0], "pi", strings.NewReader(pi))
	if len(got) != 2 || got[0].Provider != "Gemini API" || got[1].ID != Hash("pi", "assistant", "two", "2026-04-02T00:00:00Z") {
		t.Fatal("lost native Pi identity", got)
	}
}

func TestGrokAPIDiscovery(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	write := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(grokFinal), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, ".grok", "agent-host-daemon", "projects", "p", "agent-transcripts", "migrated.jsonl"))
	if len(GrokAPI(home, data)[0].Files) != 0 {
		t.Fatal("included migrated Cursor records")
	}
	dir := filepath.Join(data, "imports", "grok-api")
	path := filepath.Join(dir, "accepted.jsonl")
	write(path)
	for _, name := range []string{"misc.json", ".hidden.jsonl", "nested/copy.jsonl"} {
		write(filepath.Join(dir, name))
	}
	if err := os.Symlink(path, filepath.Join(dir, "alias.jsonl")); err != nil {
		t.Fatal(err)
	}
	src := GrokAPI(home, data)
	if len(src) != 1 || src[0].Agent != "Grok API" || !reflect.DeepEqual(src[0].Files, []string{path}) {
		t.Fatal(src)
	}
}

func TestGrokAPIResponseTier(t *testing.T) {
	for _, tc := range []struct {
		tier     string
		unpriced bool
	}{{"priority", false}, {"standard", false}, {"default", false}, {"", false}, {"flex", true}, {"fast", true}, {"future", true}} {
		line := strings.Replace(grokFinal, `"type":`, `"service_tier":"priority","request":{"service_tier":"priority"},"type":`, 1)
		if tc.tier != "" {
			line = strings.Replace(line, `"model":`, `"service_tier":"`+tc.tier+`","model":`, 1)
		}
		got := grokEvents(t, "test", line)
		if len(got) != 1 || got[0].UnpricedTier != tc.unpriced || (got[0].Fast == nil) != (tc.unpriced || tc.tier == "") ||
			(got[0].Fast != nil && *got[0].Fast) != (tc.tier == "priority") {
			t.Errorf("response tier %q: %+v", tc.tier, got)
		}
	}
}
