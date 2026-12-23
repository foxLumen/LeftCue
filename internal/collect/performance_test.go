package collect

import (
	"strings"
	"testing"
)

func TestCodexPerformance(t *testing.T) {
	const start = `event_msg {"type":"task_started","turn_id":"one"}`
	const native = `token_usage_record {"turn_id":"one","response_id":"one","usage":{"input_tokens":10,"output_tokens":20},"turn_token_usage":{"input_tokens":10,"output_tokens":20}}`
	const done = `event_msg {"type":"task_complete","turn_id":"one","time_to_first_token_ms":350,"duration_ms":1350}`
	events, _ := codexSample(t, start, native, native, done, done)
	if len(events) != 1 || events[0].TTFTms != 350 || events[0].GenerationMS != 1000 || !events[0].Estimated {
		t.Fatal("single request estimate", events)
	}
	for _, rows := range [][]string{
		{start, native, `response_item {"type":"function_call_output"}`, done},
		{start, native, `event_msg {"type":"exec_command_begin"}`, done},
		{start, native, `token_usage_record {"turn_id":"one","response_id":"two","usage":{"output_tokens":7}}`, done},
		{start, `token_usage_record {"turn_id":"one","usage":{"output_tokens":10},"turn_token_usage":{"output_tokens":12}}`, done},
		{start, native, `event_msg {"type":"task_complete","turn_id":"one","duration_ms":1350,"time_to_first_token_ms":350,"turn_token_usage":{"output_tokens":55}}`},
		{start, `token_usage_record {"turn_id":"one","usage":{"output_tokens":10}}`, done},
		{start, `event_msg {"type":"token_count","info":{"last_token_usage":{"output_tokens":7}}}`, done},
	} {
		events, _ := codexSample(t, rows...)
		if len(events) == 0 || events[0].TTFTms != 350 {
			t.Fatal("missing first delay", events)
		}
		for i, e := range events {
			if i > 0 && e.TTFTms != 0 || e.GenerationMS != 0 || e.Estimated {
				t.Fatal("turn timing duplicated or unsafe", events)
			}
		}
	}
	events, _ = codexSample(t, start, native, `event_msg {"type":"task_complete","turn_id":"other","time_to_first_token_ms":8}`)
	if len(events) != 1 || events[0].TTFTms != 0 || events[0].GenerationMS != 0 {
		t.Fatal("unrelated completion", events)
	}
}

func TestPiPerformance(t *testing.T) {
	const rows = `
{"type":"message","timestamp":"2026-06-01T00:00:00Z","id":"1","message":{"role":"assistant","durationMs":300,"usage":{"output":10}}}
{"type":"message","timestamp":"2026-06-01T00:00:01Z","id":"2","message":{"role":"toolResult","durationMs":99999}}
{"type":"message","timestamp":"2026-06-01T00:00:02Z","id":"3","message":{"role":"assistant","durationMs":"unknown","usage":{"output":12}}}
{"type":"message","timestamp":"2026-06-01T00:00:03Z","id":"4","message":{"role":"assistant","generationMs":400,"durationMs":800,"usage":{"output":7}}}
{"type":"message","timestamp":"2026-06-01T00:00:04Z","id":"5","message":{"role":"assistant","provider":"cursor-agent","duration":900,"ttft":700,"usage":{"output":5}}}
{"type":"message","timestamp":"2026-06-01T00:00:05Z","id":"6","message":{"role":"assistant","provider":"cursor-agent","duration":900,"ttft":910,"usage":{"output":5}}}
{"type":"message","timestamp":"2026-06-01T00:00:06Z","id":"7","message":{"role":"assistant","durationMs":300,"usage":{"input":10}}}`
	got := parseJournal(t, Pi(t.TempDir())[0], "sample", strings.NewReader(rows))
	if len(got) != 6 || got[0].GenerationMS != 300 || !got[0].Estimated || got[1].GenerationMS != 0 || got[1].Output != 12 ||
		got[2].GenerationMS != 400 || got[2].Estimated || got[3].TTFTms != 700 || got[3].GenerationMS != 200 || !got[3].Estimated ||
		got[4].TTFTms != 0 || got[4].GenerationMS != 0 || got[5].GenerationMS != 0 {
		t.Fatal("incorrect assistant timing", got)
	}
}
