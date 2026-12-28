package collect

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGeminiRewritesAndContext(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".gemini", "tmp", "slug")
	if err := os.MkdirAll(filepath.Join(dir, "chats"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".project_root"), []byte("/example"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "chats", "session-1.jsonl")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	src := Gemini(home)[0]
	if len(src.Files) != 1 || src.Files[0] != path {
		t.Fatal("failed to find session")
	}
	records := fmt.Sprintf(`{"sessionId":"s1","projectHash":"%x"}
{"type":"user","id":"d04923d38bb0f6017037e74183378ef4","timestamp":"2026-05-01T00:00:00Z","content":[{"text":"environment"}]}
{"type":"user","id":"u1","timestamp":"2026-05-01T00:00:01Z","content":[{"text":"test"}]}
{"type":"gemini","id":"m1","timestamp":"2026-05-01T00:00:02Z","model":"example","content":"partial"}
{"type":"gemini","id":"m1","timestamp":"2026-05-01T00:00:02Z","model":"example","content":"updated","tokens":{"input":10,"cached":4,"output":7,"thoughts":2,"tool":1,"total":20}}
{"type":"gemini","id":"m1","timestamp":"2026-05-01T00:00:02Z","model":"example","toolCalls":[{}],"content":"updated"}
{"type":"user","id":"tool","timestamp":"2026-05-01T00:00:03Z","content":[{"functionResponse":{}}]}
{"type":"gemini","id":"m2","timestamp":"2026-05-01T00:00:04Z","model":"example","authType":"gemini-api-key","content":"answer","tokens":{"total":15}}
`, sha256.Sum256([]byte("/example")))
	got := parseJournal(t, src, path, strings.NewReader(records))
	for _, e := range got {
		if e.Agent != "Gemini" || e.SourceAgent != "Gemini CLI" {
			t.Fatalf("unexpected agent: %+v", e)
		}
	}
	if len(got) != 3 || got[0].Users != 1 || got[0].Model != "example" || got[0].Dir != "/example" || got[0].Provider != "未识别" {
		t.Fatalf("bad project, provider or users %+v", got)
	}
	if got[1].Input != 11 || got[1].Cached != 4 || got[1].Output != 9 || got[1].Replies != 0 || got[2].Unsplit != 15 || got[2].Replies != 1 || got[2].Provider != "Gemini API" {
		t.Fatalf("bad updates or final reply %+v", got)
	}
	if !got[1].ReadKnown || got[1].WriteKnown || got[1].ToolInput != 1 || got[1].Reasoning != 2 ||
		got[1].RawTotal != 20 || got[1].Input+got[1].Output != got[1].RawTotal ||
		got[2].RawTotal != 15 || got[2].ReadKnown || got[2].WriteKnown {
		t.Fatalf("lost cache and token details on message rewrite %+v", got)
	}
	if geminiProject(path, strings.Repeat("0", 64)) != "" {
		t.Fatal("mismatched project hash accepted")
	}
}

func TestGeminiResumesLegacyAgent(t *testing.T) {
	src := Gemini(t.TempDir())[0]
	if src.Agent != "Gemini CLI" {
		t.Fatalf("file source changed: %q", src.Agent)
	}
	base := Event{Agent: "Gemini CLI", Provider: "未识别", Session: Hash("gemini", "s")}
	prompt := base
	prompt.ID, prompt.Users, prompt.At = Hash("gemini", "user", "q"), 1, 1
	var c Checkpoint
	if err := c.save(geminiState{Base: base, Billing: map[string]geminiEvidence{}, Events: []Event{prompt}}); err != nil {
		t.Fatal(err)
	}
	const reply = `{"type":"gemini","id":"a","timestamp":"1970-01-01T00:00:02Z","model":"m","tokens":{"total":12}}`
	var got []Event
	if err := src.Incremental("sample", strings.NewReader(reply), &c, func(e Event) { got = append(got, e) }, nil); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != prompt.ID || got[0].Users != 1 || got[0].GeminiReceipt != got[1].ID ||
		got[1].ID != Hash("gemini", "gemini", "a") || got[1].Unsplit != 12 {
		t.Fatalf("lost prompt or linked receipt: %+v", got)
	}
	for _, e := range got {
		if e.Agent != "Gemini" || e.SourceAgent != "Gemini CLI" || e.Provider != "未识别" ||
			e.Session != base.Session || e.Model != "m" {
			t.Fatalf("unexpected attribution: %+v", e)
		}
	}
	var saved geminiState
	if err := c.restore(&saved); err != nil {
		t.Fatal(err)
	}
	for _, e := range append(saved.Events, saved.Base) {
		if e.Agent != "Gemini" || e.SourceAgent != "Gemini CLI" {
			t.Fatalf("saved legacy agent: %+v", e)
		}
	}
}

