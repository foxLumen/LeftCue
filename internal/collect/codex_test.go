package collect

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func codexSample(t *testing.T, rows ...string) ([]Event, []Quota) {
	t.Helper()
	var data strings.Builder
	var events []Event
	var quotas []Quota
	for i, row := range rows {
		kind, payload, _ := strings.Cut(row, " ")
		fmt.Fprintf(&data, `{"timestamp":"2026-01-01T00:00:%02dZ","type":"%s","payload":%s}`+"\n", i, kind, payload)
	}
	err := codexSource(nil).Parse("example.jsonl", strings.NewReader(data.String()), func(e Event) { events = append(events, e) }, func(q Quota) { quotas = append(quotas, q) })
	if err != nil {
		t.Fatal(err)
	}
	return events, quotas
}

func TestOrcaCodexAttribution(t *testing.T) {
	const record = `token_usage_record {"turn_id":"first","response_id":"same","usage":{"input_tokens":11,"output_tokens":5}}`
	normal, _ := codexSample(t, `session_meta {"id":"main","model_provider":"openai-api"}`, record)
	orca, _ := codexSample(t, `session_meta {"id":"main","originator":"orca_desktop","model_provider":"openai-api"}`, record)
	if len(normal) != 1 || len(orca) != 1 || normal[0].Agent != "Codex" || normal[0].Caller != "" || orca[0].Agent != "Codex" || orca[0].Caller != "Orca" || orca[0].Provider != "OpenAI API" || normal[0].ID != orca[0].ID {
		t.Fatalf("unexpected owner or duplicate identity %+v %+v", normal, orca)
	}
	const id = "11111111-2222-3333-4444-555555555555"
	const filename = "rollout-2026-01-01T00-00-00-" + id + ".jsonl"
	const journal = `{"type":"session_meta","payload":{"id":"` + id + `"}}
{"timestamp":"2026-01-01T00:00:01Z","type":"token_usage_record","payload":{"turn_id":"first","response_id":"a","usage":{"input_tokens":2}}}
{"timestamp":"2026-01-01T00:00:02Z","type":"turn_context","payload":{"turn_id":"second"}}
{"timestamp":"2026-01-01T00:00:03Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":4}}}}
{"timestamp":"2026-01-01T00:00:04Z","type":"turn_context","payload":{"turn_id":"third"}}
{"timestamp":"2026-01-01T00:00:05Z","type":"token_usage_record","payload":{"response_id":"c","usage":{"input_tokens":6}}}`
	source := codexSource(map[string]map[string]bool{id: {"second": true}, "other": {"first": true}})
	if source.Resolver(filename) == codexSource(nil).Resolver(filename) {
		t.Fatal("ownership evidence must change the cache stamp")
	}
	var agents []string
	if err := source.Parse(filename, strings.NewReader(journal), func(e Event) { agents = append(agents, e.Agent+"/"+e.Caller) }, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Join(agents, ",") != "Codex/,Codex/Orca,Codex/" {
		t.Fatal("imported history incorrectly attributed", agents)
	}
}

func TestCodexNativeAndQuota(t *testing.T) {
	const native = `token_usage_record {"thread_id":"sample","turn_id":"turn","response_id":"one","usage":{"input_tokens":100,"cached_input_tokens":70,"output_tokens":20,"reasoning_output_tokens":11}}`
	events, qs := codexSample(t,
		`session_meta {"id":"sample","cwd":"/example","model_provider":"openai"}`,
		`event_msg {"type":"thread_settings_applied","thread_settings":{"model":"basic","service_tier":"priority","reasoning_effort":"medium"}}`,
		`event_msg {"type":"task_started","turn_id":"turn","turn_attribution":{"turn_trigger":"composer"}}`,
		`turn_context {"turn_id":"turn","cwd":"/example/sub","effort":"high"}`,
		native, native,
		`event_msg {"type":"token_count","info":{"last_token_usage":{"input_tokens":100,"output_tokens":20}},"rate_limits":{"plan_type":"plus","primary":{"used_percent":1}}}`,
		`token_usage_record {"thread_id":"sample","turn_id":"turn","response_id":"compact","model":"compact-model","usage":{"input_tokens":40,"output_tokens":6}}`,
		`compacted {"latest_token_usage_record":{"response_id":"compact","usage":{"input_tokens":40,"output_tokens":6}}}`,
		`event_msg {"type":"token_count","info":null,"rate_limits":{"limit_id":"codex","plan_type":"plus","primary":{"used_percent":12.5,"window_minutes":300,"resets_at":123},"secondary":{"used_percent":101,"window_minutes":10080}}}`,
		`event_msg {"type":"token_count","info":null,"rate_limits":{"limit_id":"other","primary":{"used_percent":96}}}`,
		`event_msg {"type":"task_complete","turn_id":"turn"}`,
		`event_msg {"type":"token_count"`,
	)
	if len(events) != 3 || events[0].ID != Hash("codex-prompt", "turn") || events[0].Users != 1 ||
		events[0].Session != Hash("codex", "sample") || events[0].Provider != "ChatGPT 订阅" || events[0].Model != "basic" ||
		events[0].Input+events[0].Output != 0 {
		t.Fatalf("want one prompt and 2 response records, got %+v", events)
	}
	events = events[1:]
	e := events[0]
	if e.Session != Hash("codex", "sample") || e.Provider != "ChatGPT 订阅" || e.Effort != "high" || e.Fast == nil || !*e.Fast || e.Model != "basic" || e.Dir != "/example/sub" || e.Users != 0 || e.Input != 100 || e.Cached != 70 || e.Output != 20 {
		t.Errorf("first event %+v", e)
	}
	if e := events[1]; e.Replies != 1 || e.Model != "compact-model" || e.Input != 40 || e.Output != 6 {
		t.Errorf("compaction %+v", e)
	}
	if len(qs) != 1 || qs[0].Tier != "plus" || qs[0].Provider != "ChatGPT" || len(qs[0].Limits) != 2 || qs[0].Limits[0] != (Limit{Name: "5 小时", Left: 87.5, Reset: 123}) || qs[0].Limits[1].Left != 0 {
		t.Errorf("latest quota %+v", qs)
	}
}

func TestCodexLegacySnapshots(t *testing.T) {
	first := `event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":110,"cached_input_tokens":52,"output_tokens":15},"last_token_usage":{"input_tokens":10,"cached_input_tokens":2,"output_tokens":5}}}`
	events, _ := codexSample(t,
		`session_meta {"id":"sample","forked_from_id":"parent","model_provider":"openai-api"}`,
		`turn_context {"turn_id":"one","model":"model","service_tier":"default"}`,
		first, first,
		`event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":117,"cached_input_tokens":56,"output_tokens":18}}}`,
		`compacted {}`,
		`event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":117,"cached_input_tokens":56,"output_tokens":18},"last_token_usage":{"input_tokens":99}}}`,
		`event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":4,"output_tokens":1},"last_token_usage":{"input_tokens":4,"output_tokens":1}}}`,
	)
	if len(events) != 3 || events[0].Provider != "OpenAI API" || events[0].Input != 10 || events[0].Fast == nil || *events[0].Fast || events[1].Input != 7 || events[1].Cached != 4 || events[1].Output != 3 || events[2].Input != 4 {
		t.Fatalf("bad snapshots %+v", events)
	}
	copied, _ := codexSample(t, `session_meta {"id":"fork","model_provider":"openai"}`, `turn_context {"turn_id":"one"}`, `event_msg {}`, first)
	if len(copied) != 1 || copied[0].ID != events[0].ID || copied[0].Provider != "未识别" {
		t.Fatalf("copied turn %+v", copied)
	}
}

// At the second row of codexSample both resets are exactly one window away.
const legacyCodexLimits = `{"limit_id":"codex","plan_type":null,"primary":{"used_percent":0,"window_minutes":300,"resets_at":1767243601},"secondary":{"used_percent":100,"window_minutes":10080,"resets_at":1767830401}}`

func TestCodexLegacySubscriptionPerSnapshot(t *testing.T) {
	const start = `session_meta {"id":"sample","model_provider":"openai","cwd":"/example"}`
	const current = `turn_context {"turn_id":"current"}`
	const first = `event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":10,"output_tokens":2}}}`
	const next = `event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":30,"cached_input_tokens":4,"output_tokens":5},"last_token_usage":{"input_tokens":20,"cached_input_tokens":4,"output_tokens":3}}`
	const last = `event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":40,"output_tokens":9}}}`
	const turn = `turn_context {"turn_id":"next"}`
	const native = `token_usage_record {"turn_id":"next","usage":{"input_tokens":9},"rate_limits":` + legacyCodexLimits + `}`
	const quotaOnly = `event_msg {"type":"token_count","info":null,"rate_limits":` + legacyCodexLimits + `}`
	want, _ := codexSample(t, start, current, first, next+`}`, last, turn, native)
	got, quotas := codexSample(t, start, current, first, next+`,"rate_limits":`+legacyCodexLimits+`}`, last, turn, native, quotaOnly)
	if len(want) != 4 || want[0].Provider != "未识别" || want[1].Provider != "未识别" ||
		want[2].Provider != "未识别" || want[3].Provider != "未识别" {
		t.Fatal("unexpected baseline", want)
	}
	want[1].Provider = "ChatGPT 订阅"
	if !slices.Equal(got, want) || len(quotas) != 1 || quotas[0].Tier != "" || len(quotas[0].Limits) != 2 {
		t.Fatal("only the matching snapshot should change provider", got, quotas)
	}
}

func TestCodexLegacySubscriptionConflicts(t *testing.T) {
	const start = `session_meta {"id":"sample","model_provider":"openai"}`
	const body = `"type":"token_count","info":{"last_token_usage":{"input_tokens":9}},"rate_limits":` + legacyCodexLimits + `}`
	const row = `event_msg {` + body
	for _, tc := range []struct{ name, meta, settings, record, want string }{
		{"delegated call", `session_meta {"id":"sample","model_provider":"openai","originator":"orca_desktop"}`, `event_msg {}`, row, "未识别"},
		{"switched to API", start, `event_msg {"type":"thread_settings_applied","thread_settings":{"model_provider_id":"openai_api"}}`, row, "OpenAI API"},
		{"session conflict", `session_meta {"id":"sample","model_provider":"openai","model_provider_id":"openai_api"}`, `turn_context {"turn_id":"a"}`, row, "未识别"},
		{"turn provider", start, `turn_context {"turn_id":"a","model_provider":"openai-api"}`, row, "未识别"},
		{"turn provider ID", start, `turn_context {"turn_id":"a","model_provider_id":"openai_api"}`, row, "未识别"},
		{"nested provider ID", start, `turn_context {"turn_id":"a","thread_settings":{"model_provider_id":"openai_api"}}`, row, "未识别"},
		{"existing subscription", `session_meta {"id":"sample","model_provider":"openai","account_scoped":true}`, `turn_context {"turn_id":"a","model_provider_id":"openai_api"}`, row, "ChatGPT 订阅"},
		{"conflicting provider", start, `event_msg {}`, `event_msg {"model_provider":"openai-api",` + body, "未识别"},
		{"conflicting provider ID", start, `event_msg {}`, `event_msg {"model_provider_id":"other",` + body, "未识别"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := codexSample(t, tc.meta, tc.settings, tc.record)
			if len(got) != 1 || got[0].Provider != tc.want {
				t.Fatalf("expected original route %s, got %+v", tc.want, got)
			}
		})
	}
}

