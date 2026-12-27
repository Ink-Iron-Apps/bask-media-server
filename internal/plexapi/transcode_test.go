package plexapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/ffprobe"
	"github.com/inknironapps/bask-media-server/internal/nowplaying"
	"github.com/inknironapps/bask-media-server/internal/plexapi"
	"github.com/inknironapps/bask-media-server/internal/transcode"
)

const (
	forThePlayer = "add-settings(DirectPlayStreamSelection=true)" +
		"+add-limitation(scope=videoCodec&scopeName=*&type=upperBound&name=video.bitrate&value=2000&replace=true)" +
		"+add-transcode-target(type=videoProfile&context=streaming&protocol=hls&container=mp4&videoCodec=hevc%2Ch264&audioCodec=aac%2Cac3%2Ceac3%2Cmp3)" +
		"+add-transcode-target(type=subtitleProfile&context=streaming&protocol=hls&container=webvtt&subtitleCodec=webvtt)"
	forAChromecast = "add-transcode-target(type=videoProfile&context=streaming&protocol=hls&container=mpegts&videoCodec=h264&audioCodec=aac)" +
		"+add-limitation(scope=videoAudioCodec&scopeName=aac&type=upperBound&name=audio.channels&value=2&replace=true)"
)

// cinema is a server that can convert, with one real film in it: a wide
// picture, French in Dolby Digital 5.1 first and English in stereo second.
type cinema struct {
	*testing.T
	srv     *plexapi.Server
	token   string
	manager *transcode.Manager
	film    int64
	part    int64
}

func newCinema(t *testing.T) *cinema {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	prober, err := ffprobe.New("")
	if err != nil {
		t.Skip("no ffprobe")
	}
	srv, token, db := library(t)
	parts, err := db.Parts(context.Background(), findMovie(t, db, "Arrival").ID)
	if err != nil || len(parts) == 0 {
		t.Fatalf("parts = %v (%v)", parts, err)
	}
	if out, err := exec.Command(ffmpeg, "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=640x266:rate=12:duration=13",
		"-f", "lavfi", "-i", "anullsrc=channel_layout=5.1:duration=13",
		"-f", "lavfi", "-i", "sine=duration=13",
		"-map", "0", "-map", "1", "-map", "2", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a:0", "ac3", "-c:a:1", "aac", "-ac:a:1", "2",
		"-metadata:s:a:0", "language=fre", "-metadata:s:a:1", "language=eng", parts[0].Path).CombinedOutput(); err != nil {
		t.Skipf("could not render a film: %v: %s", err, out)
	}
	film, part := withStreams(t, db, "Arrival", []domain.Stream{
		{Index: 0, Video: true, Codec: "h264", Width: 640, Height: 266},
		{Index: 1, Codec: "ac3", Language: "fre", Channels: 6, Default: true},
		{Index: 2, Codec: "aac", Language: "eng", Channels: 2},
	})
	manager, err := transcode.New(transcode.Options{
		FFmpeg: ffmpeg, Root: filepath.Join(t.TempDir(), "sessions"), Accel: "off",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Shutdown)
	srv.Prober, srv.Transcoder = prober, manager
	srv.Playing = nowplaying.New(nowplaying.Options{Transcoder: manager})
	return &cinema{T: t, srv: srv, token: token, manager: manager, film: film, part: part}
}

// ask makes a request with nothing but its address, as a player does.
func (c *cinema) ask(path, token string) *httptest.ResponseRecorder {
	c.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("X-Plex-Token", token)
	}
	rec := httptest.NewRecorder()
	c.srv.Handler().ServeHTTP(rec, req)
	return rec
}

func (c *cinema) wish(profile string, more ...string) string {
	q := url.Values{
		"path": {"/library/metadata/" + itoa(c.film)}, "mediaIndex": {"0"}, "partIndex": {"0"},
		"protocol": {"hls"}, "directPlay": {"0"}, "subtitles": {"none"}, "session": {"abc"},
		"X-Plex-Client-Identifier": {"phone"}, "X-Plex-Client-Profile-Extra": {profile},
		"X-Plex-Token": {c.token},
	}
	for i := 0; i+1 < len(more); i += 2 {
		q.Set(more[i], more[i+1])
	}
	return "?" + q.Encode()
}

