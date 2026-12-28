package subsync

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/ffprobe"
	"github.com/inknironapps/bask-media-server/internal/scan"
	"github.com/inknironapps/bask-media-server/internal/store"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

const filmLength = 100 * time.Minute

// script is when somebody speaks in an invented film.
func script(seed uint64) []Cue {
	random := rand.New(rand.NewPCG(seed, 1))
	var out []Cue
	for at := 30 * time.Second; at < filmLength; {
		length := time.Duration(1000+random.IntN(3000)) * time.Millisecond
		out = append(out, Cue{at, at + length})
		at += length + time.Duration(300+random.IntN(6000))*time.Millisecond
	}
	return out
}

// film is the sound of a script: a tone under speech whose level moves with
// every syllable, over a steady hum that is louder than it.
func film(spoken []Cue) []Profile {
	stretch := StretchFor(filmLength)
	var out []Profile
	for _, place := range places {
		start := time.Duration(float64(filmLength) * place)
		var pcm bytes.Buffer
		cue := 0
		for i := range int(stretch.Seconds() * SampleRate) {
			at := start + time.Duration(i)*time.Second/SampleRate
			for cue < len(spoken) && spoken[cue].End < at {
				cue++
			}
			second := at.Seconds()
			value := 0.05 * math.Sin(2*math.Pi*120*second)
			level := 0.002
			if cue < len(spoken) && spoken[cue].Start <= at {
				level = 0.01 + 0.2*math.Pow(math.Sin(2*math.Pi*2.2*second), 2)
			}
			value += level * math.Sin(2*math.Pi*900*second)
			_ = binary.Write(&pcm, binary.LittleEndian, int16(value*32767))
		}
		profile, err := ReadProfile(&pcm, start, stretch)
		if err != nil {
			panic(err)
		}
		out = append(out, profile)
	}
	return out
}

func moved(cues []Cue, speed float64, delay time.Duration) []Cue {
	out := make([]Cue, len(cues))
	for i, cue := range cues {
		// What a file has to say for this correction to be the right one.
		back := func(at time.Duration) time.Duration { return time.Duration(float64(at-delay) * speed) }
		out[i] = Cue{back(cue.Start), back(cue.End)}
	}
	return out
}

func TestAlign(t *testing.T) {
	spoken := script(1)
	heard := film(spoken)
	// Captions come up a little before the voice.
	inTime := moved(spoken, 1, -customaryLead)

	if got := Align(heard, inTime); got.Verdict != domain.TimingRight {
		t.Errorf("a file that is in time was called %+v", got)
	}
	if got := Align(heard, script(99)); got.Corrects() || got.Verdict == domain.TimingRight {
		t.Errorf("the subtitle of another film was called %+v", got)
	}
	if got := Align(heard[:1], inTime); got.Verdict != domain.TimingUnsure {
		t.Errorf("one stretch was enough for %+v", got)
	}

	for _, want := range []domain.Timing{
		{Speed: 1, Delay: 12 * time.Second},
		{Speed: 1, Delay: -45 * time.Second},
		{Speed: 25 / 23.976},
		{Speed: 23.976 / 25, Delay: 3 * time.Second},
	} {
		got := Align(heard, moved(inTime, want.Speed, want.Delay))
		if got.Verdict != domain.TimingWrong || got.Speed != want.Speed || (got.Delay-want.Delay).Abs() > 300*time.Millisecond {
			t.Errorf("out by %v at %.4f, measured %+v", want.Delay, want.Speed, got)
		}
	}
}

func TestSpokenCues(t *testing.T) {
	srt := "\ufeff1\r\n00:00:01,000 --> 00:00:02,500\r\n<i>Hello.</i>\r\n\r\n" +
		"2\r\n00:00:02,400 --> 00:00:04,000\r\nTwo lines\r\nof it.\r\n\r\n" +
		"3\r\n00:00:10,000 --> 00:00:12,000\r\n[door slams]\r\n\r\n" +
		"4\r\n00:01:00,000 --> 00:01:30,000\r\n(sighs) Well.\r\n"
	got := SpokenCues([]byte(srt))
	want := []Cue{{time.Second, 4 * time.Second}, {time.Minute, time.Minute + longestLine}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("SubRip gave %v, want %v", got, want)
	}

	ass := "[Events]\nDialogue: 0,0:00:01.50,0:00:03.00,Default,,0,0,0,,Yes, {\\i1}you{\\i0}, there\n" +
		"Comment: 0,0:00:05.00,0:00:06.00,Default,,0,0,0,,not shown\n" +
		"Dialogue: 0,0:00:07.00,0:00:08.00,Sign,,0,0,0,,{\\pos(1,2)}\n"
	if got := SpokenCues([]byte(ass)); fmt.Sprint(got) != fmt.Sprint([]Cue{{1500 * time.Millisecond, 3 * time.Second}}) {
		t.Errorf("ASS gave %v", got)
	}
}

// ear plays the sound of an invented film, and counts how often it is asked.
type ear struct {
	heard  []Profile
	err    error
	listen int
}

func (e *ear) Listen(context.Context, string, time.Duration) ([]Profile, error) {
	e.listen++
	return e.heard, e.err
}

