// Package subsync works out whether a subtitle file is in time with what is
// said in a video, and by how much it is out when it is not.
//
// It is the measurement Bask makes while a film plays, made here ahead of
// time instead: the server has the file on a disk beside it and nobody
// waiting, and the answer then serves every client, including the ones that
// could never have listened for themselves. The numbers in this package are
// Bask's, settled in a trial on twenty real titles; the two are to be kept in
// step, because a server and a client that disagree would each undo the other.
package subsync

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	// SampleRate is what the sound is decoded to. Speech is all that matters,
	// and the band kept stops at 3.5 kHz.
	SampleRate = 16000

	// Step is the time one value of a [Profile] covers.
	Step = 20 * time.Millisecond

	samplesPerStep = SampleRate / 50
	shortestSteps  = 1000 // twenty seconds
)

// Profile is how much a stretch of sound moves the way speech does.
//
// Loudness alone does not find speech: music and effects are louder. What
// sets speech apart is that its level rises and falls with every syllable,
// several times a second, so the measure is how restless the level of the
// voice band is.
type Profile struct {
	// Start is where in the video the stretch begins.
	Start time.Duration

	// Values holds one number per [Step], centred on zero.
	Values []float64
}

// ErrNothingHeard is a stretch too short or too silent to say anything.
var ErrNothingHeard = errors.New("no usable sound")

// ReadProfile measures signed 16-bit mono samples at [SampleRate], at most
// limit of them in time.
//
// One level per step is kept and the sound itself is not: a stretch of two
// and a half minutes is 60 KB here against 4.8 MB of samples.
func ReadProfile(r io.Reader, start, limit time.Duration) (Profile, error) {
	highPass, lowPass := highPassAt(250), lowPassAt(3500)
	level := make([]float64, 0, int(limit/Step))
	raw := make([]byte, samplesPerStep*2)
	for len(level) < cap(level) {
		if _, err := io.ReadFull(r, raw); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				break
			}
			return Profile{}, err
		}
		var sum float64
		for i := 0; i < len(raw); i += 2 {
			sample := float64(int16(binary.LittleEndian.Uint16(raw[i:]))) / 32768
			value := lowPass.next(highPass.next(sample))
			sum += value * value
		}
		level = append(level, 10*math.Log10(sum/samplesPerStep+1e-9))
	}
	if len(level) < shortestSteps {
		return Profile{}, ErrNothingHeard
	}

	fast, slow := movingAverage(level, 3), movingAverage(level, 25)
	movement := make([]float64, len(level))
	for i := range movement {
		difference := fast[i] - slow[i]
		movement[i] = difference * difference
	}
	restless := movingAverage(movement, 25)
	for i := range restless {
		restless[i] = math.Min(math.Sqrt(restless[i])/10, 1)
	}
	values := movingAverage(restless, 11)
	// Against its own surroundings, so a loud scene does not outvote a quiet
	// conversation.
	surroundings := movingAverage(values, 1501)
	var energy float64
	for i := range values {
		values[i] -= surroundings[i]
		energy += values[i] * values[i]
	}
	if energy/float64(len(values)) < 1e-6 {
		return Profile{}, ErrNothingHeard
	}
	return Profile{Start: start, Values: values}, nil
}

// movingAverage is centred, and shorter at the ends rather than padded.
func movingAverage(values []float64, width int) []float64 {
	sums := make([]float64, len(values)+1)
	for i, value := range values {
		sums[i+1] = sums[i] + value
	}
	half := width / 2
	out := make([]float64, len(values))
	for i := range out {
		from, to := max(i-half, 0), min(i+half+1, len(values))
		out[i] = (sums[to] - sums[from]) / float64(to-from)
	}
	return out
}

// biquad is a second-order Butterworth filter.
type biquad struct{ b0, b1, b2, a1, a2, z1, z2 float64 }

func highPassAt(hz float64) *biquad {
	alpha, cosine := design(hz)
	return normalized((1+cosine)/2, -(1 + cosine), (1+cosine)/2, alpha, cosine)
}