func TestGeminiBillingScope(t *testing.T) {
	const records = `{"sessionId":"s1","auth_type":"gemini-api-key"}
{"type":"gemini","id":"a","timestamp":"2026-05-01T00:00:01Z","tokens":{"total":1}}
{"type":"gemini","id":"b","sessionId":"s1","timestamp":"2026-05-01T00:00:02Z","provider":"google-ai-ultra","tokens":{"total":2}}
{"type":"info","id":"notice","sessionId":"s1","auth_type":"vertex-ai"}
{"type":"gemini","id":"c","timestamp":"2026-05-01T00:00:03Z","tokens":{"total":3}}
{"$set":{"provider":"google-ai-ultra"}}
{"$set":{"lastUpdated":"2026-05-01T00:00:04Z"}}
{"type":"gemini","id":"d","timestamp":"2026-05-01T00:00:04Z","tokens":{"total":4}}
{"type":"gemini","id":"e","timestamp":"2026-05-01T00:00:05Z","auth_type":"gemini-api-key","tokens":{"total":5}}
{"type":"gemini","id":"f","timestamp":"2026-05-01T00:00:06Z","provider":"gemini-api","tokens":{"total":6}}
{"type":"gemini","id":"a","timestamp":"2026-05-01T00:00:01Z","toolCalls":[{}]}
{"$set":{"authType":"vertex-ai"}}
{"type":"gemini","id":"g","timestamp":"2026-05-01T00:00:07Z","tokens":{"total":7}}
{"sessionId":"s2"}
{"type":"gemini","id":"h","timestamp":"2026-05-01T00:00:08Z","tokens":{"total":8}}`
	got := parseJournal(t, Gemini(t.TempDir())[0], "sample", strings.NewReader(records))
	want := []string{"Gemini API", "Google 订阅", "Gemini API", "Google 订阅", "Gemini API", "Gemini API", "未识别", "未识别"}
	if len(got) != len(want) {
		t.Fatalf("got %d events, want %d", len(got), len(want))
	}
	for i, event := range got {
		if event.GeminiBillingMarked != (i < 7) {
			t.Errorf("event %d: unexpected session marker state %t", i, event.GeminiBillingMarked)
		}
		if event.Provider != want[i] || event.Unsplit != int64(i+1) {
			t.Errorf("event %d: provider %q total %d, want %q total %d", i, event.Provider, event.Unsplit, want[i], i+1)
		}
	}
}

func TestGeminiBillingMarkedDistinguishesUnknownFromAbsent(t *testing.T) {
	const records = `{"sessionId":"s1"}
{"type":"gemini","id":"a","timestamp":"2026-05-01T00:00:01Z","tokens":{"total":1}}
{"type":"gemini","id":"a","provider":"other-product"}
{"type":"gemini","id":"b","timestamp":"2026-05-01T00:00:02Z","authType":"","provider":"","tokens":{"total":2}}
{"type":"gemini","id":"c","provider":"google-ai-ultra"}
{"type":"gemini","id":"c","timestamp":"2026-05-01T00:00:03Z","auth_type":"gemini-api-key","tokens":{"total":3}}
{"$set":{"authType":"vertex-ai"}}
{"type":"gemini","id":"b","timestamp":"2026-05-01T00:00:02Z","toolCalls":[{}]}
{"type":"gemini","id":"d","timestamp":"2026-05-01T00:00:04Z","tokens":{"total":4}}
{"type":"gemini","id":"e","timestamp":"2026-05-01T00:00:05Z","tokens":{"total":5}}
{"$set":{"sessionId":"s2"}}
{"type":"gemini","id":"d","timestamp":"2026-05-01T00:00:06Z","tokens":{"total":6}}
{"type":"gemini","id":"e","timestamp":"2026-05-01T00:00:07Z","content":"reply"}
{"type":"gemini","id":"f","timestamp":"2026-05-01T00:00:08Z","tokens":{"total":8}}`
	got := parseJournal(t, Gemini(t.TempDir())[0], "sample", strings.NewReader(records))
	want := []bool{true, false, true, false, true, false}
	if len(got) != len(want) {
		t.Fatalf("got %d events, want %d", len(got), len(want))
	}
	for i, e := range got {
		if e.Provider != "未识别" || e.GeminiBillingMarked != want[i] || e.Unsplit != []int64{1, 2, 3, 6, 5, 8}[i] {
			t.Errorf("event %d: got %+v, want marked=%t", i, e, want[i])
		}
	}
}

