package local

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

// No journals survive. A regular Pi request deliberately shares the bridge
// signature. It must neither compete for the receipt nor follow the switch.
func TestExecutionAgentMigration(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "leftcue.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(schema + hoursSchema + journalSchema + `
 ALTER TABLE events DROP COLUMN caller;
 ALTER TABLE events DROP COLUMN bridge;
 CREATE INDEX cursor_local ON events(id) WHERE agent='Cursor' AND session<>'';
 CREATE VIEW cursor_matches AS SELECT 'obsolete' local_id, 'obsolete' csv_id;
 -- Early builds embedded the old predicate directly in cursor_overlap.
 CREATE VIEW cursor_overlap AS SELECT c.id AS csv_id FROM events c JOIN events p ON p.model=c.model
   AND p.input=c.input WHERE p.agent='Cursor' AND p.session<>'' AND c.agent='Cursor' AND c.session='';
 INSERT INTO files VALUES ('p','old','Pi'),('c','old','Codex'),('a','old','Grok API'),('direct','old','Codex');
 INSERT INTO journal_progress VALUES ('c',X'01'),('direct',X'02');
 INSERT INTO events(file,id,ts,agent,provider,model,dir,dir_id,input,cached,output,unsplit,session,effort) VALUES
 ('p','one',1775088000,'Orca','Google 订阅','one','dir','d',10,0,1,0,'pi',''),
 ('c','two',1775088000,'Orca','OpenAI API','two','dir','d',20,0,1,0,'codex',''),
 ('a','three',1775088000,'Orca','Grok API','three','','',30,0,1,0,'',''),
 ('p','bridge',1775088000,'Cursor','未识别','m','dir','d',40,4,1,0,'pi',''),
 ('p','normal',1775088000,'Pi','未识别','m','dir','d',40,4,1,0,'pi',''),
 ('csv','paired',1775088001,'Cursor','未识别','m','','',40,4,1,0,'',''),
 ('csv','unpaired',1775088001,'Cursor','未识别','m','','',50,4,1,0,'',''),
 ('direct','four',1775088000,'Codex','OpenAI API','two','dir','d',20,0,1,0,'native','');
 INSERT INTO hourly_state VALUES (1,0,1);
 CREATE TRIGGER hourly_v1_cursor_switch_UPDATE AFTER UPDATE ON cursor_switch BEGIN SELECT 1; END;
 `)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	for launch := 0; launch < 2; launch++ {
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		s.UseCacheOnly()
		var ok bool
		err = s.db.QueryRow(`SELECT
    (SELECT count(*) FROM events WHERE caller='Orca' AND (id,agent) IN (('one','Pi'),('two','Codex'),('three','Grok CLI')))=3 AND
    (SELECT count(*) FROM events WHERE agent='Pi' AND bridge='cursor-agent' AND id='bridge' AND rowid=4)=1 AND
    (SELECT count(*) FROM cursor_matches WHERE local_id='bridge' AND csv_id='paired')=1 AND
    (SELECT count(*) FROM journal_progress)=1 AND EXISTS(SELECT 1 FROM journal_progress WHERE file='direct')`).Scan(&ok)
		if err != nil || !ok {
			t.Fatal("lost migration evidence", err)
		}
		if launch == 0 {
			if err = s.rebuildHours(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		for _, tc := range []struct{ cutoff, provider string }{
			{"2026-04-03", "Cursor 订阅"}, {"2026-04-02", "Grok 订阅"}, {"", "未识别"},
		} {
			putCursorSwitch(t, s, CursorSwitch{At: tc.cutoff, BuildAt: "2026-04-01"})
			w := httptest.NewRecorder()
			s.Handler(grokTestHost, fstest.MapFS{}, nil).ServeHTTP(w, httptest.NewRequest("GET", grokTestOrigin+"/api/state", nil))
			var state struct{ Rows []Row }
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &state) != nil || strings.Contains(w.Body.String(), "Orca") || strings.Contains(w.Body.String(), "cursor-agent") {
				t.Fatal("invalid public attribution", w.Code)
			}
			var calls, total int64
			var normal, bridge, build bool
			for _, r := range state.Rows {
				total += r.Total
				calls += r.Calls
				if r.Model != "m" {
					continue
				}
				switch {
				case r.Agent == "Pi" && r.CursorModel:
					bridge = r.Provider == tc.provider && r.Total == 41
				case r.Agent == "Pi":
					normal = r.Provider == "未识别" && r.Total == 41
				case r.Agent == "Grok Build":
					build = r.Provider == tc.provider && r.Total == 51
				}
			}
			if calls != 7 || total != 217 || !normal || !bridge || !build {
				t.Fatal("incorrect agent, billing or overlap", launch, tc, calls, total, normal, bridge, build, state.Rows)
			}
			full, err := queryRows(t.Context(), s.reader)
			if err != nil {
				t.Fatal(err)
			}
			checkHours(t, s, full)
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