func TestCodexLegacySubscriptionConflictScopedToTurn(t *testing.T) {
	const row = `event_msg {"type":"token_count","info":{"last_token_usage":{"input_tokens":9}},"rate_limits":` + legacyCodexLimits + `}`
	got, _ := codexSample(t,
		`session_meta {"id":"sample","model_provider":"openai","model_provider_id":"openai"}`,
		`turn_context {"turn_id":"before"}`, row,
		`turn_context {"turn_id":"conflict","model_provider_id":"openai_api"}`,
		`event_msg {"type":"task_started","turn_id":"conflict"}`, row,
		`turn_context {"turn_id":"conflict","model":"example"}`, row,
		`turn_context {"turn_id":"after","model_provider_id":"openai"}`, row,
	)
	if len(got) != 4 || got[0].Provider != "ChatGPT 订阅" || got[1].Provider != "未识别" ||
		got[2].Provider != "未识别" || got[3].Provider != "ChatGPT 订阅" {
		t.Fatal("turn conflict should block only this turn's fallback", got)
	}
}

func TestCodexLegacySubscriptionWindows(t *testing.T) {
	for _, tc := range []struct{ name, provider, old, replacement, want string }{
		{"no credits", "openai", "", "", "ChatGPT 订阅"},
		{"with credits", "openai", `"plan_type":null`, `"plan_type":"","credits":{"has_credits":false,"unlimited":false}`, "ChatGPT 订阅"},
		{"no provider", "", "", "", "未识别"},
		{"custom provider", "custom", "", "", "未识别"},
		{"explicit API", "openai-api", "", "", "OpenAI API"},
		{"other pool", "openai", `"codex"`, `"other"`, "未识别"},
		{"missing pool", "openai", `"limit_id":"codex",`, "", "未识别"},
		{"unknown plan", "openai", "null", `"unknown"`, "未识别"},
		{"missing primary", "openai", "primary", "other", "未识别"},
		{"missing secondary", "openai", "secondary", "other", "未识别"},
		{"wrong primary duration", "openai", "300", "301", "未识别"},
		{"wrong secondary duration", "openai", "10080", "1440", "未识别"},
		{"missing used", "openai", `"used_percent":0`, `"used_percent":null`, "未识别"},
		{"invalid primary used", "openai", `"used_percent":0`, `"used_percent":-1`, "未识别"},
		{"invalid secondary used", "openai", `"used_percent":100`, `"used_percent":101`, "未识别"},
		{"expired", "openai", "1767243601", "1767225601", "未识别"},
		{"missing reset", "openai", "1767830401", "null", "未识别"},
		{"late primary", "openai", "1767243601", "1767243602", "未识别"},
		{"late secondary", "openai", "1767830401", "1767830402", "未识别"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limits := strings.Replace(legacyCodexLimits, tc.old, tc.replacement, 1)
			got, _ := codexSample(t,
				`session_meta {"id":"sample","model_provider":"`+tc.provider+`"}`,
				`event_msg {"type":"token_count","info":{"last_token_usage":{"input_tokens":9}},"rate_limits":`+limits+`}`,
			)
			if len(got) != 1 || got[0].Input != 9 || got[0].Provider != tc.want {
				t.Fatalf("want one %s record, got %+v", tc.want, got)
			}
		})
	}
}

