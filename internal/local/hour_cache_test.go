package local

import (
	"reflect"
	"testing"

	"leftcue/internal/collect"
)

func TestHourCacheAcrossPublishes(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	open := func() *Store {
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	reader, writer := open(), open()
	epoch := historyStart().Unix()
	base := (epoch - hourEpoch()) / 3600
	tx, before, err := writer.beginUsage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = insertEvents(ctx, tx, "test", []collect.Event{
		{ID: "a", Agent: "Pi", At: epoch + 1, Dir: "/one/project", Input: 5},
		{ID: "b", Agent: "Codex", At: epoch + 3601, Dir: "/two/project", Input: 8},
		{ID: "c", Agent: "Gemini CLI", At: epoch + 7201, Input: 13},
	}); err != nil {
		t.Fatal(err)
	}
	if err = commitUsage(ctx, tx, before); err != nil {
		t.Fatal(err)
	}
	publish := func() {
		t.Helper()
		if err := writer.rebuildHours(ctx); err != nil {
			t.Fatal(err)
		}
	}
	update := func(query string, args ...any) {
		t.Helper()
		tx, n, err := writer.beginUsage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err = tx.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
		if err = commitUsage(ctx, tx, n); err != nil {
			t.Fatal(err)
		}
	}
	check := func() *usageRollup {
		t.Helper()
		got, err := reader.usage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		want, err := reader.Rows(ctx)
		if err != nil || !reflect.DeepEqual(got.rows, want) {
			t.Fatalf("cached rows differ from full query: %v, %v vs %v", err, got.rows, want)
		}
		return got
	}
	publish()
	// Upgrade an existing materialization with no change history.
	if _, err := writer.db.Exec("DELETE FROM hourly_changes"); err != nil {
		t.Fatal(err)
	}
	reader.rememberPaths("/one/project", "/two/project")
	first := check()
	if first.hours == nil || first.hours.seq != 0 || len(first.rows) != 3 {
		t.Fatal("bad initial snapshot")
	}
	update("UPDATE events SET input=21 WHERE id='b'")
	publish()
	second := check()
	if &first.hours.byHour[base][0] != &second.hours.byHour[base][0] || &first.hours.byHour[base+1][0] == &second.hours.byHour[base+1][0] {
		t.Fatal("expected only the second bucket to change")
	}
	// Skip two publishes including removal of a whole hour, then move a request.
	update("DELETE FROM events WHERE id='b'")
	publish()
	update("UPDATE events SET input=34 WHERE id='c'")
	publish()
	update("UPDATE events SET ts=? WHERE id='c'", epoch+14400)
	publish()
	last := check()
	if last.hours.count != 2 || len(last.hours.byHour) != 2 || last.rows[1].bucket != base+4 || first.rows[1].Input != 8 || last.rows[0].Dir == first.rows[0].Dir {
		t.Fatal("lost deletion, directory relabeling, or snapshot isolation")
	}
	reader.SetChatGPTDirectoryNames(map[string]string{"/one/project": "renamed"})
	if got := check(); got.hours != last.hours {
		t.Fatal("label-only change decoded stored hours")
	}
	var n int
	if err = writer.db.QueryRow("SELECT count(*) FROM hourly_changes").Scan(&n); err != nil || n != 3 {
		t.Fatal("expected one marker per affected bucket", n, err)
	}
	update("UPDATE events SET input=55 WHERE id='c'")
	check() // overlapping scan must include the not-yet-published change
	publish()
	check()
	update("DELETE FROM events")
	publish()
	check()
}

func TestHourCacheFailureAndRetry(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	if err := s.rebuildHours(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.usage(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.appendCursor(ctx, []collect.Event{{ID: "a", At: historyStart().Unix(), Agent: "Cursor", Input: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := s.rebuildHours(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := s.usage(ctx)
	if err != nil || got.hours == nil {
		t.Fatal(err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM hourly_rows"); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var seq int64
	if err = s.db.QueryRow("SELECT max(seq) FROM hourly_changes").Scan(&seq); err != nil || seq != got.hours.seq {
		t.Fatal("uncommitted change marker", err, seq)
	}
	if _, err = s.db.Exec("UPDATE hourly_rows SET payload=x'01'; UPDATE usage_revision SET revision=revision+1"); err != nil {
		t.Fatal(err)
	}
	fallback, err := s.usage(ctx)
	if err != nil || fallback.hours != nil || !reflect.DeepEqual(got.rows, fallback.rows) {
		t.Fatal("corrupt entry did not fall back", err)
	}
	if _, err = s.db.Exec("DELETE FROM hourly_state; UPDATE usage_revision SET revision=revision+1"); err != nil {
		t.Fatal(err)
	}
	if err = s.rebuildHours(ctx); err != nil {
		t.Fatal(err)
	}
	repaired, err := s.usage(ctx)
	if err != nil || repaired.hours == nil || !reflect.DeepEqual(got.rows, repaired.rows) {
		t.Fatal("failed to resume", err)
	}
}
