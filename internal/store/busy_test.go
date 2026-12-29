package store

import (
	"context"
	"path/filepath"
	"testing"
)

// A subtitle check runs for hours beside scans that write in batches. Every
// connection has to wait out a slow batch rather than give up on it.
func TestEveryConnectionWaitsForASlowWriter(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "bms.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for i := range 4 {
		conn, err := db.sql.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		var wait int
		if err := conn.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&wait); err != nil {
			t.Fatal(err)
		}
		if wait < 30_000 {
			t.Errorf("connection %d waits %d ms for the write lock, want at least 30000", i, wait)
		}
	}
}