func TestCodexCachePresenceAndStableIDs(t *testing.T) {
	events, _ := codexSample(t,
		`turn_context {"turn_id":"t"}`,
		`token_usage_record {"turn_id":"t","usage":{"input_tokens":50,"cached_input_tokens":10,"cache_write_input_tokens":20,"output_tokens":8,"reasoning_output_tokens":3,"total_tokens":58}}`,
		`token_usage_record {"turn_id":"t","response_id":"b","usage":{"input_tokens":15,"cached_input_tokens":0,"output_tokens":3}}`,
		`token_usage_record {"turn_id":"t","response_id":"c","usage":{"input_tokens":32,"cache_write_input_tokens":0,"output_tokens":4}}`,
		`token_usage_record {"turn_id":"t","response_id":"d","usage":{"input_tokens":32,"cached_input_tokens":30,"cache_write_input_tokens":8}}`,
	)
	if len(events) != 4 {
		t.Fatal(events)
	}
	e := events[0]
	if e.ID != Hash("codex-native", "t", "2026-01-01 00:00:01 +0000 UTC", "{50 10 8}") ||
		e.Input != 50 || e.Cached != 10 || !e.ReadKnown || !e.WriteKnown || e.CacheWrite != 20 ||
		e.Reasoning != 3 || e.Output != 8 || e.RawTotal != 58 {
		t.Fatal(e)
	}
	if !events[1].ReadKnown || events[1].WriteKnown || events[2].ReadKnown || !events[2].WriteKnown || events[3].WriteKnown {
		t.Fatal(events)
	}
}