func (c *cinema) decision(query string) (map[string]any, map[string]any) {
	c.Helper()
	rec := c.ask("/video/:/transcode/universal/decision"+query, "")
	if rec.Code != http.StatusOK {
		c.Fatalf("decision answered %d: %s", rec.Code, rec.Body)
	}
	var body map[string]map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		c.Fatal(err)
	}
	answer := body["MediaContainer"]
	return answer, answer["Metadata"].([]any)[0].(map[string]any)["Media"].([]any)[0].(map[string]any)
}

// follow is a player: it opens the address, and then only what that names.
func (c *cinema) follow(query string) (segments []string) {
	c.Helper()
	const base = "/video/:/transcode/universal/"
	master := c.ask(base+"start.m3u8"+query, "")
	if master.Code != http.StatusOK || master.Header().Get("Access-Control-Allow-Origin") != "*" {
		c.Fatalf("start answered %d: %s", master.Code, master.Body)
	}
	lines := strings.Fields(master.Body.String())
	index := base + lines[len(lines)-1]
	list := c.ask(index, "")
	if list.Code != http.StatusOK {
		c.Fatalf("the playlist answered %d: %s", list.Code, list.Body)
	}
	dir := index[:strings.Index(index, "index.m3u8")]
	for _, line := range strings.Split(list.Body.String(), "\n") {
		if _, uri, found := strings.Cut(line, `URI="`); found {
			line = strings.TrimSuffix(uri, `"`)
		} else if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		segments = append(segments, dir+line)
	}
	return segments
}

// play fetches some of those addresses and measures what they add up to.
func (c *cinema) play(addresses ...string) ffprobe.Info {
	c.Helper()
	var film []byte
	for _, address := range addresses {
		rec := c.ask(address, "")
		if rec.Code != http.StatusOK {
			c.Fatalf("%s answered %d: %s", address, rec.Code, rec.Body)
		}
		film = append(film, rec.Body.Bytes()...)
	}
	path := filepath.Join(c.TempDir(), "played")
	if err := os.WriteFile(path, film, 0o600); err != nil {
		c.Fatal(err)
	}
	info, err := c.srv.Prober.Probe(context.Background(), path)
	if err != nil {
		c.Fatal(err)
	}
	return info
}

func TestAPlayerCanAskForASmallerPicture(t *testing.T) {
	c := newCinema(t)
	query := c.wish(forThePlayer, "videoResolution", "320x240")
	answer, version := c.decision(query)
	if answer["generalDecisionCode"] != 1001.0 || answer["transcodeDecisionCode"] != 1001.0 {
		t.Errorf("the decision is %v", answer)
	}
	if version["container"] != "mp4" || version["selected"] != true {
		t.Errorf("the version is %v", version)
	}
	if text, _ := answer["generalDecisionText"].(string); !strings.Contains(text, "bitrate") {
		t.Errorf("the reason given is %q", text)
	}
	if c.manager.Sessions() != 0 {
		t.Error("asking what would happen started an encoder")
	}

	segments := c.follow(query)
	if len(segments) != 5 {
		t.Fatalf("thirteen seconds came as %v", segments)
	}
	// Straight to the end, as somebody dragging the bar there does.
	info := c.play(segments[0], segments[3])
	video, audio := info.Video(), info.Audio()
	if video.Codec != "h264" || video.Width != 318 || video.Height != 132 {
		t.Errorf("the picture is %+v", video)
	}
	if audio.Codec != "ac3" || audio.Channels != 6 {
		t.Errorf("the sound is %+v, want the first carried over untouched", audio)
	}
}

func TestAChromecastGetsWhatItCanDecode(t *testing.T) {
	c := newCinema(t)
	query := c.wish(forAChromecast)
	if _, version := c.decision(query); version["container"] != "mpegts" {
		t.Errorf("the version is %v", version)
	}
	segments := c.follow(query)
	if len(segments) != 4 || !strings.Contains(segments[0], ".ts?") {
		t.Fatalf("segments = %v", segments)
	}
	if got := c.ask(segments[1], "").Header().Get("Content-Type"); got != "video/mp2t" {
		t.Errorf("a segment is served as %q", got)
	}
	info := c.play(segments[0], segments[1])
	if audio := info.Audio(); audio.Codec != "aac" || audio.Channels != 2 {
		t.Errorf("the sound is %+v, want stereo AAC", audio)
	}
	if video := info.Video(); video.Width != 640 || video.Height != 266 {
		t.Errorf("the picture is %+v, want it left at its size", video)
	}
}