func lowPassAt(hz float64) *biquad {
	alpha, cosine := design(hz)
	return normalized((1-cosine)/2, 1-cosine, (1-cosine)/2, alpha, cosine)
}

func design(hz float64) (alpha, cosine float64) {
	angle := 2 * math.Pi * hz / SampleRate
	return math.Sin(angle) / math.Sqrt2, math.Cos(angle)
}

func normalized(b0, b1, b2, alpha, cosine float64) *biquad {
	a0 := 1 + alpha
	return &biquad{b0: b0 / a0, b1: b1 / a0, b2: b2 / a0, a1: -2 * cosine / a0, a2: (1 - alpha) / a0}
}

func (f *biquad) next(x float64) float64 {
	y := f.b0*x + f.z1
	f.z1 = f.b1*x - f.a1*y + f.z2
	f.z2 = f.b2*x - f.a2*y
	return y
}

const (
	longestStretch  = 150 * time.Second
	shortestStretch = 60 * time.Second
)

// places are where in a video to listen: away from both ends, where titles
// and credits run without dialogue.
var places = []float64{0.2, 0.5, 0.8}

// StretchFor is how long each stretch is, or zero for a video too short to
// sample.
func StretchFor(duration time.Duration) time.Duration {
	stretch := min(duration/8, longestStretch)
	if stretch < shortestStretch {
		return 0
	}
	return stretch
}

// Listener reads short stretches of a video's sound with ffmpeg.
type Listener struct {
	Path string

	// Timeout bounds one stretch. A file on a failing disk can hang forever.
	Timeout time.Duration
}

// Listen measures the sound at several places in a video. A place that says
// nothing is left out rather than failing the rest.
func (l *Listener) Listen(ctx context.Context, path string, duration time.Duration) ([]Profile, error) {
	stretch := StretchFor(duration)
	if stretch == 0 {
		return nil, ErrNothingHeard
	}
	var (
		out  []Profile
		last error
	)
	for _, place := range places {
		start := time.Duration(float64(duration) * place).Truncate(time.Millisecond)
		profile, err := l.stretch(ctx, path, start, stretch)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			// The disk rather than the film: worth asking again another day.
			return nil, err
		}
		if err != nil {
			last = err
			continue
		}
		out = append(out, profile)
	}
	if len(out) == 0 {
		return nil, last
	}
	return out, nil
}

func (l *Listener) stretch(ctx context.Context, path string, start, length time.Duration) (Profile, error) {
	timeout := l.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, l.Path,
		"-v", "error", "-nostdin",
		// Before the input, so ffmpeg goes straight there; it still drops
		// what comes before the exact moment asked for.
		"-ss", seconds(start), "-t", seconds(length),
		"-i", path,
		// The first sound in the file. Left to itself ffmpeg takes the one
		// with the most channels, which can be a commentary.
		"-map", "0:a:0", "-vn", "-sn", "-dn",
		"-ac", "1", "-ar", strconv.Itoa(SampleRate), "-f", "s16le", "-")
	var said bytes.Buffer
	cmd.Stderr = &said
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Profile{}, fmt.Errorf("listen to %s: %w", path, err)
	}
	if err := cmd.Start(); err != nil {
		return Profile{}, fmt.Errorf("listen to %s: %w", path, err)
	}
	profile, readErr := ReadProfile(bufio.NewReaderSize(stdout, 32<<10), start, length)
	// Drained before waiting, or a decoder blocked on a full pipe never exits.
	_, _ = io.Copy(io.Discard, stdout)
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return Profile{}, ctx.Err()
	}
	if waitErr != nil {
		// The first line says what was wrong; a damaged file can go on for
		// thousands more.
		reason, _, _ := strings.Cut(strings.TrimSpace(said.String()), "\n")
		return Profile{}, fmt.Errorf("listen to %s: %w: %s", path, waitErr, reason)
	}
	return profile, readErr
}

func seconds(d time.Duration) string { return strconv.FormatFloat(d.Seconds(), 'f', 3, 64) }
