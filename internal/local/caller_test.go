package local

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"leftcue/internal/collect"
)

func TestEphemeralNativePrecedence(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	at := historyStart().Unix() + 3600
	put := func(file string, events ...collect.Event) {
		t.Helper()
		tx, n, err := s.beginUsage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err = insertEvents(ctx, tx, file, events); err != nil {
			t.Fatal(err)
		}
		if err = commitUsage(ctx, tx, n); err != nil {
			t.Fatal(err)
		}
	}
	e := collect.Event{ID: "receipt", At: at + 5, InvocationStart: at - 100, Agent: "Codex", SourceAgent: "Codex CLI", Caller: "Antigravity", Session: "child", Provider: "未识别", Model: "m", Unsplit: 30}
	check := func(total, unsplit, questions, calls int64) {
		t.Helper()
		rows, err := queryRows(ctx, s.reader)
		if err != nil {
			t.Fatal(err)
		}
		checkHours(t, s, rows)
		var tokens, partial, q, n int64
		for _, r := range rows {
			if r.Unsplit > 0 && (r.Input != 0 || r.Output != 0 || r.PricedCNY != 0 || r.PricedUSD != 0 || r.Provider != "未识别") {
				t.Fatal(r)
			}
			tokens += r.Total
			partial += r.Unsplit
			q += r.Questions
			n += r.Calls
		}
		if tokens != total || partial != unsplit || q != questions || n != calls {
			t.Fatal(tokens, partial, q, n)
		}
	}
	put("a", e)
	check(30, 30, 0, 1)
	put("b", e)
	put("a", e)
	check(30, 30, 0, 1)
	// An independent later turn in the same session is not a replacement.
	native := collect.Event{ID: "later", Agent: "Codex", Session: e.Session, At: at + 500, Provider: "OpenAI API", Input: 100, Cached: 80, Output: 10, Users: 1}
	put("later", native)
	check(140, 30, 1, 2)
	native.At = at - 10
	native.ID = "native"
	put("native", native)
	s.scanFiles(ctx, nil, nil)
	check(220, 0, 1, 2)
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM events WHERE id='native' AND provider='OpenAI API' AND caller='Antigravity' AND source_agent='Codex CLI'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, err := s.db.Exec("DELETE FROM events WHERE file='native'"); err != nil {
		t.Fatal(err)
	}
	check(140, 30, 1, 2)
}

func TestCallerLinksBounded(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	at := historyStart().Unix()
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i, id := range []string{"before", "first", "second", "after", "explicit", "unrelated", "conflict"} {
		e := collect.Event{ID: id, Agent: "Codex", Provider: "OpenAI API", Session: "child", At: at + int64(i), Input: 40, Users: 1}
		if id == "explicit" {
			e.At = at + 1
			e.Caller = "Orca"
		}
		if id == "unrelated" || id == "conflict" {
			e.At = at + 1
			e.Session = id
		}
		if err := insertEvents(ctx, tx, "log", []collect.Event{e}); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	link := collect.CallerLink{Agent: "Codex", SourceAgent: "Codex CLI", Caller: "Codex", Session: "child", StartedAt: at + 1, EndedAt: at + 2}
	a, b := link, link
	a.Session = "conflict"
	b.Session = "conflict"
	b.Caller = "ChatGPT Work"
	sources := []collect.Source{{Agent: "Codex", CallerLinks: []collect.CallerLink{link, link, a, b}}}
	var rev int
	for i := 0; i < 2; i++ {
		s.scanFiles(ctx, sources, nil)
		var n, next int
		if err = s.db.QueryRow(`SELECT count(*),(SELECT revision FROM usage_revision) FROM events WHERE provider='OpenAI API' AND (
   (id IN ('first','second') AND caller='Codex' AND source_agent='Codex CLI')
   OR (id='explicit' AND caller='Orca')
   OR (id IN ('before','after','unrelated','conflict') AND caller='' AND source_agent=''))`).Scan(&n, &next); err != nil || n != 7 || i == 1 && next != rev {
			t.Fatal(n, next, rev, err)
		}
		rev = next
		rows, err := s.Rows(ctx)
		if err != nil || len(rows) != 1 || rows[0].Total != 280 || rows[0].Questions != 5 {
			t.Fatal(rows, err)
		}
	}
}

func TestPiReceiptNativePrecedence(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	at := historyStart().Unix()
	e := collect.Event{Agent: "Pi", SourceAgent: "Pi CLI", Caller: "ChatGPT Work", ID: "response", At: at, Provider: "DGX 本地", Model: "m", Input: 30, Output: 2, ReadKnown: true}
	put := func(file string, e collect.Event) {
		t.Helper()
		tx, n, err := s.beginUsage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err = insertEvents(ctx, tx, file, []collect.Event{e}); err != nil {
			t.Fatal(err)
		}
		if err = commitUsage(ctx, tx, n); err != nil {
			t.Fatal(err)
		}
	}
	check := func(total int64) {
		t.Helper()
		rows, err := queryRows(ctx, s.reader)
		if err != nil || len(rows) != 1 || rows[0].Calls != 1 || rows[0].Total != total || rows[0].Questions != 0 {
			t.Fatal(rows, err)
		}
		checkHours(t, s, rows)
	}
	put("tool", e)
	put("tool", e)
	check(32)
	e.ID, e.PiResponseKey, e.Caller, e.SourceAgent, e.At, e.Input = "native", "response", "", "", at+3900, 36
	prompt := e
	prompt.ID, prompt.Users, prompt.Input, prompt.Output = "native-prompt", 1, 0, 0
	put("pi", prompt)
	s.scanFiles(ctx, nil, nil)
	check(32)
	put("pi", e)
	s.scanFiles(ctx, nil, nil)
	check(38)
	var caller string
	if err := s.db.QueryRow("SELECT caller FROM events WHERE id='native'").Scan(&caller); err != nil || caller != "ChatGPT Work" {
		t.Fatal(caller, err)
	}
	if _, err := s.db.Exec("DELETE FROM events WHERE id='native'"); err != nil {
		t.Fatal(err)
	}
	check(32)
}

func TestInvocationHistoryAndRefresh(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	at := historyStart().Unix()
	file := filepath.Join(t.TempDir(), "history.sqlite")
	save := func(data string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	event := collect.Event{Agent: "Pi", SourceAgent: "Pi CLI", Provider: "DGX 本地", ID: "same", Input: 10, Output: 2, At: at}
	src := collect.Source{Agent: "Pi", ReceiptsOnly: true, Parse: func(_ string, r io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
		b, err := io.ReadAll(r)
		if len(b) > 0 {
			emit(event)
			emit(event)
		}
		if len(b) > 1 {
			next := event
			next.ID = "second"
			next.At += 86400
			emit(next)
		}
		return err
	}}
	check := func(ranges historyRanges, want int64, changed bool) {
		t.Helper()
		if ok, err := s.importRange(ctx, src, file, ranges); err != nil || ok != changed {
			t.Fatal(ok, err)
		}
		rows, err := s.Rows(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var calls, tokens int64
		for _, r := range rows {
			calls += r.Calls
			tokens += r.Total
		}
		if calls != want || tokens != want*12 {
			t.Fatal(calls, tokens)
		}
	}
	save("a")
	check(nil, 1, true)
	check(nil, 1, false)
	save("aa")
	day := calendarDay(historyStart())
	check(historyRanges{{day, day}}, 1, true)
	check(nil, 2, true)
	save("")
	check(nil, 2, true)
	check(nil, 2, false)
}
