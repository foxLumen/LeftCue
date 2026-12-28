package collect

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func parseJournal(t *testing.T, src Source, path string, reader io.Reader) []Event {
	t.Helper()
	var got []Event
	if err := src.Parse(path, reader, func(e Event) { got = append(got, e) }, nil); err != nil {
		t.Fatal(err)
	}
	for _, e := range got {
		if e.Agent != ProductAgent(src.Agent) || e.Session == "" || e.ID == "" || e.At <= 0 {
			t.Fatal("missing event metadata")
		}
	}
	return got
}

func TestPiForkAndUsage(t *testing.T) {
	const records = `
{"type":"model_change","provider":"google-ai-ultra","modelId":"example"}
{"type":"thinking_level_change","thinkingLevel":"high"}
{"type":"message","timestamp":"2026-05-03T00:00:00.000Z","id":"1","message":{"role":"user","content":"test"}}
{"type":"message","timestamp":"2026-05-03T00:00:01Z","id":"2","message":{"role":"assistant","stopReason":"toolUse","content":[{"type":"toolCall"}],"usage":{"input":22,"cacheRead":8,"cacheWrite":4,"output":6,"reasoning":3,"totalTokens":40}}}
{"type":"message","timestamp":"2026-05-03T00:00:02Z","id":"3","message":{"role":"toolResult"}}
{"type":"message","timestamp":"2026-05-03T00:00:03Z","id":"4","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"test"}],"usage":{"input":3,"output":1}}}
{"type":"message","timestamp":"2026-05-03T00:00:04Z","id":"5","message":{"role":"assistant","stopReason":"error","usage":{"totalTokens":0}}}
{"type":"model_change","provider":"cursor-agent","modelId":"other"}
{"type":"message","timestamp":"2026-05-03T00:00:05Z","id":"6","message":{"role":"user","content":[]}}
{"type":"message","timestamp":"2026-05-03T00:00:06Z","id":"7","message":{"role":"assistant","provider":"cursor-agent","usage":{"totalTokens":22}}}
{"type":"message","id":`
	src := Pi(t.TempDir())[0]
	got := parseJournal(t, src, "parent", strings.NewReader(`{"type":"session","id":"raw-parent","cwd":"/example"}`+records))
	fork := parseJournal(t, src, "fork", strings.NewReader(`{"type":"session","id":"fork","cwd":"/example","parentSession":"raw-parent"}`+records))
	if len(got) != 5 || len(fork) != len(got) || got[0].Users != 1 || got[1].Replies != 0 || got[2].Replies != 1 {
		t.Fatalf("incorrect message accounting %+v", got)
	}
	if !got[1].PlainKnown || got[1].PlainInput != 22 || got[1].Input != 34 || got[1].Cached != 8 || got[1].CacheWrite != 4 || !got[1].ReadKnown ||
		!got[1].WriteKnown || got[1].Output != 6 || got[1].Reasoning != 3 || got[1].RawTotal != 40 || got[1].Unsplit != 0 {
		t.Fatalf("incorrect token accounting %+v", got[1])
	}
	if got[3].Users != 1 || got[4].Unsplit != 22 {
		t.Fatalf("missing Cursor records %+v", got)
	}
	for i, e := range got {
		bridge, provider, model := "", "Google 订阅", "example"
		if i >= 3 {
			bridge, provider, model = "cursor-agent", "未识别", "other"
		}
		if e.ID != fork[i].ID || e.Session == fork[i].Session || e.Session == "raw-parent" ||
			e.Bridge != bridge || fork[i].Bridge != bridge || e.Provider != provider || e.Dir != "/example" || e.Model != model || e.Effort != "high" {
			t.Fatalf("bad fork identity or dimensions %+v", e)
		}
	}
}

