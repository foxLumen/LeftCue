package collect

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOrcaAttribution(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "Library", "Application Support", "orca")
	pi := filepath.Join(home, ".pi", "agent", "sessions")
	for _, path := range []string{dir, pi} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	native, fork := filepath.Join(pi, "native.jsonl"), filepath.Join(pi, "fork.jsonl")
	for _, path := range []string{native, fork} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	before := Pi(home)[0]
	dbPath := filepath.Join(dir, "agent-session-domain.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE agent_session_records (session_id TEXT,record_json TEXT);
		CREATE TABLE journal_items (session_id TEXT,kind TEXT,provider_turn_id TEXT,owner_fence INTEGER,payload_json TEXT);
		INSERT INTO agent_session_records VALUES
			('pi',json_object('location',json_object('executionHostId','local'),'providerHandleChain',json_array(
			    json_object('origin','created','handle',json_object('agent','pi','nativeId',?)),
			    json_object('origin','resumed','handle',json_object('agent','pi','nativeId',?))))),
			('remote',json_object('location',json_object('executionHostId','remote'),'providerHandleChain',json_array(
			    json_object('origin','created','handle',json_object('agent','pi','nativeId',?))))),
			('codex','{"createdAt":10,"location":{"executionHostId":"local"},"providerHandleChain":[{"origin":"adopted","handle":{"provider":"codex","threadId":"native"}}]}');
		INSERT INTO journal_items VALUES
			('codex','turn','imported',0,'{"body":{"startedAt":15}}'),
			('codex','turn','earlier',1,'{"body":{"startedAt":1}}'),
			('codex','turn','later',1,'{"body":{"startedAt":20}}'),
			('codex','message','message',1,'{"body":{"startedAt":30}}');
	`, native, fork, fork)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	src := Pi(home)[0]
	if len(src.Files) != 2 || before.Resolver(native) != "" || src.Resolver(native) != "Orca" || src.Resolver(fork) != "" {
		t.Fatal("incorrect Pi session ownership")
	}
	const record = `{"type":"message","id":"old","timestamp":"2026-01-01T00:00:00Z","message":{"role":"assistant","provider":"google-ai-ultra","model":"example","usage":{"input":6,"cacheRead":2,"output":5}}}`
	past := parseJournal(t, before, native, strings.NewReader(record))
	now := parseJournal(t, src, native, strings.NewReader(record))
	cloned := parseJournal(t, src, fork, strings.NewReader(fmt.Sprintf(`{"type":"session","parentSession":%q,"timestamp":"2026-01-02T00:00:00Z"}
%s
{"type":"message","id":"new","timestamp":"2026-01-02T01:00:00Z","message":{"role":"assistant","provider":"google","usage":{"totalTokens":5}}}`, native, record)))
	if len(now) != 1 || len(past) != 1 || len(cloned) != 2 || past[0].ID != now[0].ID || now[0].ID != cloned[0].ID ||
		past[0].Caller != "" || now[0].Caller != "Orca" || now[0].Provider != "Google 订阅" || now[0].Input != 8 ||
		cloned[0].Caller != "Orca" || cloned[1].Caller != "" {
		t.Fatal("Orca attribution duplicated or reassigned past requests")
	}
	bridge := parseJournal(t, src, native, strings.NewReader(strings.Replace(record, "google-ai-ultra", "cursor-agent", 1)))
	if len(bridge) != 1 || bridge[0].Caller != "Orca" || bridge[0].Bridge != "cursor-agent" || bridge[0].Agent != "Pi" {
		t.Fatal("lost independent caller or bridge", bridge)
	}
	turns := orcaCodexTurns(home)
	if len(turns) != 1 || len(turns["native"]) != 1 || !turns["native"]["later"] {
		t.Fatal("imported history must not count as Orca turns")
	}
	after, err := os.ReadFile(dbPath)
	files, listErr := os.ReadDir(dir)
	if err != nil || listErr != nil || !bytes.Equal(original, after) || len(files) != 1 {
		t.Fatal("Orca index changed or sidecar created")
	}
}

func TestMissingOrcaIndex(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "Library", "Application Support", "orca")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent-session-domain.db"), []byte("not sqlite"), 0600); err != nil {
		t.Fatal(err)
	}
	if Pi(home)[0].Resolver("example.jsonl") != "" || len(orcaCodexTurns(home)) != 0 {
		t.Fatal("unavailable index must leave native routing intact")
	}
}
