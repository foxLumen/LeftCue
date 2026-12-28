package local

import (
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"leftcue/internal/collect"
)

func TestActiveSourcesUsesIndexedUsageTimeAndBillingRoute(t *testing.T) {
	s := openTest(t)
	now := time.Now().Truncate(time.Second)
	for _, tt := range []struct{ provider, want string }{
		{"ChatGPT 订阅", "codex"}, {"Google 订阅", "agy"}, {"Grok 订阅", "cursor"}, {"Cursor 订阅", "cursor"},
		{"DeepSeek API", "deepseek"}, {"Gemini API", "gemini"}, {"智谱 API", "bigmodel"},
		{"未识别", ""}, {"Grok API", ""}, {"OpenAI API", ""}, {"DeepSeek 订阅", ""}, {"Z.ai", ""},
	} {
		if got := activitySource(tt.provider); got != tt.want {
			t.Fatalf("%s mapped to %q, want %q", tt.provider, got, tt.want)
		}
	}
	ctx := t.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	events := []collect.Event{
		{Agent: "Pi", Provider: "ChatGPT 订阅", At: now.Unix() - 299, Input: 10},
		{Agent: "Pi", Caller: "Orca", Provider: "智谱 API", At: now.Unix(), Output: 1},
		{Agent: "Gemini CLI", Provider: "Gemini API", At: now.Unix(), Unsplit: 5},
		{Agent: "Pi", Bridge: "cursor-agent", Provider: "未识别", At: now.Unix(), Input: 1},
		{Agent: "Cursor", Provider: "Grok API", At: now.Unix(), Input: 1},
		{Agent: "Pi", Provider: "Google 订阅", At: now.Unix() - 300, Input: 5},
		{Agent: "Pi", Provider: "Google 订阅", At: now.Unix(), Users: 1},
		{Agent: "Pi", Provider: "DeepSeek API", At: now.Unix() + 1, Input: 2},
	}
	for i := range events {
		events[i].ID = fmt.Sprint(i)
	}
	if err := insertEvents(ctx, tx, "journal", events); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"codex": true, "bigmodel": true, "gemini": true}
	if got := s.activeSources(now); !maps.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if _, err := s.db.Exec("UPDATE cursor_switch SET cutoff=? WHERE id=1", now.Unix()); err != nil {
		t.Fatal(err)
	}
	if got := s.activeSources(now.Add(time.Second)); !maps.Equal(got, map[string]bool{"cursor": true, "deepseek": true, "bigmodel": true, "gemini": true}) {
		t.Fatal(got)
	}
	rows, err := s.reader.Query("EXPLAIN QUERY PLAN "+recentProviders, now.Unix()-300, now.Unix())
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail + "\n"
	}
	if rows.Err() != nil || !strings.Contains(plan, "SEARCH e USING INDEX event_activity") {
		t.Fatalf("missing timestamp range lookup: %s %v", plan, rows.Err())
	}
	s.UseCacheOnly()
	if len(s.activeSources(now)) != 0 {
		t.Fatal("cache-only mode admitted background activity")
	}
}

func writeJournalFixture(t *testing.T, path, content string, at time.Time) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func TestActivityTracksSameSessionGrowthAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().Truncate(time.Second)
	previous := now.Add(-10 * time.Minute)
	path := filepath.Join(t.TempDir(), "session.jsonl")
	writeJournalFixture(t, path, "one", previous)
	parses := 0
	src := collect.Source{Agent: "Pi", Parse: func(_ string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
		parses++
		emit(collect.Event{ID: "one", At: previous.Unix(), Provider: "Gemini API", Output: 1})
		return nil
	}}
	open := func(changed bool) *Store {
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := s.importFile(t.Context(), src, path); err != nil || got != changed {
			t.Fatal(got, err)
		}
		return s
	}
	if err := open(true).Close(); err != nil {
		t.Fatal(err)
	}
	s := open(false)
	defer s.Close()
	check := func(delta time.Duration, want bool) {
		t.Helper()
		got := s.activeSources(now.Add(delta))
		if got["gemini"] != want || len(got) > 1 || parses != 1 {
			t.Fatal(delta, got, parses)
		}
	}
	check(0, false)
	writeJournalFixture(t, path, "one", now)
	check(0, false)
	writeJournalFixture(t, path, "one two", now.Add(time.Second))
	check(time.Second, true)
	check(5*time.Minute, true)
	check(5*time.Minute+time.Second, false)
	writeJournalFixture(t, path, "one two three", now.Add(6*time.Minute))
	check(6*time.Minute, true)
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	writeJournalFixture(t, path, "replacement file", now.Add(7*time.Minute))
	check(7*time.Minute, false)
}

