package transcode_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/ffprobe"
	"github.com/inknironapps/bask-media-server/internal/playback"
	"github.com/inknironapps/bask-media-server/internal/transcode"
)

// filterFor is the filter chain an accelerator is given for a plan.
func filterFor(t *testing.T, accel string, plan playback.Plan) string {
	t.Helper()
	ffmpeg, args := recordingFFmpeg(t)
	m := manager(t, ffmpeg, func(o *transcode.Options) { o.Accel = accel })
	plan.Mode, plan.VideoCodec, plan.AudioCodec = playback.ModeTranscode, "h264", "copy"
	if _, err := m.Start(transcode.Request{Key: "k", Path: "/film.mkv", Plan: plan, Duration: time.Hour}); err != nil {
		t.Fatal(err)
	}
	_, after, _ := strings.Cut(args(), " -vf ")
	filter, _, _ := strings.Cut(after, " -")
	return filter
}

// The hardware that encodes H.264 refuses ten bits, which is what most HEVC
// films have, and it does so with an error about there being no device.
func TestHardwareIsAlwaysHandedEightBits(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("names the Linux accelerators")
	}
	for _, c := range []struct {
		accel  string
		height int
		want   string
	}{
		{"nvenc", 0, "format=nv12"},
		{"nvenc", 720, "scale=-2:720,format=nv12"},
		{"vaapi", 0, "format=nv12,hwupload"},
		{"vaapi", 720, "format=nv12,hwupload,scale_vaapi=-2:720"},
	} {
		if got := filterFor(t, c.accel, playback.Plan{Height: c.height}); got != c.want {
			t.Errorf("%s at %d is given %q, want %q", c.accel, c.height, got, c.want)
		}
	}
}

func TestTheRangeIsBroughtDownBeforeTheDeviceSeesIt(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("names a Linux accelerator")
	}
	got := filterFor(t, "vaapi", playback.Plan{Height: 1080, HDR: true})
	if !strings.HasPrefix(got, "scale=-2:1080,zscale=") || !strings.Contains(got, "tonemap=") ||
		!strings.HasSuffix(got, ",format=nv12,hwupload") {
		t.Errorf("the chain is %q", got)
	}
}

func TestAHighDynamicRangeFilmComesOutInOrdinaryColours(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	prober, err := ffprobe.New("")
	if err != nil {
		t.Skip("no ffprobe")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	source := filepath.Join(t.TempDir(), "hdr.mkv")
	if out, err := exec.Command(ffmpeg, "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=12:duration=6",
		"-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p10le",
		"-x265-params", "log-level=error:colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc", source).CombinedOutput(); err != nil {
		t.Skipf("could not render a sample: %v: %s", err, out)
	}
	info, err := prober.Probe(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	plan := playback.Decide(info, "mkv", playback.Capabilities{Video: []string{"h264"}})
	if !plan.HDR {
		t.Fatalf("the plan does not know: %+v", plan)
	}

	session, err := manager(t, ffmpeg).Start(transcode.Request{Key: "hdr", Path: source, Plan: plan, Duration: info.Duration})
	if err != nil {
		t.Fatal(err)
	}
	var film []byte
	for _, name := range []string{"init.mp4", "seg00000.m4s"} {
		path, err := session.Segment(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		piece, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		film = append(film, piece...)
	}
	played := filepath.Join(t.TempDir(), "played.mp4")
	if err := os.WriteFile(played, film, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err = prober.Probe(ctx, played)
	if err != nil {
		t.Fatal(err)
	}
	if video := info.Video(); video.ColorTransfer != "bt709" || video.ColorPrimaries != "bt709" || video.BitDepth != 8 {
		t.Errorf("came out as %+v", video)
	}
}