func srt(cues []Cue) string {
	var out strings.Builder
	clock := func(at time.Duration) string {
		ms := max(at.Milliseconds(), 0)
		return fmt.Sprintf("%02d:%02d:%02d,%03d", ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
	}
	for i, cue := range cues {
		fmt.Fprintf(&out, "%d\n%s --> %s\nWords.\n\n", i+1, clock(cue.Start), clock(cue.End))
	}
	return out.String()
}

func TestTheLibraryIsCheckedOnce(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "bms.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	spoken := script(1)
	video := filepath.Join(dir, "Film (2020).mkv")
	late, other := filepath.Join(dir, "Film (2020).en.srt"), filepath.Join(dir, "Film (2020).fr.srt")
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(video, "film")
	write(late, srt(moved(spoken, 1, 10*time.Second)))
	write(other, srt(script(99)))

	item, part := addFilm(t, db, dir, video)
	if err := db.ReplaceSubtitles(ctx, item, part, []domain.Subtitle{
		{External: true, StreamIndex: -1, Path: late, Codec: "subrip", Language: "eng"},
		{External: true, StreamIndex: -1, Path: other, Codec: "subrip", Language: "eng"},
		{StreamIndex: 2, Path: video, Codec: "subrip", Language: "eng"},
	}); err != nil {
		t.Fatal(err)
	}

	counts := func() store.TimingCounts {
		t.Helper()
		got, err := db.TimingCounts(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := counts(); got.Waiting != 2 {
		t.Fatalf("before: %+v, want the two files beside the film waiting", got)
	}

	ears := &ear{err: context.DeadlineExceeded}
	checker := &Checker{DB: db, Ear: ears}
	run := func() Result {
		t.Helper()
		result, err := checker.Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if got := run(); got.Checked != 0 || counts().Waiting != 2 {
		t.Errorf("a disk that was too slow counted as an answer: %+v", got)
	}

	ears.err, ears.listen, ears.heard = nil, 0, film(spoken)
	if got := run(); got.Checked != 2 || got.Moved != 1 {
		t.Errorf("first pass: %+v", got)
	}
	if ears.listen != 1 {
		t.Errorf("listened %d times to one film", ears.listen)
	}
	if got := run(); got.Checked != 0 || ears.listen != 1 {
		t.Errorf("a second pass did it again: %+v", got)
	}

	wrong, err := db.TimedSubtitles(ctx, domain.TimingWrong, 10)
	if err != nil || len(wrong) != 1 || wrong[0].Path != late || wrong[0].Title != "Film" {
		t.Fatalf("corrected = %+v (%v)", wrong, err)
	}

	// A scan rewrites the rows; the answers are about the files.
	if err := db.ReplaceSubtitles(ctx, item, part, []domain.Subtitle{
		{External: true, StreamIndex: -1, Path: late, Codec: "subrip", Language: "eng"},
	}); err != nil {
		t.Fatal(err)
	}
	if got := counts(); got.Wrong != 1 || got.Waiting != 0 {
		t.Errorf("after a scan: %+v", got)
	}

	// Another file under the same name is asked about again, and whatever
	// somebody said of the old one does not hold.
	if err := db.RefuseTiming(ctx, wrong[0].ID, true); err != nil {
		t.Fatal(err)
	}
	write(late, srt(moved(spoken, 1, -20*time.Second)))
	if got := run(); got.Moved != 1 {
		t.Errorf("a replaced file: %+v", got)
	}
	subs, err := db.Subtitles(ctx, []int64{item})
	if err != nil {
		t.Fatal(err)
	}
	if timing := subs[item][0].Timing; !timing.Corrects() || timing.Delay > -19*time.Second {
		t.Errorf("the replaced file is corrected by %+v", timing)
	}
	if err := db.RefuseTiming(ctx, 12345, true); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("refusing nothing: %v", err)
	}
}

// lengthOf gives every film the same runtime.
type lengthOf time.Duration

func (l lengthOf) Probe(context.Context, string) (ffprobe.Info, error) {
	return ffprobe.Info{Duration: time.Duration(l)}, nil
}

// addFilm scans a folder holding one film.
func addFilm(t *testing.T, db *store.DB, root, video string) (item, part int64) {
	t.Helper()
	ctx := context.Background()
	section, err := db.CreateSection(ctx, "Movies", domain.SectionMovies, []string{root})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&scan.Scanner{DB: db, Workers: 1, Prober: lengthOf(filmLength)}).Section(ctx, *section); err != nil {
		t.Fatal(err)
	}
	films, _, err := db.SectionItems(ctx, section.ID, domain.KindMovie, store.Page{})
	if err != nil || len(films) != 1 {
		t.Fatalf("films = %v (%v)", films, err)
	}
	parts, err := db.Parts(ctx, films[0].ID)
	if err != nil || len(parts) != 1 || parts[0].Path != video {
		t.Fatalf("parts = %v (%v)", parts, err)
	}
	return films[0].ID, parts[0].ID
}

// The real decoder, against a file it made itself.
func TestListeningWithFFmpeg(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg here")
	}
	path := filepath.Join(t.TempDir(), "tone.wav")
	// A tone that comes and goes, eight minutes of it.
	if out, err := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i",
		"aevalsrc=0.3*sin(2*PI*900*t)*pow(sin(2*PI*2*t)\\,2)*lt(mod(t\\,9)\\,4):s=16000:d=480", path).CombinedOutput(); err != nil {
		t.Fatalf("make a file: %v: %s", err, out)
	}
	listener := &Listener{Path: ffmpeg}
	heard, err := listener.Listen(context.Background(), path, 8*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(heard) != 3 || heard[1].Start != 4*time.Minute || len(heard[1].Values) != int(time.Minute/Step) {
		t.Errorf("heard %d stretches", len(heard))
	}
	if _, err := listener.Listen(context.Background(), path+".gone", 8*time.Minute); err == nil {
		t.Error("a file that is not there was heard")
	}
}
