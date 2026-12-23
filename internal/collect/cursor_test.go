package collect

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readCursor(t *testing.T, csv string) ([]Event, error) {
	t.Helper()
	var events []Event
	err := ParseCursorCSV("unused", strings.NewReader(csv), func(e Event) { events = append(events, e) }, nil)
	return events, err
}

func TestCursorCSVUsage(t *testing.T) {
	data := "\ufeff\"Date\",Model, Input Tokens,Cache Read,Output Tokens,Total Tokens,Ignored\r\n" +
		"2026-01-01T01:30:00.010+08:00,Auto,\"1,500\",400,20,1520,private\r\n" +
		"2025-12-31T17:30:01Z,Auto,200,60,20,280,private\r\n" +
		"2025-12-31T17:30:02Z,Auto,,,,19,private\r\n" +
		"2025-12-31T17:30:03Z,Auto,0,0,0,0,private\r\n"
	got, err := readCursor(t, data)
	if err != nil || len(got) != 3 {
		t.Fatal(err, len(got))
	}
	if got[0].At != time.Date(2025, 12, 31, 17, 30, 0, 0, time.UTC).Unix() || got[0].Input != 1500 || got[0].Cached != 400 || got[0].Output != 20 ||
		got[1].Input != 260 || got[1].Cached != 60 || got[2].Unsplit != 19 || got[2].Input != 0 {
		t.Fatalf("bad accounting %+v", got)
	}
	for _, e := range got {
		if e.Agent != "Cursor" || e.Provider != "未识别" || e.Model != "Auto" || e.Dir != "" || e.ID == "" || e.Session != "" {
			t.Fatalf("bad dimensions %+v", e)
		}
	}
}

func TestCursorCSVSplitInput(t *testing.T) {
	data := "Date,Model,Input (w/ Cache Write),Input (w/o Cache Write),Cache Read,Output Tokens,Total Tokens\n" +
		"2026-01-02T00:00:00Z,m,5,12,100,20,137\n" +
		"2026-01-02T00:00:01Z,m,17,12,100,20,137\n"
	got, err := readCursor(t, data)
	if err != nil || len(got) != 2 {
		t.Fatal(err, len(got))
	}
	for _, e := range got {
		if e.Input != 117 || e.Output != 20 || e.Cached != 100 || e.CacheWrite != 5 || !e.ReadKnown ||
			!e.WriteKnown || e.RawTotal != 137 || !e.PlainKnown || e.PlainInput != 12 {
			t.Fatalf("bad buckets %+v", e)
		}
	}
	got, err = readCursor(t, "Timestamp,Model,Input Tokens,Output Tokens,Cache Read Tokens\n2026-01-02T00:00:00Z,m,20,10,8\n")
	if err != nil || len(got) != 1 || got[0].Input != 20 || got[0].Cached != 8 ||
		!got[0].ReadKnown || got[0].WriteKnown || got[0].PlainKnown || got[0].RawTotal != 0 {
		t.Fatal(err, got)
	}
}

func TestCursorSparseSplitInput(t *testing.T) {
	const data = "Date,Model,Input (w/ Cache Write),Input (w/o Cache Write),Cache Read,Output Tokens,Total Tokens\n" +
		"2026-01-02T00:00:00Z,m,5,,100,20,125\n" +
		"2026-01-02T00:00:01Z,m,,5,100,20,125\n"
	events, err := readCursor(t, data)
	if err != nil || len(events) != 2 || !events[0].WriteKnown || events[0].CacheWrite != 5 || events[0].PlainKnown ||
		events[1].WriteKnown || events[1].PlainInput != 5 || !events[1].PlainKnown {
		t.Fatal("missing input field masked a separate known bucket", err, events)
	}
}

func TestCursorCachePresence(t *testing.T) {
	const head = "Date,Model,Input Tokens,Cache Read,Cache Write Tokens,Output Tokens,Total Tokens\n"
	const start = "2026-01-02T00:00:00Z,m,"
	for _, tc := range []struct {
		tokens                string
		cached, write         int64
		readKnown, writeKnown bool
	}{
		{"100,,,7,107", 0, 0, false, false},
		{"100,0,0,7,107", 0, 0, true, true},
		{"100,20,,7,107", 20, 0, true, false},
		{"100,,15,7,107", 0, 15, false, true},
		{"100,20,15,7,107", 20, 15, true, true},
		{"80,20,15,7,107", 20, 15, true, true},
		{"65,20,15,7,107", 20, 15, true, true},
	} {
		events, err := readCursor(t, head+start+tc.tokens+"\n")
		if err != nil || len(events) != 1 {
			t.Fatal(err, events)
		}
		e := events[0]
		if e.Input != 100 || e.Output != 7 || e.RawTotal != 107 || e.Cached != tc.cached || e.CacheWrite != tc.write ||
			e.ReadKnown != tc.readKnown || e.WriteKnown != tc.writeKnown || e.PlainKnown {
			t.Fatal("invalid cache coverage", e)
		}
	}
	if _, err := readCursor(t, head+start+"100,90,11,7,107\n"); err == nil {
		t.Fatal("cache write and read exceed inclusive input")
	}
}

