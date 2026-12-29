package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// A transaction that reads and then writes is refused at once, whatever the
// busy timeout, if anybody else wrote in between. That ended whole scans.
func TestAnotherWriterDoesNotEndATransactionThatReadFirst(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "bms.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.sql.ExecContext(ctx, `CREATE TABLE notes (key TEXT, value TEXT)`); err != nil {
		t.Fatal(err)
	}

	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM notes`).Scan(&n); err != nil {
		t.Fatal(err)
	}

	other := make(chan error, 1)
	go func() {
		_, err := db.sql.ExecContext(ctx, `INSERT INTO notes (key, value) VALUES ('theirs', '1')`)
		other <- err
	}()
	// Long enough for the other write to land, if nothing makes it wait.
	time.Sleep(200 * time.Millisecond)

	if _, err := tx.ExecContext(ctx, `INSERT INTO notes (key, value) VALUES ('ours', '1')`); err != nil {
		t.Fatalf("writing after reading: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-other; err != nil {
		t.Fatalf("the other writer: %v", err)
	}
}
