package plexapi_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// A corrected subtitle has to arrive corrected, and under another address:
// Bask remembers its own correction by address and would add it to this one.
func TestACorrectedSubtitleHasItsOwnAddress(t *testing.T) {
	srv, token, db := library(t)
	ctx := context.Background()

	movie := findMovie(t, db, "Arrival")
	parts, err := db.Parts(ctx, movie.ID)
	if err != nil || len(parts) == 0 {
		t.Fatalf("parts = %v (%v)", parts, err)
	}
	path := sidecarPath(t, db, movie.ID)
	if err := os.WriteFile(path, []byte(subtitleText), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceSubtitles(ctx, movie.ID, parts[0].ID, []domain.Subtitle{
		{External: true, StreamIndex: -1, Path: path, Codec: "srt", Language: "eng"},
	}); err != nil {
		t.Fatal(err)
	}

	key := func() string {
		t.Helper()
		item := firstMetadata(t, get(t, srv, token, "/library/metadata/"+itoa(movie.ID)))
		media := item["Media"].([]any)[0].(map[string]any)
		part := media["Part"].([]any)[0].(map[string]any)
		return part["Stream"].([]any)[0].(map[string]any)["key"].(string)
	}
	before := key()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTiming(ctx, parts[0], path, domain.Timing{
		Verdict: domain.TimingWrong, Speed: 1, Delay: 10 * time.Second, Size: info.Size(), ModifiedAt: info.ModTime(),
	}); err != nil {
		t.Fatal(err)
	}
	after := key()
	if after == before {
		t.Fatalf("the corrected text is at the same address, %s", after)
	}
	for ending, want := range map[string]string{
		"":     "00:00:12,000 --> 00:00:15,500",
		".srt": "00:00:12,000 --> 00:00:15,500",
		".vtt": "00:00:12.000 --> 00:00:15.500",
	} {
		if got := text(t, srv, token, after+ending); !strings.Contains(got, want) {
			t.Errorf("%s gave:\n%s", after+ending, got)
		}
	}
}
