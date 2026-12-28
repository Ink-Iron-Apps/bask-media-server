package subtitles

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

func TestRetime(t *testing.T) {
	later := domain.Timing{Verdict: domain.TimingWrong, Speed: 1, Delay: 2500 * time.Millisecond}
	for _, test := range []struct {
		name       string
		format     Format
		timing     domain.Timing
		body, want string
	}{
		{"SubRip", SRT, later, "1\r\n00:59:58,000 --> 01:00:00,250\r\nAt 00:00:01 sharp.\r\n",
			"1\r\n01:00:00,500 --> 01:00:02,750\r\nAt 00:00:01 sharp.\r\n"},
		{"WebVTT keeps its cue settings", VTT, later, "WEBVTT\n\n00:01.000 --> 00:02.000 line:10%\nHi.\n",
			"WEBVTT\n\n00:00:03.500 --> 00:00:04.500 line:10%\nHi.\n"},
		{"ASS keeps its styling", ASS, later, "Dialogue: 0,0:00:01.00,0:00:02.00,Default,,0,0,0,,{\\i1}Hi, you\n",
			"Dialogue: 0,0:00:03.50,0:00:04.50,Default,,0,0,0,,{\\i1}Hi, you\n"},
		{"nothing before the start", SRT, domain.Timing{Speed: 1, Delay: -2 * time.Second},
			"00:00:01,000 --> 00:00:03,000\n", "00:00:00,000 --> 00:00:01,000\n"},
		{"another speed", SRT, domain.Timing{Speed: 1.25, Delay: time.Second},
			"00:00:10,000 --> 00:00:20,000\n", "00:00:09,000 --> 00:00:17,000\n"},
	} {
		if got := string(Retime([]byte(test.body), test.format, test.timing)); got != test.want {
			t.Errorf("%s:\n got %q\nwant %q", test.name, got, test.want)
		}
	}
}

func TestOnlyTheFileThatWasMeasuredIsCorrected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "film.srt")
	if err := os.WriteFile(path, []byte("1\n00:00:01,000 --> 00:00:02,000\nHi.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	sub := domain.Subtitle{External: true, Path: path, Codec: "srt", Timing: domain.Timing{
		Verdict: domain.TimingWrong, Speed: 1, Delay: 3 * time.Second, Size: info.Size(), ModifiedAt: info.ModTime(),
	}}
	served := func(sub domain.Subtitle) string {
		t.Helper()
		body, _, err := (&Converter{}).Text(context.Background(), sub, SRT)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	if got := served(sub); !strings.Contains(got, "00:00:04,000 --> 00:00:05,000") {
		t.Errorf("not corrected:\n%s", got)
	}
	if burn := BurnIn([]domain.Subtitle{sub}, sub); burn.Delay != 3*time.Second || burn.Speed != 1 {
		t.Errorf("drawn into the picture at %+v", burn)
	}

	refused := sub
	refused.Timing.Refused = true
	replaced := sub
	replaced.Timing.Size++
	for name, sub := range map[string]domain.Subtitle{"refused": refused, "replaced": replaced} {
		if got := served(sub); !strings.Contains(got, "00:00:01,000 --> 00:00:02,000") {
			t.Errorf("%s, and corrected all the same:\n%s", name, got)
		}
		if burn := BurnIn([]domain.Subtitle{sub}, sub); burn.Speed != 0 {
			t.Errorf("%s, and drawn moved: %+v", name, burn)
		}
	}
}
