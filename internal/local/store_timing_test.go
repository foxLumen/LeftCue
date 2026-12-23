package local

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"leftcue/internal/collect"
)

func TestTimingMigration(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "leftcue.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	// Seed an old cache, including a historical copy that will never be
	// re-read. Its usage and preferences must survive a cache-only launch.
	_, err = db.Exec(`
CREATE TABLE events (
 file TEXT NOT NULL, id TEXT NOT NULL, ts INTEGER NOT NULL, agent TEXT NOT NULL,
 provider TEXT NOT NULL, model TEXT NOT NULL, dir TEXT NOT NULL, dir_id TEXT NOT NULL,
 input INTEGER NOT NULL, cached INTEGER NOT NULL, output INTEGER NOT NULL, unsplit INTEGER NOT NULL,
 session TEXT NOT NULL, effort TEXT NOT NULL, fast INTEGER, users INTEGER, replies INTEGER,
 PRIMARY KEY(file,id)
);
CREATE VIEW unique_events AS SELECT * FROM events WHERE rowid IN (SELECT MIN(rowid) FROM events GROUP BY id);
CREATE TABLE preferences (id INTEGER PRIMARY KEY, revision INTEGER NOT NULL, payload TEXT NOT NULL);
INSERT INTO preferences(id, revision, payload) VALUES(1,7,'[]');
INSERT INTO events(file,id,ts,agent,provider,model,dir,dir_id,input,cached,output,unsplit,session,effort,fast)
 VALUES('archive','a',1775088000,'Codex','p','m','dir','hash',10,3,22,0,'session','high',0);`)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for launch := 0; launch < 2; launch++ {
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		if launch == 0 {
			s.UseCacheOnly()
		} else {
			path := filepath.Join(dir, "fork")
			if err = os.WriteFile(path, nil, 0600); err != nil {
				t.Fatal(err)
			}
			src := collect.Source{Agent: "Codex", Parse: func(_ string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
				emit(collect.Event{ID: "a", At: 1775088000, Input: 10, Output: 22, TTFTms: 450})
				return nil
			}}
			if _, err = s.importFile(ctx, src, path); err != nil {
				t.Fatal(err)
			}
		}
		p, err := s.preferences(ctx)
		if err != nil || p.Revision != 7 {
			t.Fatalf("lost preferences %+v %v", p, err)
		}
		rows, err := s.Rows(ctx)
		if err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		r := rows[0]
		if r.Effort != "high" || r.Fast == nil || *r.Fast {
			t.Fatal("lost cached configuration", r.Effort, r.Fast)
		}
		if r.Total != 32 || r.Calls != 1 || r.TTFTSamples != int64(launch) || r.TTFTms != int64(450*launch) || r.TPSSamples != 0 {
			t.Fatal(r)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCollectorFingerprint(t *testing.T) {
	s := openTest(t)
	dir := t.TempDir()
	ctx := context.Background()
	for _, agent := range []string{"Codex", "Pi", "ChatGPT Work", "Cursor", "Gemini CLI", "Antigravity", "DeepSeek Harness"} {
		path := filepath.Join(dir, agent)
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		stamp := fmt.Sprintf("1:0:%d", fi.ModTime().UnixNano())
		src := collect.Source{Agent: agent, Parse: func(_ string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
			emit(collect.Event{ID: agent, At: 1775088000, Output: 3, TTFTms: 200})
			return nil
		}}
		if agent == "Codex" || agent == "Pi" {
			src.Resolver = func(string) string { return "Orca" }
			stamp += ":client-v1:" + collect.Hash("Orca")
		}
		if _, err := s.db.Exec("INSERT INTO files(file,stamp,agent) VALUES(?,?,?)", collect.Hash(agent, path), stamp, agent); err != nil {
			t.Fatal(err)
		}
		// Every v1 file is replayed exactly once to determine which zeroes
		// were reported by the source and which counters were absent.
		for _, want := range []bool{true, false} {
			got, err := s.importFile(ctx, src, path)
			if err != nil || got != want {
				t.Fatalf("%s changed=%v want=%v err=%v", agent, got, want, err)
			}
		}
	}
}

func TestTimingSamplesAndDedup(t *testing.T) {
	s := openTest(t)
	const at = 1775088000
	ctx := context.Background()
	journal := []collect.Event{
		{ID: "valid", At: at, Output: 30, TTFTms: 120, GenerationMS: 500},
		{ID: "estimated", At: at, Output: 70, GenerationMS: 2000, Estimated: true},
		{ID: "latency", At: at, Output: 900, TTFTms: 300, Estimated: true},
		{ID: "no-output", At: at, Input: 4, GenerationMS: 500, Estimated: true},
		{ID: "invalid", At: at, Output: 99, TTFTms: -4, GenerationMS: -9, Estimated: true},
		{ID: "unsplit", At: at + 3600, Unsplit: 50},
		{ID: "other", At: at, Model: "other", Output: 20, GenerationMS: 3000},
	}
	dir := t.TempDir()
	one, two := filepath.Join(dir, "one"), filepath.Join(dir, "two")
	src := collect.Source{Agent: "Pi", Parse: func(path string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
		for _, e := range journal {
			emit(e)
		}
		return nil
	}}
	load := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.importFile(ctx, src, path); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	load(one, "initial")
	load(two, "duplicate")
	rows, err := s.Rows(ctx)
	if err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
	for _, r := range rows {
		switch {
		case r.Model == "other":
			if r.TTFTSamples != 0 || r.TPSSamples != 1 || r.GeneratedTokens != 20 || r.GenerationMS != 3000 || r.EstimatedSamples != 0 {
				t.Fatal(r)
			}
		case r.Unsplit > 0:
			if r.Calls != 1 || r.Total != 50 || r.TTFTms != 0 || r.TTFTSamples != 0 || r.GeneratedTokens != 0 || r.GenerationMS != 0 || r.TPSSamples != 0 || r.EstimatedSamples != 0 {
				t.Fatal(r)
			}
		default:
			if r.Calls != 5 || r.Total != 1103 || r.Output != 1099 {
				t.Fatal(r)
			}
			raw, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			var values map[string]any
			if err = json.Unmarshal(raw, &values); err != nil {
				t.Fatal(err)
			}
			for field, want := range map[string]float64{"ttftMs": 420, "ttftSamples": 2, "generatedTokens": 100, "generationMs": 2500, "tpsSamples": 2, "estimatedSamples": 1} {
				if values[field] != want {
					t.Errorf("%s got %v want %v", field, values[field], want)
				}
			}
		}
	}
	journal = []collect.Event{{ID: "valid", At: at, Output: 30}}
	load(one, "truncated")
	load(two, "truncated")
	rows, err = s.Rows(ctx)
	if err != nil || len(rows) != 1 || rows[0].TTFTSamples != 0 || rows[0].TPSSamples != 0 || rows[0].Calls != 1 {
		t.Fatal("stale samples", rows, err)
	}
}