func TestTheSoundConvertedIsTheOneChosen(t *testing.T) {
	c := newCinema(t)
	_, streams := mediaOf(t, c.srv, c.token, c.film)
	english := itoa(int64(streams[2]["id"].(float64)))

	info := c.play(c.follow(c.wish(forThePlayer, "audioStreamID", english))[:2]...)
	if audio := info.Audio(); audio.Codec != "aac" || audio.Channels != 2 {
		t.Errorf("named in the request, the sound is %+v", audio)
	}
	if code := put(t, c.srv, c.token, "/library/parts/"+itoa(c.part)+"?audioStreamID="+english); code != http.StatusOK {
		t.Fatalf("choosing answered %d", code)
	}
	info = c.play(c.follow(c.wish(forThePlayer))[:2]...)
	if audio := info.Audio(); audio.Codec != "aac" {
		t.Errorf("chosen beforehand, the sound is %+v", audio)
	}
}

func TestAClientThatWouldTakeTheFileIsToldTo(t *testing.T) {
	c := newCinema(t)
	answer, version := c.decision(c.wish(forThePlayer, "directPlay", "1"))
	if answer["generalDecisionCode"] != 1000.0 || version["container"] != "mkv" {
		t.Errorf("the decision is %v", answer)
	}
}

func TestChangingQualityReplacesTheEncoder(t *testing.T) {
	c := newCinema(t)
	old := c.follow(c.wish(forThePlayer))
	c.follow(c.wish(forThePlayer))
	if got := c.manager.Sessions(); got != 1 {
		t.Fatalf("opening the same stream twice made %d sessions", got)
	}
	c.follow(c.wish(forThePlayer, "videoResolution", "320x240"))
	if got := c.manager.Sessions(); got != 1 {
		t.Errorf("after a change of quality %d are running", got)
	}
	if rec := c.ask(old[1], ""); rec.Code != http.StatusGone {
		t.Errorf("the old stream answered %d", rec.Code)
	}
}

func TestStoppingFreesTheEncoder(t *testing.T) {
	c := newCinema(t)
	c.follow(c.wish(forThePlayer))
	timeline := "/:/timeline?ratingKey=" + itoa(c.film) + "&time=1000&duration=13000&X-Plex-Client-Identifier=phone&state="
	c.ask(timeline+"playing", c.token)
	if playing := c.srv.Playing.List(); len(playing) != 1 || playing[0].Mode != "transcode" {
		t.Errorf("shown as %+v, want one conversion", playing)
	}
	c.ask(timeline+"stopped", c.token)
	if got := c.manager.Sessions(); got != 0 {
		t.Errorf("%d still running after the viewer stopped", got)
	}
}

func TestAnotherAccountCannotReachAConversion(t *testing.T) {
	c := newCinema(t)
	ctx := context.Background()
	guest, err := c.srv.Store.CreateUser(ctx, "guest", false)
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := c.srv.Store.IssueToken(ctx, guest.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	segment := c.follow(c.wish(forThePlayer))[1]
	if rec := c.ask(segment, theirs); rec.Code == http.StatusOK {
		t.Error("somebody else was handed a segment")
	}
	c.ask("/video/:/transcode/universal/stop?session=abc", theirs)
	if got := c.manager.Sessions(); got != 1 {
		t.Error("somebody else stopped it")
	}
	bare, _, _ := strings.Cut(segment, "?")
	if rec := c.ask(bare, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("without a token a segment answered %d", rec.Code)
	}
}

func TestAServerWithNoFFmpegSaysSo(t *testing.T) {
	srv, token, db := library(t)
	if root := get(t, srv, token, "/"); root["transcoderVideo"] != false {
		t.Errorf("the server says %v", root["transcoderVideo"])
	}
	path := "/video/:/transcode/universal/decision?path=/library/metadata/" + itoa(findMovie(t, db, "Arrival").ID)
	if answer := get(t, srv, token, path); answer["generalDecisionCode"] != 2000.0 {
		t.Errorf("the decision is %v", answer)
	}
}
