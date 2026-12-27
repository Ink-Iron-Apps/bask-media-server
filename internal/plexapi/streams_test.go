package plexapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/plexapi"
	"github.com/inknironapps/bask-media-server/internal/store"
)

// withStreams scans a film again, now that somebody looked inside the file.
func withStreams(t *testing.T, db *store.DB, title string, streams []domain.Stream) (item, part int64) {
	t.Helper()
	ctx := context.Background()
	movie := findMovie(t, db, title)
	parts, err := db.Parts(ctx, movie.ID)
	if err != nil || len(parts) == 0 {
		t.Fatalf("parts = %v (%v)", parts, err)
	}
	writer := db.NewWriter(1)
	defer writer.Rollback()
	if err := writer.AddAll(ctx, []store.Found{{
		SectionID: movie.SectionID, Kind: domain.KindMovie, Title: movie.Title, Year: movie.Year,
		Path: parts[0].Path, Size: parts[0].Size, Container: parts[0].Container, ModifiedAt: parts[0].ModifiedAt,
		Streams: streams,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return movie.ID, parts[0].ID
}

func mediaOf(t *testing.T, srv *plexapi.Server, token string, itemID int64) (map[string]any, []map[string]any) {
	t.Helper()
	item := firstMetadata(t, get(t, srv, token, "/library/metadata/"+itoa(itemID)))
	media := item["Media"].([]any)[0].(map[string]any)
	raw, _ := media["Part"].([]any)[0].(map[string]any)["Stream"].([]any)
	streams := make([]map[string]any, 0, len(raw))
	for _, one := range raw {
		streams = append(streams, one.(map[string]any))
	}
	return media, streams
}

func selectedSound(streams []map[string]any) []string {
	var out []string
	for _, stream := range streams {
		if stream["streamType"] == 2.0 && stream["selected"] == true {
			out = append(out, stream["displayTitle"].(string))
		}
	}
	return out
}

func TestTheSoundInAFileCanBeListedAndChosen(t *testing.T) {
	srv, token, db := library(t)
	ctx := context.Background()
	inside := []domain.Stream{
		{Index: 0, Video: true, Codec: "hevc", Width: 3840, Height: 1600, BitDepth: 10, FrameRate: 23.976, ColorTransfer: "smpte2084"},
		{Index: 1, Codec: "ac3", Language: "fre", Channels: 6},
		{Index: 2, Codec: "dts", Language: "eng", Channels: 8, Default: true},
		{Index: 3, Codec: "aac", Language: "eng", Channels: 2, Title: "Commentary"},
	}
	item, part := withStreams(t, db, "Arrival", inside)

	media, streams := mediaOf(t, srv, token, item)
	if media["videoResolution"] != "4k" || media["videoCodec"] != "hevc" || media["audioCodec"] != "dca" {
		t.Errorf("the version is described as %v", media)
	}
	// The fifth is the subtitle beside the film.
	if len(streams) != 5 || streams[0]["displayTitle"] != "4K HDR10 HEVC" || streams[0]["colorTrc"] != "smpte2084" {
		t.Fatalf("streams = %v", streams)
	}
	if got := streams[3]["extendedDisplayTitle"]; got != "Commentary (English AAC Stereo)" {
		t.Errorf("the commentary is called %q", got)
	}
	if got := selectedSound(streams); len(got) != 1 || got[0] != "English (DTS 7.1)" {
		t.Errorf("before anybody chose, selected = %v, want the file's default", got)
	}

	french := int64(streams[1]["id"].(float64))
	path := "/library/parts/" + itoa(part) + "?allParts=1&audioStreamID="
	if code := put(t, srv, token, path+itoa(french)); code != http.StatusOK {
		t.Fatalf("choosing answered %d", code)
	}
	withStreams(t, db, "Arrival", inside)
	_, streams = mediaOf(t, srv, token, item)
	if got := selectedSound(streams); len(got) != 1 || got[0] != "French (AC3 5.1)" {
		t.Errorf("after a rescan selected = %v, want the one chosen", got)
	}

	other, err := db.CreateUser(ctx, "guest", false)
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := db.Streams(ctx, other.ID, []int64{item})
	if err != nil {
		t.Fatal(err)
	}
	if !theirs[item][2].Selected || theirs[item][1].Selected {
		t.Error("another account hears this one's choice")
	}

	// The picture is not a sound, and neither is a stream of another file.
	_, elsewhere := withStreams(t, db, "The Martian", inside)
	video := int64(streams[0]["id"].(float64))
	for _, bad := range []string{
		path + itoa(video),
		"/library/parts/" + itoa(elsewhere) + "?audioStreamID=" + itoa(french),
		path + itoa(video) + "&subtitleStreamID=0",
	} {
		if code := put(t, srv, token, bad); code != http.StatusNotFound {
			t.Errorf("PUT %s = %d, want 404", bad, code)
		}
	}

	// The file was replaced by one without that language.
	withStreams(t, db, "Arrival", []domain.Stream{inside[0], {Index: 2, Codec: "aac", Language: "eng", Channels: 2}})
	_, streams = mediaOf(t, srv, token, item)
	if got := selectedSound(streams); len(got) != 1 || got[0] != "English (AAC Stereo)" {
		t.Errorf("with the chosen one gone selected = %v", got)
	}
}
