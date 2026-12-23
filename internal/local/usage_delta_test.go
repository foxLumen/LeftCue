package local

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"
	"testing/fstest"

	"leftcue/internal/collect"
)

func TestStateRowDelta(t *testing.T) {
	ctx := t.Context()
	s := openTest(t)
	epoch := historyStart().Unix()
	tx, n, err := s.beginUsage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = insertEvents(ctx, tx, "example", []collect.Event{
		{ID: "a", Agent: "Codex", At: epoch + 1, Input: 1},
		{ID: "b", Agent: "Pi", At: epoch + 3601, Input: 2},
		{ID: "c", Agent: "Pi", Caller: "Orca", At: epoch + 7201, Input: 3},
	}); err != nil {
		t.Fatal(err)
	}
	if err = commitUsage(ctx, tx, n); err != nil {
		t.Fatal(err)
	}
	if err = s.rebuildHours(ctx); err != nil {
		t.Fatal(err)
	}
	type response struct {
		UsageVersion string
		Rows         []Row
		RowsDelta    *rowDelta
		Preferences  Preferences
		Status       Status
	}
	h := s.Handler(grokTestHost, fstest.MapFS{}, nil)
	get := func(version string) response {
		t.Helper()
		path := grokTestOrigin + "/api/state"
		if version != "" {
			path += "?since=" + version
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		var data response
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || data.UsageVersion == "" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("invalid state response", w.Code)
		}
		if (data.Rows == nil) == (data.RowsDelta == nil) {
			t.Fatal("expected either full or partial rows")
		}
		return data
	}
	check := func(prev response) response {
		t.Helper()
		got := get(prev.UsageVersion)
		d := got.RowsDelta
		if d == nil || d.Rows == nil || d.Base != prev.UsageVersion || d.BaseCount != len(prev.Rows) {
			t.Fatal("wrong patch", d)
		}
		rows := slices.Replace(slices.Clone(prev.Rows), d.Start, d.Start+d.Remove, d.Rows...)
		full := get("")
		if full.UsageVersion != got.UsageVersion || !reflect.DeepEqual(rows, full.Rows) {
			t.Fatal("incremental and full HTTP rows differ")
		}
		return full
	}
	change := func(sql string) {
		t.Helper()
		tx, n, err := s.beginUsage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err = tx.Exec(sql); err != nil {
			t.Fatal(err)
		}
		if err = commitUsage(ctx, tx, n); err != nil {
			t.Fatal(err)
		}
		if err = s.rebuildHours(ctx); err != nil {
			t.Fatal(err)
		}
	}
	first := get("")
	if len(first.Rows) != 3 || len(get("unrecognized").Rows) != 3 {
		t.Fatal("full GET unavailable")
	}
	if _, err = s.db.Exec("UPDATE preferences SET revision=2"); err != nil {
		t.Fatal(err)
	}
	s.UseCacheOnly()
	if next := check(first); next.Preferences.Revision != 2 || !next.Status.CacheOnly {
		t.Fatal("stale metadata")
	}
	change("UPDATE events SET output=5 WHERE id='b'")
	second := check(first)
	// Another tab with the same base may reuse the last delta.
	check(first)
	if d := get(first.UsageVersion).RowsDelta; d.Start != 1 || d.Remove != 1 || len(d.Rows) != 1 {
		t.Fatal("unchanged neighbours resent")
	}
	change("DELETE FROM events WHERE id='b'")
	third := check(second)
	if len(third.Rows) != 2 || len(get(first.UsageVersion).Rows) != 2 {
		t.Fatal("stale tab must get full snapshot")
	}
	change("UPDATE events SET input=999")
	if len(get(third.UsageVersion).Rows) != 2 {
		t.Fatal("large change should return full rows")
	}
	s.rollup.Store(nil)
	if restart := get(third.UsageVersion); restart.Rows == nil || restart.UsageVersion == third.UsageVersion {
		t.Fatal("cache loss should restart with full rows")
	}
}