func TestCodexCacheSnapshots(t *testing.T) {
	events, _ := codexSample(t,
		`turn_context {"turn_id":"t"}`,
		`event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":50,"cached_input_tokens":10,"cache_write_input_tokens":15,"output_tokens":8,"total_tokens":58}}}`,
		`event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":110,"cached_input_tokens":11,"cache_write_input_tokens":20,"output_tokens":10,"total_tokens":120}}}`,
		`event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":130,"output_tokens":13}}}`,
		`event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":160,"cached_input_tokens":60,"output_tokens":17},"last_token_usage":{"input_tokens":30,"cached_input_tokens":25,"output_tokens":4}}}`,
	)
	if len(events) != 4 || events[1].ID != Hash("codex-snapshot", "t", "{110 11 10}") || events[1].Cached != 1 || events[1].CacheWrite != 5 || events[1].RawTotal != 62 ||
		events[2].ReadKnown || events[2].WriteKnown || events[2].Input != 20 ||
		!events[3].ReadKnown || events[3].Cached != 25 || events[3].WriteKnown {
		t.Fatal(events)
	}
}

func TestCodexSubagentAndArchive(t *testing.T) {
	events, _ := codexSample(t,
		`session_meta {"id":"child","account_scoped":true,"thread_source":"subagent","subagent_history_start_ordinal":4}`,
		`session_meta {"id":"parent"}`,
		`event_msg {"type":"token_count","info":{"last_token_usage":{"input_tokens":90}}}`,
		`response_item {}`,
		`event_msg {"type":"task_started","turn_attribution":{"turn_trigger":"composer"}}`,
		`token_usage_record {"thread_id":"parent","response_id":"old","usage":{"input_tokens":101}}`,
		`token_usage_record {"thread_id":"child","response_id":"current","usage":{"input_tokens":16}}`,
		`event_msg {"type":"task_complete"}`,
	)
	if len(events) != 1 || events[0].Users != 0 || events[0].Replies != 0 || events[0].Input != 16 || events[0].Provider != "ChatGPT 订阅" {
		t.Fatalf("child %+v", events)
	}
	other, _ := codexSample(t, `session_meta {"id":"copy"}`, `token_usage_record {"response_id":"current","usage":{"input_tokens":16}}`)
	if len(other) != 1 || events[0].ID != other[0].ID {
		t.Fatalf("global response ID mismatch %+v", other)
	}
}