func TestPiCachePresenceForSharedJournals(t *testing.T) {
	const records = `{"type":"message","timestamp":"2026-05-03T00:00:01Z","id":"1","message":{"role":"assistant","usage":{"input":0,"output":6,"cacheRead":0,"cacheWrite":0,"totalTokens":6}}}
{"type":"message","timestamp":"2026-05-03T00:00:02Z","id":"2","message":{"role":"assistant","usage":{"input":4,"output":2,"reasoning":8,"cacheWrite":3,"cacheWrite1h":2,"totalTokens":9}}}
{"type":"message","timestamp":"2026-05-03T00:00:03Z","id":"3","message":{"role":"assistant","usage":{"input":4,"output":2,"cacheRead":2,"cacheWrite":null}}}
{"type":"message","timestamp":"2026-05-03T00:00:04Z","id":"4","message":{"role":"assistant","usage":{"totalTokens":11,"cacheRead":null,"readKnown":true}}}`
	for _, caller := range []string{"", "Orca"} {
		var got []Event
		err := parsePi("sample", strings.NewReader(records), func(e Event) { got = append(got, e) }, func(string) string { return caller })
		if err != nil || len(got) != 4 {
			t.Fatal(len(got), err)
		}
		for i, e := range got {
			if e.Agent != "Pi" || e.Caller != caller || e.PlainKnown != (i != 3) || e.ReadKnown != (i == 0 || i == 2) || e.WriteKnown != (i == 0 || i == 1) {
				t.Fatalf("wrong presence on record %d: %+v", i, e)
			}
		}
		if got[0].Cached != 0 || got[0].RawTotal != 6 || got[1].CacheWrite != 3 || got[1].Input != 7 ||
			got[1].Reasoning != 0 || got[2].Input != 6 || got[2].RawTotal != 0 || got[3].Unsplit != 11 || got[3].RawTotal != 11 {
			t.Fatalf("invalid cache breakdown %+v", got)
		}
	}
}

func TestPiCursorSwitch(t *testing.T) {
	const records = `{"type":"model_change","provider":"cursor-agent","modelId":"cursor-model"}
{"type":"message","timestamp":"2026-05-03T00:00:01Z","id":"1","message":{"role":"assistant","usage":{"input":40,"cacheRead":12,"output":3,"totalTokens":43}}}
{"type":"message","timestamp":"2026-05-03T00:00:02Z","id":"2","message":{"role":"user","content":"test"}}
{"type":"message","timestamp":"2026-05-03T00:00:03Z","id":"3","message":{"role":"assistant","model":"another-model","provider":"google","usage":{"input":40,"cacheRead":12,"output":3,"totalTokens":55}}}`
	got := parseJournal(t, Pi(t.TempDir())[0], "mixed", strings.NewReader(records))
	if len(got) != 3 || got[0].Bridge != "cursor-agent" || got[0].Input != 40 || got[0].Cached != 12 ||
		got[1].Bridge != "" || got[1].Provider != "Gemini API" || got[2].Bridge != "" || got[2].Input != 52 {
		t.Fatalf("incorrect route switch %+v", got)
	}
}

func TestPiRoutingAndDiscovery(t *testing.T) {
	for provider, want := range map[string]string{
		"google": "Gemini API", "google-ai-ultra": "Google 订阅", "openai": "OpenAI API",
		"openai-codex": "ChatGPT 订阅", "deepseek": "DeepSeek API", "dgx-qwen": "DGX 本地", "other": "未识别",
	} {
		if got := piProvider(provider); got != want {
			t.Fatalf("%s mapped to %s", provider, got)
		}
	}
	home := t.TempDir()
	for _, name := range []string{"agent", "second"} {
		dir := filepath.Join(home, ".pi", name, "sessions")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "session.jsonl"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("agent", filepath.Join(home, ".pi", "alias")); err != nil {
		t.Fatal(err)
	}
	if got := len(Pi(home)[0].Files); got != 2 {
		t.Fatalf("got %d session files", got)
	}
}