func TestActivityIgnoresAmbiguousOrInactiveJournals(t *testing.T) {
	s := openTest(t)
	now := time.Now().Truncate(time.Second)
	dir := t.TempDir()
	for i, tt := range []struct {
		agent, name, second string
		age                 time.Duration
	}{
		{"Pi", "mixed.jsonl", "Gemini API", 10 * time.Minute},
		{"Pi", "unknown.jsonl", "未识别", 10 * time.Minute},
		{"Pi", "expired.jsonl", "", time.Hour},
		{"Codex", "future.jsonl", "", -time.Hour},
		{"Codex", "archive.jsonl.zstd", "", 10 * time.Minute},
		{"Cursor", "import.jsonl", "", 10 * time.Minute},
	} {
		path := filepath.Join(dir, tt.name)
		at := now.Add(-tt.age)
		writeJournalFixture(t, path, "one", now.Add(-time.Minute))
		src := collect.Source{Agent: tt.agent, Parse: func(_ string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
			emit(collect.Event{ID: fmt.Sprint(i), At: at.Unix(), Provider: "Google 订阅", Input: 1})
			if tt.second != "" {
				emit(collect.Event{ID: "other", At: at.Unix(), Provider: tt.second, Output: 1})
			}
			return nil
		}}
		if _, err := s.importFile(t.Context(), src, path); err != nil {
			t.Fatal(err)
		}
		writeJournalFixture(t, path, "one two", now)
	}
	if got := s.activeSources(now); len(got) != 0 || len(s.activity.files) != 0 {
		t.Fatal(got, len(s.activity.files))
	}
}

func TestActivityJournalBounds(t *testing.T) {
	s := openTest(t)
	now := time.Now().Truncate(time.Second)
	previous := now.Add(-15 * time.Minute)
	dir := t.TempDir()
	src := collect.Source{Agent: "Codex", Parse: func(path string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
		emit(collect.Event{ID: filepath.Base(path), At: previous.Unix(), Provider: "ChatGPT 订阅", Input: 1})
		return nil
	}}
	for i := 0; i <= maxJournals; i++ {
		path := filepath.Join(dir, fmt.Sprintf("journal-%d.jsonl", i))
		writeJournalFixture(t, path, "original", previous.Add(time.Duration(i)*time.Second))
		if _, err := s.importFile(t.Context(), src, path); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := s.activity.files[filepath.Join(dir, "journal-0.jsonl")]; ok || len(s.activity.files) != maxJournals {
		t.Fatal("watch list must only keep the most recent sessions")
	}
	writeJournalFixture(t, filepath.Join(dir, "journal-1.jsonl"), "cut", now)
	writeJournalFixture(t, filepath.Join(dir, "journal-2.jsonl"), "future append", now.Add(time.Second))
	if got := s.activeSources(now); len(got) != 0 || len(s.activity.files) != maxJournals-2 {
		t.Fatal("truncation or future mtime", got)
	}
	writeJournalFixture(t, filepath.Join(dir, "journal-3.jsonl"), "late append", now.Add(15*time.Minute))
	if got := s.activeSources(now.Add(15 * time.Minute)); len(got) != 0 || len(s.activity.files) != 0 {
		t.Fatal("expired attribution renewed by file growth", got)
	}
}

func BenchmarkActiveSources(b *testing.B) {
	s, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	now := time.Now()
	if _, err := s.db.Exec(`WITH RECURSIVE seq(i) AS (
		VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<200000
	) INSERT INTO events(file,id,ts,agent,provider,model,dir,dir_id,input,cached,output,unsplit,session,effort,fast,users,replies) SELECT 'sample',i,?-i,'Pi','Gemini API','model','demo','stable',
		30,10,4,0,'','',NULL,0,0 FROM seq`, now.Unix()); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if !s.activeSources(now)["gemini"] {
			b.Fatal("missing recent usage")
		}
	}
}

func TestGrokBotActivityFollowsSubscriptionOnly(t *testing.T) {
	s := openTest(t)
	now := time.Now().Truncate(time.Minute)
	tx, err := s.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = insertEvents(t.Context(), tx, "bot", []collect.Event{
		{ID: "bill", Agent: "Grok Bot", Provider: "未识别", Model: "cursor-grok-4.6-high-fast", At: now.Unix(), Input: 1},
		{ID: "api", Agent: "Grok Bot", Provider: "Grok API", Model: "grok-bot-automation", At: now.Unix() + 301, Input: 2},
	}); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	putCursorSwitch(t, s, CursorSwitch{BuildAt: "2020-01-01"})
	if got := s.activeSources(now); len(got) != 0 {
		t.Fatal(got)
	}
	putCursorSwitch(t, s, CursorSwitch{At: "2020-01-01"})
	if got := s.activeSources(now); !maps.Equal(got, map[string]bool{"cursor": true}) {
		t.Fatal(got)
	}
	if got := s.activeSources(now.Add(301 * time.Second)); len(got) != 0 {
		t.Fatal(got)
	}
	u, err := s.usage(t.Context())
	if err != nil || len(u.rows) != 2 {
		t.Fatal(err, u)
	}
	for _, r := range u.rows {
		if r.Agent != "Grok Bot" || r.Dir != "Grok 自动开发" || (r.Input == 1 && r.Provider != "Grok 订阅") || (r.Input == 2 && r.Provider != "Grok API") {
			t.Fatal(r)
		}
	}
}