func TestCodexCompressedHistory(t *testing.T) {
	const journal = `{"type":"session_meta","payload":{"id":"sample","model_provider":"openai-api"}}
{"type":"event_msg","payload":{"type":"task_started","turn_id":"a"}}
{"type":"turn_context","payload":{"turn_id":"a","model":"example"}}
{"timestamp":"2026-04-02T00:00:00Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":80,"cached_input_tokens":12,"output_tokens":5}}}}
{"type":"event_msg","payload":{"type":"task_complete","turn_id":"a","time_to_first_token_ms":200}}
`
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	compressed := enc.EncodeAll([]byte(journal), nil)
	home := t.TempDir()
	for _, sub := range []string{"sessions", "archived_sessions"} {
		dir := filepath.Join(home, ".codex", sub)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"sample.jsonl.zst", "unrelated.zst"} {
			if err := os.WriteFile(filepath.Join(dir, name), compressed, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	src := Codex(home)[0]
	if len(src.Files) != 2 {
		t.Fatal("only compressed rollouts should be discovered")
	}
	src = codexSource(map[string]map[string]bool{"sample": {"other": true}})
	plain := parseJournal(t, src, "sample.jsonl", strings.NewReader(journal))
	if len(plain) != 1 || plain[0].TTFTms != 200 || plain[0].Cached != 12 {
		t.Fatal("missing usage or timing")
	}
	for _, ext := range []string{".zst", ".zstd"} {
		name := "sample.jsonl" + ext
		archive := parseJournal(t, src, name, bytes.NewReader(compressed))
		if len(archive) != 1 || archive[0] != plain[0] || src.Resolver(name) != src.Resolver("sample.jsonl") {
			t.Fatal("compression must preserve usage, timing, identity and attribution")
		}
		if err := src.Parse(name, bytes.NewReader(compressed[:len(compressed)-2]), func(Event) {}, nil); err == nil {
			t.Fatal("a truncated archive must not replace the cached file")
		}
	}
}

func TestWorkJournalIdentityAndTiming(t *testing.T) {
	got, quotas := codexSample(t,
		`session_meta {"id":"sample","originator":"codex_work_desktop","model_provider":"openai"}`,
		`event_msg {"type":"task_started","turn_id":"turn"}`,
		`token_usage_record {"turn_id":"turn","thread_id":"sample","response_id":"a","usage":{"input_tokens":90,"output_tokens":10},"turn_token_usage":{"input_tokens":90,"output_tokens":10}}`,
		`event_msg {"type":"token_count","info":{"last_token_usage":{"input_tokens":90,"output_tokens":10}},"rate_limits":{"plan_type":"plus","primary":{"used_percent":15}}}`,
		`event_msg {"type":"task_complete","turn_id":"turn","time_to_first_token_ms":300,"duration_ms":1300}`,
	)
	if len(got) != 1 || got[0].Agent != "ChatGPT Work" || got[0].Session != Hash("codex", "sample") ||
		got[0].Provider != "ChatGPT 订阅" || got[0].Output != 10 || got[0].TTFTms != 300 || got[0].GenerationMS != 1000 || !got[0].Estimated || len(quotas) != 0 {
		t.Fatal("Work must not override the Codex quota or duplicate its own usage", got, quotas)
	}
}

func TestCodexWorkReadOnly(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".codex")
	dir := filepath.Join(root, "archived_sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "example.jsonl"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(root, "sessions")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "state_5.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE threads (id TEXT, originator TEXT, updated_at INTEGER, tokens_used INTEGER, model_provider TEXT, model TEXT, cwd TEXT, reasoning_effort TEXT);
	INSERT INTO threads VALUES ('sample','codex_work_desktop',120,50,'openai','example','/example','medium'),
	 ('other','Codex Desktop',120,20,'openai',NULL,NULL,NULL),('chat','chatgpt',120,20,'openai',NULL,NULL,NULL),
	 ('empty','codex_work_desktop',120,0,'openai',NULL,NULL,NULL);`)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	src := Codex(home)
	if len(src) != 2 || len(src[0].Files) != 1 || len(src[1].Files) != 1 || src[1].Files[0] != path {
		t.Fatalf("discovery %+v", src)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got []Event
	if err := src[1].Parse(path, nil, func(e Event) { got = append(got, e) }, nil); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Unsplit != 50 || got[0].Input+got[0].Output != 0 || got[0].Agent != "ChatGPT Work" || got[0].At != 120 || got[0].Provider != "ChatGPT 订阅" {
		t.Errorf("work %+v", got)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("source database changed")
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
			t.Errorf("unexpected %s file", suffix)
		}
	}

	// Model an active agent with a newer version still in its private WAL.
	writer, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.Exec("PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; UPDATE threads SET tokens_used=66 WHERE id='sample'"); err != nil {
		t.Fatal(err)
	}
	got = nil
	if err := src[1].Parse(path, nil, func(e Event) { got = append(got, e) }, nil); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Unsplit != 50 {
		t.Errorf("expected checkpointed value only, got %+v", got)
	}
}

func TestCodexIncompleteCumulativeSeries(t *testing.T) {
	const start = `event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"cached_input_tokens":50,"output_tokens":20}}}`
	const lastOnly = `event_msg {"type":"token_count","info":{"last_token_usage":{"input_tokens":10,"output_tokens":2}}}`
	const native = `token_usage_record {"turn_id":"b","response_id":"x","usage":{"input_tokens":10,"output_tokens":2}}`
	const covered = `event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":110,"output_tokens":22},"last_token_usage":{"input_tokens":10,"output_tokens":2}}}`
	const end = `event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":120,"cached_input_tokens":59,"output_tokens":24},"last_token_usage":{"input_tokens":10,"cached_input_tokens":3,"output_tokens":2}}}`
	for _, middle := range [][]string{
		{lastOnly},
		{lastOnly, `event_msg {"type":"token_count","info":null}`},
		{lastOnly, `event_msg {"type":"token_count","info":{"total_token_usage":{}}}`},
		{native, native},
		{native, start},
		{native, covered},
		{covered, native},
		{native, lastOnly},
		{lastOnly, native},
	} {
		log := []string{`turn_context {"turn_id":"a"}`, start, `turn_context {"turn_id":"b"}`}
		log = append(log, middle...)
		log = append(log, `turn_context {"turn_id":"c"}`, end)
		got, _ := codexSample(t, log...)
		if len(got) != 3 || got[0].Input != 100 || got[1].Input != 10 || got[2].Input != 10 ||
			got[2].Output != 2 || !got[2].ReadKnown || got[2].Cached != 3 ||
			got[2].ID != Hash("codex-snapshot", "c", "{120 59 24}") {
			t.Fatalf("incomplete series %v: %+v", middle, got)
		}
	}
	// A later cumulative record may have no last_token_usage to fall back to.
	got, _ := codexSample(t, start, lastOnly,
		`event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":120,"cached_input_tokens":59,"output_tokens":24}}}`)
	if len(got) != 3 || got[2].Input != 10 || got[2].Output != 2 || got[2].ReadKnown {
		t.Fatal(got)
	}
}

