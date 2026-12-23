package collect

import "testing"

func TestCursorPiUsage(t *testing.T) {
	for _, tc := range []struct {
		name                                           string
		input, output, read, write, total              int64
		wantInput, wantCached, wantOutput, wantUnsplit int64
	}{
		{"cache included", 42, 8, 20, 0, 50, 42, 20, 8, 0},
		{"split cache", 42, 8, 20, 4, 74, 66, 20, 8, 0},
		{"no total", 42, 8, 20, 0, 0, 42, 20, 8, 0},
		{"total only", 0, 0, 0, 0, 61, 0, 0, 0, 61},
		{"inconsistent", 42, 8, 20, 3, 52, 0, 0, 0, 52},
		{"no usage", 0, 0, 0, 0, 0, 0, 0, 0, 0},
		{"invalid", -1, 2, 0, 0, 1, 0, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var entry piEntry
			u := &entry.Message.Usage
			u.Input, u.Output, u.CacheRead, u.CacheWrite, u.TotalTokens = tc.input, tc.output, tc.read, tc.write, tc.total
			u.ReadKnown, u.WriteKnown, u.InputKnown = true, true, true
			e := Event{ID: "pi-id", Session: "pi-session", Model: "model", Agent: "Pi"}
			ok := cursorPiUsage(&e, entry)
			if ok != (tc.wantInput+tc.wantOutput+tc.wantUnsplit > 0) || e.Input != tc.wantInput || e.Cached != tc.wantCached || e.Output != tc.wantOutput || e.Unsplit != tc.wantUnsplit {
				t.Fatalf("incorrect accounting: %v %+v", ok, e)
			}
			if ok && (e.Agent != "Pi" || e.Bridge != "cursor-agent" || e.Provider != "未识别" || e.ID != "pi-id" || e.Session != "pi-session" || e.Model != "model") {
				t.Fatalf("incorrect dimensions: %+v", e)
			}
			if ok && (e.RawTotal != tc.total || e.ReadKnown != (e.Unsplit == 0) || e.WriteKnown != (e.Unsplit == 0)) {
				t.Fatalf("incorrect raw total or coverage: %+v", e)
			}
			if e.PlainKnown != (tc.name == "split cache") || (e.PlainKnown && e.PlainInput != tc.input) {
				t.Fatalf("incorrect plain input: %+v", e)
			}
		})
	}
}

func TestCursorPiBreakdowns(t *testing.T) {
	var entry piEntry
	u := &entry.Message.Usage
	u.Input, u.InputKnown, u.Output, u.Reasoning, u.TotalTokens = 60, true, 10, 6, 70
	u.CacheWrite, u.WriteKnown = 25, true
	var e Event
	if !cursorPiUsage(&e, entry) || e.Input != 60 || e.Output != 10 || e.Reasoning != 6 || e.RawTotal != 70 ||
		e.ReadKnown || e.CacheWrite != 25 || !e.WriteKnown || e.PlainKnown {
		t.Fatal("write was added twice or missing read was normalized to zero", e)
	}
	e = Event{}
	u.ReadKnown, u.Reasoning = true, 12
	if !cursorPiUsage(&e, entry) || !e.ReadKnown || e.Cached != 0 || e.Reasoning != 0 {
		t.Fatal("explicit zero read or inconsistent reasoning", e)
	}
	e = Event{}
	u.CacheRead = 40
	if !cursorPiUsage(&e, entry) || e.Unsplit != 70 || e.ReadKnown || e.WriteKnown {
		t.Fatal("inconsistent cache breakdown should retain only total", e)
	}
}