func TestGeminiNonStringAuthMarkerPreservesCounts(t *testing.T) {
	const records = `{"sessionId":"s","provider":"gemini-api"}
{"type":"gemini","id":"a","timestamp":"2026-05-01T00:00:01Z","auth_type":{"value":"gemini-api-key"},"tokens":{"total":1}}
{"type":"gemini","id":"b","timestamp":"2026-05-01T00:00:02Z","auth_type":42,"tokens":{"total":2}}
{"type":"gemini","id":"c","timestamp":"2026-05-01T00:00:03Z","tokens":{"total":3}}
{"sessionId":"other","auth_type":5}
{"type":"gemini","id":"d","timestamp":"2026-05-01T00:00:04Z","tokens":{"total":4}}
{"sessionId":"none"}
{"type":"gemini","id":"e","timestamp":"2026-05-01T00:00:05Z","auth_type":null,"tokens":{"total":5}}`
	got := parseJournal(t, Gemini(t.TempDir())[0], "sample", strings.NewReader(records))
	if len(got) != 5 {
		t.Fatalf("optional auth marker changed the number of calls: %d", len(got))
	}
	for i, provider := range []string{"未识别", "未识别", "Gemini API", "未识别", "未识别"} {
		if got[i].Provider != provider || got[i].GeminiBillingMarked != (i != 4) || got[i].Unsplit != int64(i+1) {
			t.Errorf("event %d: unexpected billing or usage %+v", i, got[i])
		}
	}
}

func TestGeminiBillingOnMessageRewrites(t *testing.T) {
	const records = `{"sessionId":"s","provider":"google-ai-ultra"}
{"type":"gemini","id":"a","timestamp":"2026-05-01T00:00:01Z","model":"example","authType":"gemini-api-key"}
{"type":"gemini","id":"a","timestamp":"2026-05-01T00:00:01Z","model":"example","tokens":{"input":8,"output":2,"cached":4,"total":10}}
{"type":"gemini","id":"b","timestamp":"2026-05-01T00:00:02Z","model":"example","tokens":{"total":12}}
{"type":"gemini","id":"b","provider":"gemini-api"}
{"type":"gemini","id":"c","auth_type":"gemini-api-key"}
{"type":"gemini","id":"c","timestamp":"2026-05-01T00:00:03Z","model":"example","tokens":{"total":13}}
{"type":"gemini","id":"d","timestamp":"2026-05-01T00:00:04Z","model":"example","tokens":{"total":14}}
{"type":"user","id":"d","provider":"gemini-api"}`
	got := parseJournal(t, Gemini(t.TempDir())[0], "sample", strings.NewReader(records))
	if len(got) != 4 || got[0].Cached != 4 || !got[0].ReadKnown || got[0].Input != 8 || got[0].Output != 2 {
		t.Fatal("changed message counts or cache counters", got)
	}
	for i, provider := range []string{"Gemini API", "Gemini API", "Gemini API", "Google 订阅"} {
		if got[i].Provider != provider || got[i].Model != "example" || got[i].RawTotal != []int64{10, 12, 13, 14}[i] {
			t.Errorf("event %d: got %+v, want %q", i, got[i], provider)
		}
	}
}

func TestGeminiAmbiguousBillingIsNotASubscriptionOrAPI(t *testing.T) {
	for _, auth := range []string{"oauth-personal", "compute-default-credentials", "vertex-ai", "cloud-shell", "gateway", "other"} {
		records := fmt.Sprintf(`{"sessionId":"s","provider":"gemini-api"}
{"type":"gemini","id":"a","timestamp":"2026-05-01T00:00:01Z","authType":%q}
{"type":"gemini","id":"a","timestamp":"2026-05-01T00:00:01Z","tokens":{"total":5}}`, auth)
		got := parseJournal(t, Gemini(t.TempDir())[0], "sample", strings.NewReader(records))
		if len(got) != 1 || got[0].Provider != "未识别" {
			t.Errorf("%s unexpectedly inherited the session provider: %+v", auth, got)
		}
	}
}

