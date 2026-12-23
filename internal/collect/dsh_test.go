package collect

import (
	"bytes"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestHarnessCompressedJournal(t *testing.T) {
	records := `{"type":"session","id":"raw-session","cwd":"/work"}
{"type":"user/message","time":1700000000000,"data":{"source":{"kind":"runtime-context"}}}
{"type":"user/message","time":1700000001000,"data":{"source":{"kind":"user"},"id":"u1"}}
{"type":"request/header","data":{"header":{"config":{"provider":"deepseek-account","model":"example","reasoningEffort":"high"},"adapterDefaults":{"reasoningEffort":true}},"reason":"initial"}}
{"type":"assistant/message","time":1700000002000,"data":{"turn":1,"message":{"id":"a1","content":[{"type":"tool-call"}]},"usage":{"inputTokens":4,"outputTokens":2,"cacheReadTokens":40,"cacheWriteTokens":4,"totalTokens":50}}}
{"type":"assistant/message","time":1700000003000,"data":{"turn":1,"message":{"id":"a2","content":[{"type":"text","text":"test"}]},"usage":{"totalTokens":12}}}
{"type":"turn/end","data":{"turn":1,"reason":{"kind":"completed"}}}
{"type":"model/selection","data":{"provider":"deepseek-official","model":"example-2"}}
{"type":"assistant/message","time":1700000004000,"data":{"turn":2,"message":{"id":"a3","content":[{"type":"text","text":"test"}]},"usage":{"inputTokens":4,"outputTokens":6}}}
{"type":"turn/end","data":{"turn":2,"reason":{"kind":"cancelled"}}}
`
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	got := parseJournal(t, DSH(t.TempDir())[0], "session.jsonl.zstd", bytes.NewReader(enc.EncodeAll([]byte(records), nil)))
	if len(got) != 4 || got[0].Users != 1 || got[0].At != 1700000001 || got[0].Provider != "DeepSeek 账号" || got[0].Effort != "high" {
		t.Fatalf("bad user or route %+v", got)
	}
	if got[1].Input != 48 || got[1].Cached != 40 || got[1].Output != 2 || got[1].Replies != 0 || got[2].Unsplit != 12 || got[2].Replies != 1 {
		t.Fatalf("bad usage or completion %+v", got)
	}
	if !got[1].PlainKnown || got[1].PlainInput != 4 || got[2].PlainKnown ||
		!got[1].ReadKnown || !got[1].WriteKnown || got[1].CacheWrite != 4 || got[1].RawTotal != 50 ||
		got[2].RawTotal != 12 || got[2].ReadKnown || got[2].WriteKnown || got[3].ReadKnown || got[3].WriteKnown {
		t.Fatalf("bad cache availability or raw total %+v", got)
	}
	if got[3].Provider != "DeepSeek API" || got[3].Effort != "" || got[3].Model != "example-2" || got[3].Replies != 0 {
		t.Fatalf("bad model switch or cancelled turn %+v", got[3])
	}
}

func TestHarnessExplicitZeroCache(t *testing.T) {
	const records = `{"type":"assistant/message","time":1700000001000,"data":{"message":{"id":"a"},"usage":{"inputTokens":8,"outputTokens":2,"cacheReadTokens":0,"cacheWriteTokens":null}}}
{"type":"assistant/message","time":1700000002000,"data":{"message":{"id":"b"},"usage":{"inputTokens":9,"outputTokens":3,"cacheWriteTokens":0}}}`
	got := parseJournal(t, DSH(t.TempDir())[0], "session.jsonl", bytes.NewBufferString(records))
	if len(got) != 2 || !got[0].ReadKnown || got[0].WriteKnown || got[1].ReadKnown || !got[1].WriteKnown ||
		got[0].Cached != 0 || got[1].CacheWrite != 0 || got[1].RawTotal != 0 {
		t.Fatalf("explicit zero must be distinct from missing counters %+v", got)
	}
}

func TestHarnessReasoningFromRequestHeader(t *testing.T) {
	records := `{"type":"request/header","data":{"header":{"config":{"provider":"deepseek-account","model":"same","reasoningEffort":"high"}},"reason":"initial"}}
{"type":"assistant/message","time":1700000001000,"data":{"message":{"id":"one"},"usage":{"inputTokens":2,"outputTokens":1}}}
{"type":"request/header","data":{"header":{"config":{"provider":"deepseek-account","model":"same","reasoningEffort":"low"}},"reason":"update"}}
{"type":"assistant/message","time":1700000002000,"data":{"message":{"id":"two"},"usage":{"inputTokens":4,"outputTokens":2}}}
{"type":"request/header","data":{"header":{"config":{"provider":"deepseek-account","model":"same"},"adapterDefaults":{"reasoningEffort":true}},"reason":"update"}}
{"type":"assistant/message","time":1700000003000,"data":{"message":{"id":"three"},"usage":{"inputTokens":8,"outputTokens":4}}}`
	got := parseJournal(t, DSH(t.TempDir())[0], "session.jsonl", bytes.NewBufferString(records))
	if len(got) != 3 {
		t.Fatalf("expected three messages, got %d", len(got))
	}
	for i, effort := range []string{"high", "low", ""} {
		if got[i].Effort != effort || got[i].Provider != "DeepSeek 账号" || got[i].Fast != nil || got[i].Output != int64(1<<i) {
			t.Fatalf("bad header attribution: %+v", got[i])
		}
	}
}