func TestCursorLegacyZeroRead(t *testing.T) {
	const header = "Date,Model,Input Tokens,Cache Read,Output Tokens,Total Tokens,Request ID,Usage Type,Product\n"
	const prefix = "2026-01-02T00:00:00Z,m,70,"
	events, err := readCursor(t, header+prefix+"0,7,77,"+strings.Repeat("a", 64)+",demo,cursor\n"+
		prefix+"60,7,77,"+strings.Repeat("b", 64)+",demo,cursor\n"+
		prefix+"0,7,77,regular-request,demo,cursor\n")
	if err != nil || len(events) != 3 || events[0].ReadKnown || !events[1].ReadKnown ||
		events[1].Cached != 60 || !events[2].ReadKnown || events[0].WriteKnown {
		t.Fatal("legacy zeros must not turn into verified cache misses", err, events)
	}
}

func TestCursorCSVOverlap(t *testing.T) {
	head := "Date,Model,Total Tokens,Request ID\n"
	line := "2026-01-01T00:00:00.002Z,m,5,\n"
	other := "2026-01-01T00:00:00.007Z,m,5,\n"
	id := "2026-01-01T00:00:00.002Z,m,5,private-id\n"
	a, err := readCursor(t, head+line+line+other+id+id)
	if err != nil || len(a) != 4 {
		t.Fatal(err, len(a))
	}
	b, err := readCursor(t, head+id+other+strings.ReplaceAll(line, "00:00:00.002Z", "08:00:00.002+08:00")+line)
	if err != nil || len(b) != 4 {
		t.Fatal(err, len(b))
	}
	seen := map[string]bool{}
	for _, e := range a {
		if seen[e.ID] || strings.Contains(e.ID, "private-id") {
			t.Fatal("merged simultaneous requests or retained raw IDs")
		}
		seen[e.ID] = true
	}
	for _, e := range b {
		if !seen[e.ID] {
			t.Fatal("unstable identity")
		}
	}
}

func TestCursorCSVRejectsInvalid(t *testing.T) {
	const head = "Date,Model,Total Tokens\n"
	const good = "2026-01-01T00:00:00Z,m,5\n"
	for _, csv := range []string{
		"", "Timestamp,Model,Cost\n", "Timestamp,Date,Model,Total Tokens\n", head, head + "2026-01-01T00:00:00Z,m,0\n",
		head + good + "bad-date,private,5\n", head + good + "2026-01-01T00:00:00Z,private,-1\n",
		head + good + "2026-01-01T00:00:00Z,,1\n", head + good + "2026-01-01T00:00:00Z,m,\"1,2\"\n",
		head + good + "2026-01-01T00:00:00Z,m,2,extra\n", head + good + "2026-01-01T00:00:00Z,m,\n",
		"Date,Model,Input Tokens,Output Tokens,Cache Read,Total Tokens\n2026-01-01T00:00:00Z,m,5,4,2,10\n",
		"Date,Model,Total Tokens,Request ID\n2026-01-01T00:00:00Z,m,2,private\n2026-01-01T00:00:00Z,m,3,private\n",
	} {
		got, err := readCursor(t, csv)
		if err == nil || len(got) != 0 || strings.Contains(err.Error(), "private") {
			t.Fatalf("partial import or unsafe error %v %d", err, len(got))
		}
	}
}

func TestCursorImportDiscovery(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "imports", "cursor")
	if len(CursorImports(dir)[0].Files) > 0 {
		t.Fatal("unexpected files")
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatal("created folder")
	}
	if err := os.MkdirAll(filepath.Join(root, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Usage.CSV", "not.txt", ".hidden.csv", "nested/ignore.csv"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("Usage.CSV", filepath.Join(root, "alias.csv")); err != nil {
		t.Fatal(err)
	}
	got := CursorImports(dir)
	if len(got) != 1 || got[0].Agent != "Cursor" || len(got[0].Files) != 1 || filepath.Base(got[0].Files[0]) != "Usage.CSV" {
		t.Fatal("unexpected files")
	}
}
