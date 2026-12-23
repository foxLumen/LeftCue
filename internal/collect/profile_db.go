package collect

import (
	"context"
	"database/sql"
	"net/url"
	"os"

	_ "modernc.org/sqlite"
)

// Immutable SQLite sees only the main file. A newer write log may already
// contain a different login. Never open these sidecars, wait for a checkpoint.
func profileCheckpointed(path string, fi os.FileInfo) bool {
	for _, suffix := range []string{"-wal", "-journal"} {
		log, err := os.Lstat(path + suffix)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !log.Mode().IsRegular() || (log.Size() > 0 && !log.ModTime().Before(fi.ModTime())) {
			return false
		}
	}
	return true
}

func openProfileDB(ctx context.Context, path string) *sql.DB {
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1&_pragma=trusted_schema(OFF)&_pragma=query_only(ON)&_pragma=temp_store(MEMORY)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil
	}

	db.SetMaxOpenConns(1)
	// Ignore views and virtual tables that could redirect the key lookup.
	var table string
	if err := db.QueryRowContext(ctx, "SELECT type FROM pragma_table_list WHERE schema='main' AND name='ItemTable'").Scan(&table); err != nil || table != "table" {
		db.Close()
		return nil
	}
	return db
}
