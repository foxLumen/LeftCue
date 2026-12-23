package local

import (
	"testing"

	"leftcue/internal/collect"
)

func TestOrcaWorktreeProjection(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	const tree, repo = "/orca/workspaces/demo/topic", "/src/demo"
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	start := historyStart().Unix()
	add := func(key, owner, stamp string, events ...collect.Event) {
		t.Helper()
		if _, err := tx.Exec("INSERT INTO files VALUES(?,?,?)", key, stamp, owner); err != nil {
			t.Fatal(err)
		}
		if err := insertEvents(ctx, tx, key, events); err != nil {
			t.Fatal(err)
		}
	}
	e := collect.Event{ID: "one", Agent: "Codex", Caller: "Orca", At: start, Dir: tree, Input: 10}
	add("removed", "Codex", "legacy", e)
	add("archive", "Codex", "current", e,
		collect.Event{ID: "two", Agent: "Codex", Caller: "Orca", At: start, Dir: repo, Input: 20},
		collect.Event{ID: "other", Agent: "Codex", At: start, Dir: tree, Input: 30})
	add("receipt", "Grok API", "1", collect.Event{ID: "bill", Agent: "Grok CLI", Caller: "Orca", At: start, Dir: tree, Input: 40})
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	check := func(revision, root, child int64) {
		t.Helper()
		rollup, err := s.usage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		counts := map[string]int64{}
		var calls int64
		for _, r := range rollup.rows {
			counts[r.Dir] += r.Total
			calls += r.Calls
		}
		if rollup.key.revision != revision || calls != 4 || counts["demo"] != root || counts["topic"] != child {
			t.Fatal(rollup.key.revision, calls, counts)
		}
	}
	check(0, 20, 80)
	for range 2 {
		s.paths.Store(nil) // Simulate process restart and no live target journal.
		if err = s.SetOrcaWorktrees(ctx, map[string]string{tree: repo}); err != nil {
			t.Fatal(err)
		}
		check(1, 60, 40)
		if hints := s.rollup.Load().directoryPaths; hints["demo"] != repo || hints["topic"] != tree {
			t.Fatal("verified Orca root or original tree missing")
		}
	}
	// A reused path or disputed mapping must not poison the receipts.
	if err = s.SetOrcaWorktrees(ctx, nil); err != nil {
		t.Fatal(err)
	}
	check(2, 20, 80)
}

func TestOrcaRespectsExplicitMove(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	at := historyStart().Unix() + 30
	const from, to = "/old/topic", "/new/topic"
	if _, err := tx.Exec("INSERT INTO files VALUES ('native','v2','Pi')"); err != nil {
		t.Fatal(err)
	}
	if err := insertEvents(ctx, tx, "native", []collect.Event{
		{ID: "old", At: at - 1, Dir: from, Input: 1, Agent: "Pi"},
		{ID: "new", At: at, Dir: to, Input: 2, Agent: "Pi"},
		{ID: "reuse", At: at, Dir: from, Input: 4, Agent: "Pi"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordDirectoryMove(ctx, from, to, at); err != nil {
		t.Fatal(err)
	}
	if err := s.SetOrcaWorktrees(ctx, map[string]string{from: "/root", to: "/other"}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Rows(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	want := map[string]int64{collect.Hash(from): 4, collect.Hash(to): 3}
	for _, r := range rows {
		if r.Total != want[r.dirID] {
			t.Fatal(r)
		}
		delete(want, r.dirID)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
}
