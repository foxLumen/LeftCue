package local

import (
	"os"
	"reflect"
	"testing"
	"time"
)

// Opt in with LEFTCUE_AUDIT_DB after a scan. Never open a writer, migrate
// the supplied database or print user rows, identities or directory names.
func TestHourlySnapshotAudit(t *testing.T) {
	path := os.Getenv("LEFTCUE_AUDIT_DB")
	if path == "" {
		t.Skip("set LEFTCUE_AUDIT_DB to a database with a completed scan")
	}
	db, err := openSnapshotReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	ready, dirty, err := hourState(ctx, tx)
	if err != nil || !ready || dirty {
		t.Fatalf("expected a completed scan: ready=%t dirty=%t err=%v", ready, dirty, err)
	}
	// A missing or corrupt projection must not pass by falling back to
	// queryRows on both sides. Check every stored bucket before reading.
	var revision, hours, groups, invalid int64
	if err = tx.QueryRowContext(ctx, `SELECT revision FROM usage_revision`).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	if err = tx.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(n),0),count(*) FILTER (WHERE n IS NULL OR n=0)
		FROM (SELECT json_array_length(CAST(payload AS TEXT)) AS n FROM hourly_rows)`).Scan(&hours, &groups, &invalid); err != nil || invalid != 0 {
		t.Fatalf("invalid hourly buckets=%d err=%v", invalid, err)
	}
	start := time.Now()
	got, err := readHours(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	readTime := time.Since(start)
	start = time.Now()
	want, err := queryRows(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	fullTime := time.Since(start)
	if int64(len(got)) != groups || !reflect.DeepEqual(got, want) {
		t.Fatalf("hourly mismatch: stored=%d read=%d full=%d", groups, len(got), len(want))
	}
	agents, providers := map[string]bool{}, map[string]bool{}
	var calls, tokens int64
	for _, r := range want {
		agents[r.Agent], providers[r.Provider] = true, true
		calls += r.Calls
		tokens += r.Total
	}
	t.Logf("revision=%d hours=%d groups=%d agents=%d providers=%d calls=%d tokens=%d read=%v full=%v",
		revision, hours, groups, len(agents), len(providers), calls, tokens, readTime, fullTime)
}
