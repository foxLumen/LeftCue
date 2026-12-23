package collect

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"io"
	"strings"
	"testing"
	"time"
)

func grokFixture(t *testing.T, rows ...[]string) string {
	t.Helper()
	var b strings.Builder
	b.WriteString("\xef\xbb\xbf")
	w := csv.NewWriter(&b)
	w.UseCRLF = true
	if err := w.Write([]string{"User Email", "Event Time", "Product", "Usage", "Billing Item ID", "Model"}); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteAll(rows); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestGrokProductsAndIdentity(t *testing.T) {
	const ts = "2025-09-02T01:38:46.250+08:00"
	const metrics = `{"prompt-text-tokens":"10","cache-write-text-tokens":"3","cached-prompt-text-tokens":"12","completion-text-tokens":"8"}`
	s := grokFixture(t,
		[]string{"private", ts, "cursor", metrics, "item-a", "grok-4.6"},
		[]string{"private", ts, "grok-bot", `{"completion-text-tokens":5,"prompt-text-tokens":7}`, "item-b", "grok-4.7"},
		[]string{"private", ts, "cursor", `{"prompt-text-tokens":"0"}`, "item-c", "example"},
		[]string{"private", ts, "unrelated", metrics, "item-d", "example"},
		[]string{"private", ts, "cursor", metrics, "item-e", "grok-4.6"},
	)
	var got []Event
	if err := ParseGrokCSV(strings.NewReader(s), func(e Event) { got = append(got, e) }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatal(len(got))
	}
	wantTime := time.Date(2025, 9, 1, 17, 38, 46, 0, time.UTC).Unix()
	digest := sha256.Sum256([]byte("grok-usage:item-a"))
	legacy := Hash("cursor-request", hex.EncodeToString(digest[:]))
	if got[0] != (Event{ID: legacy, Agent: "Cursor", Provider: "未识别", At: wantTime, Model: "grok-4.6", Input: 25, Cached: 12, Output: 8, CacheWrite: 3, ReadKnown: true, WriteKnown: true, PlainInput: 10, PlainKnown: true}) {
		t.Fatal("inconsistent with earlier Cursor import")
	}
	if got[1].Agent != "Grok Bot" || got[1].Provider != "未识别" || got[1].At != wantTime || got[1].Input != 7 || got[1].Output != 5 || got[1].Cached != 0 || got[1].ReadKnown || got[1].WriteKnown {
		t.Fatal("Grok Bot misattributed")
	}
	if got[0].ID == got[2].ID {
		t.Fatal("merged two distinct billing events at the same time")
	}
}

func TestGrokSparseBillingMeters(t *testing.T) {
	for _, tc := range []struct {
		usage                 string
		input, cached, write  int64
		readKnown, writeKnown bool
	}{
		{`{"prompt-text-tokens":8,"requests":"1"}`, 8, 0, 0, false, false},
		{`{"prompt-text-tokens":"8","cached-prompt-text-tokens":"0"}`, 8, 0, 0, true, false},
		{`{"prompt-text-tokens":8,"cache-write-text-tokens":0}`, 8, 0, 0, false, true},
		{`{"cached-prompt-text-tokens":5,"cache-write-text-tokens":"4"}`, 9, 5, 4, true, true},
		{`{"prompt-text-tokens":"0","cached-prompt-text-tokens":5}`, 5, 5, 0, true, false},
		{`{"prompt-text-tokens":"8","cached-prompt-text-tokens":"0","cache-write-text-tokens":"0"}`, 8, 0, 0, true, true},
	} {
		var e Event
		if !grokTokens(tc.usage, &e) || e.Input != tc.input || e.Cached != tc.cached || e.CacheWrite != tc.write ||
			e.ReadKnown != tc.readKnown || e.WriteKnown != tc.writeKnown || e.RawTotal != 0 || e.ToolInput != 0 {
			t.Fatalf("bad sparse usage projection %+v", e)
		}
		if e.PlainKnown != strings.Contains(tc.usage, `"prompt-text-tokens"`) || e.PlainInput != tc.input-tc.cached-tc.write {
			t.Fatal("plain input was omitted or invented", e)
		}
	}
}

func TestGrokRejectsInvalid(t *testing.T) {
	const ts = "2025-01-01T00:00:00Z"
	const metrics = `{"prompt-text-tokens":"10"}`
	fixture := func(at, usage, item, model string) string {
		return grokFixture(t, []string{"private", at, "cursor", usage, item, model})
	}
	for name, s := range map[string]string{
		"empty":            "",
		"missing column":   "Date,Model,Usage\n",
		"duplicate column": "Billing Item ID,Event Time,Product,Usage,Model,MODEL\n",
		"column count":     "Billing Item ID,Event Time,Product,Usage,Model\nbad,private\n",
		"too many columns": strings.Repeat("ignored,", maxGrokColumns) + "Model\n",
		"too long":         fixture(ts, metrics, "private", strings.Repeat("x", maxGrokRecordBytes)),
		"invalid time":     fixture("private", metrics, "id", "example"),
		"missing item":     fixture(ts, metrics, "", "example"),
		"invalid model":    fixture(ts, metrics, "private", "private@email.invalid"),
		"invalid usage":    fixture(ts, `{"prompt-text-tokens":-1}`, "private", "example"),
		"invalid decimal":  fixture(ts, `{"prompt-text-tokens":"2.5"}`, "private", "example"),
		"unknown tokens":   fixture(ts, `{"prompt-text-tokens":"10","private-tokens":"3"}`, "private", "example"),
		"empty usage":      fixture(ts, "{}", "private", "example"),
		"invalid JSON":     fixture(ts, "private", "id", "example"),
		"zero usage":       fixture(ts, `{"completion-text-tokens":0}`, "private", "example"),
	} {
		t.Run(name, func(t *testing.T) {
			err := ParseGrokCSV(strings.NewReader(s), func(Event) { t.Fatal("unexpected event") })
			if err == nil || strings.Contains(err.Error(), "private") {
				t.Fatal("missing or unsafe error")
			}
		})
	}
}

func TestGrokStreamLimits(t *testing.T) {
	const head = "Billing Item ID,Event Time,Product,Usage,Model\n"
	for _, tc := range []struct {
		row      string
		n        int
		expected string
	}{
		{"x,x,other,x,x\n", maxGrokRows + 1, "250,000"},
		{"x,x,other,x," + strings.Repeat("x", 1024) + "\n", MaxGrokBytes / 1024, "64 MiB"},
	} {
		// Reuse a fixed block to exercise the file limit without allocating the full export.
		block := strings.Repeat(tc.row, 1000)
		readers := []io.Reader{strings.NewReader(head)}
		for i := 0; i < tc.n; i += 1000 {
			readers = append(readers, strings.NewReader(block))
		}
		err := ParseGrokCSV(io.MultiReader(readers...), func(Event) { t.Fatal("unexpected event") })
		if err == nil || !strings.Contains(err.Error(), tc.expected) {
			t.Fatal(err)
		}
	}
}

func TestGrokWindowReadsTimeBeforeUsage(t *testing.T) {
	const recent = "2026-03-31T16:00:00Z"
	const old = "2026-03-31T15:59:59Z"
	threshold, _ := time.Parse(time.RFC3339, recent)
	older := []string{"private", old, "cursor", "NOT_JSON", "", "bad model"}
	current := []string{"private", recent, "cursor", `{"prompt-text-tokens":"8"}`, "a", "sample"}
	for i, rows := range [][][]string{{older}, {older, current}} {
		var got []Event
		err := ParseGrokWindow(strings.NewReader(grokFixture(t, rows...)), func(at int64) bool { return at >= threshold.Unix() }, func(e Event) { got = append(got, e) })
		if err != nil || len(got) != i {
			t.Fatal(err, len(got))
		}
		if err := ParseGrokCSV(strings.NewReader(grokFixture(t, rows...)), func(Event) {}); err == nil {
			t.Fatal("expected malformed usage only when date included")
		}
	}
}
