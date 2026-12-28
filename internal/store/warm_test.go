package store_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/store"
)

func TestWarmingReadsWhatIsThere(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bms.db")
	if read, _ := store.Warm(context.Background(), path); read != 0 {
		t.Errorf("read %d bytes of nothing", read)
	}
	for name, size := range map[string]int{path: 3 << 20, path + "-wal": 100} {
		if err := os.WriteFile(name, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if read, _ := store.Warm(context.Background(), path); read != 3<<20+100 {
		t.Errorf("read %d bytes", read)
	}
}