func TestCodexRepeatedSnapshotBreakdownChanges(t *testing.T) {
	const full = `event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":10,"cached_input_tokens":4,"output_tokens":2},"last_token_usage":{"input_tokens":10,"cached_input_tokens":4,"output_tokens":2}}}`
	const sparse = `event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":10,"output_tokens":2},"last_token_usage":{"input_tokens":10,"output_tokens":2}}}`
	for _, log := range [][]string{{full, sparse}, {sparse, full}} {
		got, _ := codexSample(t, log...)
		if len(got) != 1 || got[0].Input != 10 || got[0].Output != 2 {
			t.Fatal("a changed cache counter is not another response", got)
		}
	}
}

func TestCodexReasoningNeedsMatchingEvidence(t *testing.T) {
	got, _ := codexSample(t,
		`event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":10,"output_tokens":5}}}`,
		`event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":20,"output_tokens":10},"last_token_usage":{"input_tokens":10,"output_tokens":5,"reasoning_output_tokens":2}}}`,
		`event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":30,"output_tokens":15,"reasoning_output_tokens":4}}}`,
		`event_msg {"type":"token_count","info":{"total_token_usage":{"input_tokens":40,"output_tokens":20,"reasoning_output_tokens":7}}}`,
	)
	if len(got) != 4 || got[1].Reasoning != 2 || got[2].Reasoning != 0 || got[3].Reasoning != 3 {
		t.Fatal(got)
	}
}

