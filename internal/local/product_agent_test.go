package local

import (
	"database/sql"
	"path/filepath"
	"testing"

	"leftcue/internal/collect"
)

func TestProductAgentMigration(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "leftcue.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	// Restore the pre-product schema, including cached SQL which CREATE IF NOT EXISTS
	// would otherwise leave in place. The original files are no longer available.
	_, err = db.Exec(`
 CREATE TABLE events (
  file TEXT NOT NULL, id TEXT NOT NULL, ts INTEGER NOT NULL, agent TEXT NOT NULL,
  provider TEXT NOT NULL, model TEXT NOT NULL, dir TEXT NOT NULL, dir_id TEXT NOT NULL,
  input INTEGER NOT NULL, cached INTEGER NOT NULL, output INTEGER NOT NULL, unsplit INTEGER NOT NULL,
  session TEXT NOT NULL, effort TEXT NOT NULL, fast INTEGER, users INTEGER, replies INTEGER,
  caller TEXT NOT NULL DEFAULT '', bridge TEXT NOT NULL DEFAULT '', unpriced_tier INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(file,id)
 );
 CREATE TABLE gemini_questions(id TEXT NOT NULL,file TEXT NOT NULL,receipt TEXT NOT NULL,PRIMARY KEY(id,file)) WITHOUT ROWID;
 INSERT INTO gemini_questions VALUES ('q','cli','c');
 CREATE TABLE gemini_provider_evidence(id TEXT PRIMARY KEY,confirmed INTEGER,session TEXT,ts INTEGER,model TEXT,input INTEGER,cached INTEGER,output INTEGER,unsplit INTEGER);
 INSERT INTO gemini_provider_evidence VALUES('c',1,'other',?1,'m',14,5,2,0);
 CREATE VIEW measured_events AS SELECT * FROM events WHERE agent='Gemini CLI';
 CREATE TRIGGER gemini_question_delete AFTER DELETE ON events WHEN OLD.agent='Gemini CLI' BEGIN SELECT 1; END;
 `+hoursSchema+`
 INSERT INTO hourly_state VALUES(1,?1,6);
 INSERT INTO events(file,id,ts,agent,provider,model,dir,dir_id,input,cached,output,unsplit,session,effort,users,caller)
 VALUES ('desktop','a',?1,'Antigravity','Google 订阅','m','d','d',10,3,2,0,'shared','',1,''),
        ('desktop','b',?1,'Antigravity CLI','Google 订阅','m','d','d',20,4,1,0,'shared','',1,'Orca'),
        ('copy','b',?1,'Antigravity CLI','Google 订阅','m','d','d',20,4,1,0,'shared','',1,'Orca'),
        ('cli','c',?1,'Gemini CLI','未识别','m','d','d',14,5,2,0,'other','',0,''),
        ('cli','q',?1,'Gemini CLI','未识别','m','d','d',0,0,0,0,'other','',1,'');
 `, historyStart().Unix())
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	var rev int
	for launch := 0; launch < 2; launch++ {
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		s.UseCacheOnly()
		var n, revision int
		err = s.db.QueryRow(`SELECT COUNT(*),(SELECT revision FROM usage_revision) FROM events
    WHERE (rowid=1 AND agent='Antigravity' AND source_agent='Antigravity')
    OR (rowid IN (2,3) AND agent='Antigravity' AND source_agent='Antigravity CLI' AND caller='Orca')
    OR (rowid IN (4,5) AND agent='Gemini' AND source_agent='Gemini CLI' AND provider='未识别')`).Scan(&n, &revision)
		if err != nil || n != 5 || (launch == 1 && revision != rev) {
			t.Fatal(n, revision, rev, err)
		}
		rev = revision
		rows, err := s.Rows(t.Context())
		if err != nil || len(rows) != 2 {
			t.Fatal(rows, err)
		}
		for _, r := range rows {
			switch r.Agent {
			case "Antigravity":
				if r.Calls != 2 || r.Total != 33 || r.Questions != 2 || len(r.SessionKeys) != 20 || r.Provider != "Google 订阅" {
					t.Fatal(r)
				}
			case "Gemini":
				if r.Calls != 1 || r.Total != 16 || r.Cached != 0 || r.Questions != 1 || r.Provider != "Gemini API" {
					t.Fatal(r)
				}
			default:
				t.Fatal(r.Agent)
			}
		}
		if launch == 1 {
			if _, err = s.db.Exec("DELETE FROM events WHERE id='q'"); err != nil {
				t.Fatal(err)
			}
			if err = s.db.QueryRow("SELECT COUNT(*) FROM gemini_questions").Scan(&n); err != nil || n != 0 {
				t.Fatal(n, err)
			}
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProductAgentWriteAndStatus(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	e := collect.Event{Agent: "Antigravity", ID: "a", Input: 1, At: historyStart().Unix(), Provider: "Gemini API"}
	if err = insertEvents(ctx, tx, "x", []collect.Event{e}); err != nil {
		t.Fatal(err)
	}
	e.Agent = "Antigravity CLI"
	if err = writeEvents(ctx, tx, "x", []collect.Event{e}, map[string]bool{"a": true}); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = s.db.QueryRow("SELECT COUNT(*) FROM events WHERE agent='Antigravity' AND source_agent='Antigravity CLI' AND provider='Gemini API'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	s.scanFiles(ctx, []collect.Source{{Agent: "Antigravity"}, {Agent: "Antigravity CLI"}, {Agent: "Gemini CLI"}, {Agent: "Pi"}}, nil)
	sources := s.Status().Sources
	for i, want := range []SourceStatus{
		{Agent: "Antigravity", SourceAgent: "Antigravity"},
		{Agent: "Antigravity", SourceAgent: "Antigravity CLI"},
		{Agent: "Gemini", SourceAgent: "Gemini CLI"},
		{Agent: "Pi"},
	} {
		if got := sources[i]; got != want {
			t.Fatal(i, got)
		}
	}
}
