package store

import (
	"context"
	"os"
	"time"
)

const (
	warmTime  = 15 * time.Second
	warmBytes = 1 << 30
)

// Warm reads the database from end to end, so that the system has it in
// memory by the time anybody asks something.
//
// SQLite reads a page here and a page there, which a hard disk answers a
// hundred times a second. The first home screen after a restart took longer
// than a client waits, on a file the same disk reads through in two seconds.
// Given up on after a while, and never a reason not to start.
func Warm(ctx context.Context, path string) (int64, time.Duration) {
	started := time.Now()
	var read int64
	buffer := make([]byte, 1<<20)
	for _, name := range []string{path, path + "-wal"} {
		file, err := os.Open(name)
		if err != nil {
			continue
		}
		for read < warmBytes && time.Since(started) < warmTime && ctx.Err() == nil {
			n, err := file.Read(buffer)
			read += int64(n)
			if err != nil {
				break
			}
		}
		file.Close()
	}
	return read, time.Since(started)
}