func TestGeminiBillingRequiresConsistentMarkersFromThisMessage(t *testing.T) {
	const records = `{"sessionId":"s","provider":"google-ai-ultra"}
{"type":"gemini","id":"a","timestamp":"2026-05-01T00:00:01Z","provider":"google-ai-ultra","tokens":{"total":1}}
{"type":"gemini","id":"a","authType":"gemini-api-key"}
{"type":"gemini","id":"b","timestamp":"2026-05-01T00:00:02Z","provider":"google-ai-ultra","authType":"oauth-personal","tokens":{"total":2}}
{"type":"gemini","id":"b","sessionId":"other","authType":"gemini-api-key"}
{"type":"gemini","id":"same","timestamp":"2026-05-01T00:00:02Z","tokens":{"total":2}}
{"$set":{"sessionId":"new"}}
{"type":"gemini","id":"c","timestamp":"2026-05-01T00:00:03Z","content":"gemini-api-key","tokens":{"total":3}}
{"type":"gemini","id":"unused","authType":"gemini-api-key"}
{"type":"gemini","id":"d","timestamp":"2026-05-01T00:00:04Z","tokens":{"total":4}}`
	got := parseJournal(t, Gemini(t.TempDir())[0], "sample", strings.NewReader(records))
	if len(got) != 5 || got[0].Provider != "未识别" || got[1].Provider != "Google 订阅" ||
		got[2].Provider != "Google 订阅" || got[3].Provider != "未识别" || got[4].Provider != "未识别" {
		t.Fatal("conflicting or unrelated markers affected billing", got)
	}
}

func TestGeminiSessionIdentitySurvivesHeadersAndInlineIDs(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".project_root"), []byte("/example"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "chats", "session-test.jsonl")
	header := fmt.Sprintf(`"sessionId":"s","projectHash":"%x","authType":"gemini-api-key"`, sha256.Sum256([]byte("/example")))
	for _, tc := range []struct{ first, nextProvider string }{
		{`{"type":"session",` + header + `}`, "Gemini API"},
		{`{"id":"session",` + header + `}`, "Gemini API"},
		{`{"id":"a","type":"gemini","timestamp":"2026-05-01T00:00:01Z","tokens":{"total":1},` + header + `}`, "未识别"},
	} {
		records := tc.first + `
{"type":"gemini","id":"b","timestamp":"2026-05-01T00:00:02Z","tokens":{"total":2}}`
		got := parseJournal(t, Gemini(t.TempDir())[0], path, strings.NewReader(records))
		last := got[len(got)-1]
		if last.Dir != "/example" || last.Session != Hash("gemini", "s") ||
			last.Provider != tc.nextProvider || last.ID != Hash("gemini", "gemini", "b") {
			t.Errorf("incorrect identity or billing for %s: %+v", tc.first, last)
		}
	}
}

func TestGeminiSameIDInDifferentSessionsNeverCombinesUsageAndProvider(t *testing.T) {
	const records = `{"sessionId":"s1","provider":"gemini-api"}
{"type":"gemini","id":"a","timestamp":"2026-05-01T00:00:01Z","tokens":{"total":10}}
{"type":"gemini","id":"b","timestamp":"2026-05-01T00:00:02Z","authType":"gemini-api-key","tokens":{"total":11}}
{"sessionId":"s2","provider":"google-ai-ultra"}
{"type":"gemini","id":"a","timestamp":"2026-05-01T00:00:03Z","content":"other"}
{"type":"gemini","id":"b","timestamp":"2026-05-01T00:00:04Z","tokens":{"total":12}}`
	got := parseJournal(t, Gemini(t.TempDir())[0], "sample", strings.NewReader(records))
	if len(got) != 2 || got[0].Unsplit != 10 || got[0].Provider != "Gemini API" || got[0].Session != Hash("gemini", "s1") ||
		got[1].Unsplit != 12 || got[1].Provider != "Google 订阅" || got[1].Session != Hash("gemini", "s2") {
		t.Fatal("mixed usage or identity between sessions", got)
	}
}

func TestGeminiCacheExcludesToolPrompt(t *testing.T) {
	const records = `{"type":"gemini","id":"a","timestamp":"2026-05-01T00:00:01Z","tokens":{"input":3,"cached":0,"tool":5,"thoughts":2,"output":1,"total":11}}
{"type":"gemini","id":"b","timestamp":"2026-05-01T00:00:02Z","tokens":{"input":3,"cached":null,"tool":5,"output":1}}
{"type":"gemini","id":"c","timestamp":"2026-05-01T00:00:03Z","tokens":{"input":3,"cached":4,"tool":5,"output":1}}`
	got := parseJournal(t, Gemini(t.TempDir())[0], "sample", strings.NewReader(records))
	if len(got) != 3 || !got[0].ReadKnown || got[0].Output != 3 || got[0].RawTotal != 11 ||
		got[1].ReadKnown || got[2].ReadKnown {
		t.Fatal("invalid cache coverage", got)
	}
	for _, e := range got {
		if e.Input != 8 || e.ToolInput != 5 || e.Cached != 0 || e.WriteKnown || e.PlainKnown {
			t.Fatal("tool tokens must not count toward a cache read", e)
		}
	}
}