func TestCodexBadOptionalMetadata(t *testing.T) {
	got, _ := codexSample(t,
		`token_usage_record {"turn_id":"a","response_id":"one","usage":{"input_tokens":12,"cached_input_tokens":4,"output_tokens":8,"cache_write_input_tokens":"unknown","reasoning_output_tokens":false,"total_tokens":20.5}}`,
		`token_usage_record {"turn_id":"a","response_id":"two","usage":{"input_tokens":7,"cached_input_tokens":99,"output_tokens":3,"cache_write_input_tokens":0,"reasoning_output_tokens":1,"total_tokens":10}}`,
	)
	if len(got) != 2 || got[0].Input != 12 || got[0].Output != 8 || got[0].Cached != 4 ||
		got[0].WriteKnown || got[0].RawTotal != 0 || got[0].Reasoning != 0 ||
		got[1].Input != 7 || got[1].ReadKnown || !got[1].WriteKnown || got[1].Reasoning != 1 || got[1].RawTotal != 10 {
		t.Fatal(got)
	}
}

func TestCodexTimingConflictingTotal(t *testing.T) {
	const start = `event_msg {"type":"task_started","turn_id":"one"}`
	const record = `token_usage_record {"turn_id":"one","usage":{"input_tokens":10,"output_tokens":20,"total_tokens":30},"turn_token_usage":{"input_tokens":10,"output_tokens":20,"total_tokens":30}}`
	const complete = `event_msg {"type":"task_complete","turn_id":"one","time_to_first_token_ms":150,"duration_ms":450,"turn_token_usage":{"input_tokens":10,"output_tokens":20,"total_tokens":30}}`
	conflict := func(line string) string {
		return strings.Replace(line, `"total_tokens":30}}`, `"total_tokens":90}}`, 1)
	}
	for _, log := range [][]string{{start, conflict(record), complete}, {start, record, conflict(complete)}} {
		got, _ := codexSample(t, log...)
		if len(got) != 1 || got[0].RawTotal != 30 || got[0].Input != 10 || got[0].Output != 20 ||
			got[0].TTFTms != 150 || got[0].GenerationMS != 0 || got[0].Estimated {
			t.Fatal(got)
		}
	}
}

func TestCodexServiceTierPricing(t *testing.T) {
	for _, tier := range []string{"flex", "batch", "ultrafast", "future"} {
		events, _ := codexSample(t,
			`session_meta {"id":"main","model_provider":"openai-api","service_tier":"priority"}`,
			`turn_context {"turn_id":"a","service_tier":"`+tier+`","fast":false}`,
			`token_usage_record {"turn_id":"a","usage":{"input_tokens":1}}`,
			`token_usage_record {"turn_id":"a","service_tier":"standard","usage":{"input_tokens":2}}`,
			`token_usage_record {"turn_id":"a","usage":{"input_tokens":3}}`,
			`event_msg {"type":"thread_settings_applied","thread_settings":{"service_tier":"priority"}}`,
			`token_usage_record {"turn_id":"b","usage":{"input_tokens":4}}`,
			`token_usage_record {"turn_id":"b","service_tier":"`+tier+`","usage":{"input_tokens":5}}`,
			`turn_context {"turn_id":"c","service_tier":"auto"}`,
			`event_msg {"type":"token_count","info":{"last_token_usage":{"input_tokens":6}}}`,
		)
		if len(events) != 6 {
			t.Fatalf("%s events %+v", tier, events)
		}
		for i, e := range events {
			if e.UnpricedTier != (i == 0 || i == 2 || i == 4) || (e.Fast != nil && *e.Fast) != (i == 3) {
				t.Fatalf("%s event %d: %+v", tier, i, e)
			}
		}
	}
}

