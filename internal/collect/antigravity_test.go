package collect

import (
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

func antiFixture(fields ...any) []byte {
	var b []byte
	for len(fields) > 0 {
		tag := protowire.Number(fields[0].(int))
		switch v := fields[1].(type) {
		case int:
			b = protowire.AppendTag(b, tag, protowire.VarintType)
			b = protowire.AppendVarint(b, uint64(v))
		case string:
			b = protowire.AppendTag(b, tag, protowire.BytesType)
			b = protowire.AppendString(b, v)
		case []byte:
			b = protowire.AppendTag(b, tag, protowire.BytesType)
			b = protowire.AppendBytes(b, v)
		}
		fields = fields[2:]
	}
	return b
}

func antiTestDB(t *testing.T, dir, id string, source int, workspace []byte) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+".db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE trajectory_meta(cascade_id TEXT, source INTEGER);
	      CREATE TABLE trajectory_metadata_blob(data BLOB);
	      CREATE TABLE steps(idx INTEGER,step_type INTEGER,status INTEGER,metadata BLOB);
	      CREATE TABLE gen_metadata(data BLOB);`)
	exec("INSERT INTO trajectory_meta VALUES (?,?)", id, source)
	exec("INSERT INTO trajectory_metadata_blob VALUES (?)", workspace)
	stamp := antiFixture(1, 1770000000)
	origin := antiFixture(4, "original-session")
	exec("INSERT INTO steps VALUES (0,14,3,?)", antiFixture(1, stamp, 3, 4, 20, origin))
	exec("INSERT INTO steps VALUES (1,14,3,?)", antiFixture(1, stamp, 3, 3))
	for i, indices := range [][]byte{{2, 3}, {4}} {
		usage := antiFixture(2, 10, 3, 9, 4, 7, 5, 80, 6, 24, 7, []string{"tool", "reply"}[i], 9, 6, 10, 3)
		chat := antiFixture(4, usage, 19, "gemini-test", 21, "Gemini Test (High)")
		exec("INSERT INTO gen_metadata VALUES (?)", antiFixture(2, indices, 1, chat))
		exec("INSERT INTO steps VALUES (?,15,3,?)", int(indices[0]), antiFixture(1, stamp, 9, usage, 20, origin))
	}
	exec("INSERT INTO steps VALUES (5,15,3,?)", []byte{0x0a, 0xff}) // truncated metadata
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAntigravityMetadataAndForks(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".gemini", "antigravity", "conversations")
	const root = "file:///tmp/development%20project"
	file := antiTestDB(t, dir, "00000000-0000-0000-0000-000000000001", 1, antiFixture(7, root))
	antiTestDB(t, dir, "00000000-0000-0000-0000-000000000002", 1, antiFixture(7, root, 7, "file:///tmp/extra"))
	if err := os.Symlink(file, filepath.Join(dir, "00000000-0000-0000-0000-000000000003.db")); err != nil {
		t.Fatal(err)
	}
	cli := filepath.Join(home, ".gemini", "antigravity-cli", "conversations")
	antiTestDB(t, cli, "00000000-0000-0000-0000-000000000004", 17, antiFixture(1, antiFixture(1, root)))
	sources := Antigravity(home)
	if len(sources) != 2 || len(sources[0].Files) != 2 || len(sources[1].Files) != 1 ||
		sources[0].Agent != "Antigravity" || sources[1].Agent != "Antigravity CLI" {
		t.Fatal("unexpected source discovery")
	}
	var first []Event
	for _, src := range sources {
		for _, path := range src.Files {
			var events []Event
			if err := src.Parse(path, nil, func(e Event) { events = append(events, e) }, nil); err != nil {
				t.Fatal(err)
			}
			if len(events) != 3 || events[0].Users != 1 || events[1].Replies != 0 || events[2].Replies != 1 {
				t.Fatalf("unexpected conversation counts: %+v", events)
			}
			for i, e := range events {
				if e.Agent != "Antigravity" || e.SourceAgent != src.Agent ||
					e.Provider != "Google 订阅" || e.Model != "gemini-test" ||
					e.Effort != "high" || e.At != 1770000000 || e.Dir != "/tmp/development project" ||
					e.Session != Hash("antigravity", "original-session") || e.ID == "" {
					t.Fatalf("unexpected attribution: %+v", e)
				}
				if i != 0 && (e.Input != 97 || e.Cached != 80 || e.Output != 9 || e.CacheWrite != 7 ||
					!e.ReadKnown || !e.WriteKnown || e.Reasoning != 6 || e.RawTotal != 0 || !e.PlainKnown || e.PlainInput != 10) {
					t.Fatalf("incorrect token buckets: %+v", e)
				}
			}
			if first == nil {
				first = events
			} else if src.Agent == "Antigravity" && !reflect.DeepEqual(first, events) {
				t.Fatal("forked records must have identical IDs and sessions")
			}
			for _, suffix := range []string{"-wal", "-shm", "-journal"} {
				if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
					t.Fatalf("unexpected SQLite sidecar %s", suffix)
				}
			}
		}
	}
}

func TestAntigravityCacheWirePresence(t *testing.T) {
	var zero, missing Event
	antiMessage(antiFixture(2, 0, 3, 1)).tokenBuckets(&zero)
	antiMessage(antiFixture(3, 1)).tokenBuckets(&missing)
	if !zero.PlainKnown || zero.PlainInput != 0 || missing.PlainKnown {
		t.Fatal("missing ordinary input must not be classified as a known zero")
	}
	for _, tc := range []struct {
		tags        []any
		read, write bool
	}{
		{nil, false, false},
		{[]any{4, 0}, false, true},
		{[]any{5, 0}, true, false},
		{[]any{5, 0, 4, 0}, true, true},
		{[]any{5, "wrong-wire-type"}, false, false},
	} {
		var e Event
		usage := append(antiFixture(2, 12, 3, 10, 9, 4, 10, 6), antiFixture(tc.tags...)...)
		antiMessage(usage).tokenBuckets(&e)
		if e.ReadKnown != tc.read || e.WriteKnown != tc.write || e.Cached != 0 ||
			e.CacheWrite != 0 || e.Input != 12 || e.Output != 10 || e.Reasoning != 4 {
			t.Fatalf("wire presence or token totals %+v", e)
		}
	}
}

func TestAntigravityWorkspace(t *testing.T) {
	const x, y = "file:///tmp/x", "file:///tmp/y"
	legacy := antiFixture(1, x, 2, "file:///tmp/git-root")
	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"first", antiFixture(7, x, 7, y), "/tmp/x"},
		{"reversed", antiFixture(7, y, 7, x), "/tmp/y"},
		{"worktree", antiFixture(7, "file:///tmp/.worktrees/%E9%A1%B9%E7%9B%AE%20%231", 7, x), "/tmp/.worktrees/项目 #1"},
		{"invalid extra", antiFixture(7, x, 7, "https://example.org/path"), "/tmp/x"},
		{"prefer current", antiFixture(1, legacy, 7, y), "/tmp/y"},
		{"legacy first", antiFixture(1, legacy, 1, antiFixture(1, y)), "/tmp/x"},
		{"legacy missing uri", antiFixture(1, antiFixture(2, x), 1, antiFixture(1, y)), ""},
		{"legacy remote", antiFixture(1, antiFixture(1, "file://host/path"), 1, legacy), ""},
		{"missing", nil, ""},
		{"empty first", antiFixture(1, legacy, 7, "", 7, y), ""},
		{"wrong wire type", antiFixture(1, legacy, 7, 42, 7, y), ""},
		{"truncated", append(antiFixture(1, legacy), 0x3a, 0xff), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := antiMessage(tc.data).directory(); got != tc.want {
				t.Fatalf("directory() = %q, want %q", got, tc.want)
			}
		})
	}
	for _, uri := range []string{
		"https://example.org/path", "file://host/path", "file://user@/path", "file:////host/path",
		"file:relative", "file:///bad%2", "file:///bad%00", "file:///bad%FF", "file:///bad%0Aline",
	} {
		if got := antiMessage(antiFixture(1, legacy, 7, uri, 7, y)).directory(); got != "" {
			t.Errorf("invalid first URI %q yielded %q", uri, got)
		}
	}
}

func TestAntigravityStepRevisions(t *testing.T) {
	dir := t.TempDir()
	path := antiTestDB(t, dir, "source", 17, antiFixture(7, "file:///tmp/first"))
	// A copied CLI trajectory can be opened through the desktop profile.
	src := Antigravity(t.TempDir())[0]
	var checkpoint Checkpoint
	check := func() {
		t.Helper()
		var got, want []Event
		if err := src.Incremental(path, nil, &checkpoint, func(e Event) { got = append(got, e) }, nil); err != nil {
			t.Fatal(err)
		}
		if err := src.Parse(path, nil, func(e Event) { want = append(want, e) }, nil); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("step replay differs: %+v vs %+v", got, want)
		}
		for _, e := range got {
			if e.Agent != "Antigravity" || e.SourceAgent != "Antigravity CLI" {
				t.Fatalf("lost trajectory source: %+v", e)
			}
		}
	}
	check()
	change := func(query string, values ...any) {
		t.Helper()
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(query, values...); err != nil {
			t.Fatal(err)
		}
		db.Close()
		check()
	}
	change("UPDATE steps SET status=1 WHERE idx=4")
	change("UPDATE gen_metadata SET data=? WHERE rowid=2", antiFixture(2, []byte{4}, 1, antiFixture(4, antiFixture(7, "reply"), 19, "model-new")))
	change("UPDATE steps SET metadata=?,status=3 WHERE idx=4", antiFixture(1, antiFixture(1, 1780000000), 9, antiFixture(2, 17, 3, 10, 7, "reply")))
	change("UPDATE trajectory_metadata_blob SET data=?", antiFixture(7, "file:///tmp/second"))
	change("DELETE FROM steps WHERE idx=2")
	change("INSERT INTO steps VALUES(6,15,3,?)", antiFixture(1, antiFixture(1, 1780000300), 9, antiFixture(2, 9, 3, 1, 7, "new")))
}