func TestCodexUserTurnKinds(t *testing.T) {
	for _, tc := range []struct {
		source, trigger string
		want            int64
	}{
		{`"source":{"subagent":{"thread_spawn":{}}}`, "composer", 0},
		{`"thread_source":"automation"`, "composer", 0},
		{`"source":"vscode"`, "automation", 0},
		{`"source":"vscode"`, "composer", 1},
	} {
		e, _ := codexSample(t,
			`session_meta {"id":"s",`+tc.source+`}`,
			`event_msg {"type":"task_started","turn_id":"t","turn_attribution":{"turn_trigger":"`+tc.trigger+`"}}`,
			`event_msg {"type":"user_message"}`,
			`token_usage_record {"turn_id":"t","response_id":"r","usage":{"input_tokens":1}}`,
			`token_usage_record {"turn_id":"t","response_id":"s","usage":{"input_tokens":2}}`,
		)
		if tc.want == 1 {
			if len(e) != 3 || e[0].Users != 1 || e[0].Input != 0 {
				t.Fatal(tc, e)
			}
			e = e[1:]
		}
		if len(e) != 2 || e[0].Users != 0 || e[1].Users != 0 || e[0].Input+e[1].Input != 3 {
			t.Fatal(tc, e)
		}
	}
}

func TestCodexQuestionBeforeMeter(t *testing.T) {
	const header = `{"type":"session_meta","payload":{"id":"session","model_provider":"openai-api"}}
{"timestamp":"2026-06-01T00:59:59Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t","turn_attribution":{"turn_trigger":"composer"}}}
`
	const meter = `{"timestamp":"2026-06-01T02:00:00Z","type":"token_usage_record","payload":{"turn_id":"t","response_id":"answer","model":"a","usage":{"input_tokens":12}}}
`
	parse := func(body string) []Event {
		var got []Event
		if err := parseCodex("example.jsonl", strings.NewReader(body), func(e Event) { got = append(got, e) }, nil, nil); err != nil {
			t.Fatal(err)
		}
		return got
	}
	pending, complete := parse(header), parse(header+meter)
	if len(pending) != 1 || len(complete) != 2 || pending[0].ID != complete[0].ID || pending[0].At != complete[0].At ||
		complete[0].Users != 1 || complete[0].Input != 0 || complete[0].Model != "a" || complete[0].Provider != "OpenAI API" ||
		complete[1].Input != 12 || complete[1].Users != 0 {
		t.Fatal(pending, complete)
	}
}

func TestCodexForkIgnoresParentPrompt(t *testing.T) {
	got, _ := codexSample(t,
		`session_meta {"id":"child","forked_from_id":"parent"}`,
		`event_msg {"type":"task_started","turn_id":"old","turn_attribution":{"turn_trigger":"composer"}}`,
		`token_usage_record {"thread_id":"parent","turn_id":"old","response_id":"historical","usage":{"input_tokens":4}}`,
		`event_msg {"type":"task_started","turn_id":"new","turn_attribution":{"turn_trigger":"composer"}}`,
		`token_usage_record {"thread_id":"child","turn_id":"new","response_id":"current","usage":{"input_tokens":3}}`,
	)
	if len(got) != 2 || got[0].ID != Hash("codex-prompt", "new") || got[0].Users != 1 || got[1].Input != 3 || got[1].Users != 0 {
		t.Fatal(got)
	}
}

func TestT3CodeOrigin(t *testing.T) {
	const record = `token_usage_record {"turn_id":"first","response_id":"same","usage":{"input_tokens":11,"output_tokens":5}}`
	direct, _ := codexSample(t, `session_meta {"id":"main","model_provider":"openai-api"}`, record)
	t3, _ := codexSample(t, `session_meta {"id":"main","originator":"T3 Code","source":"vscode","model_provider":"openai-api"}`, record)
	if len(direct) != 1 || len(t3) != 1 || t3[0].Caller != "T3 Code" || t3[0].Agent != "Codex" {
		t.Fatal(t3)
	}
	t3[0].Caller = ""
	if direct[0] != t3[0] {
		t.Fatal("launch metadata changed metering")
	}
	home := t.TempDir()
	root := filepath.Join(home, ".codex")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	const id = "11111111-2222-3333-4444-555555555555"
	db, err := sql.Open("sqlite", filepath.Join(root, "state_5.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE TABLE threads(id TEXT,originator TEXT);INSERT INTO threads VALUES(?,'T3 Code')", id); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	src := Codex(home)[0]
	if src.Resolver(id+".jsonl.zst") == "" || src.Resolver("rollout-"+id+"_rollover.jsonl.zst") == "" || src.Resolver("other.jsonl") != "" {
		t.Fatal("only targeted journals should replay")
	}
}
