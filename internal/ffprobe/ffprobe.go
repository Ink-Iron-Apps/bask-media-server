// Package ffprobe measures media files by asking ffprobe.
//
// A subprocess rather than a library binding: BMS never decodes video itself,
// so linking libav would buy nothing but a C toolchain and a cross-compilation
// problem. ffprobe is also what every other server in this space uses, so a
// machine that can run one can run BMS.
package ffprobe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// maxOutput caps what one probe may write back.
//
// ffprobe asked for a duration and a chapter list should answer in a few
// kilobytes; a file with a thousand chapters is still well inside this. A
// plain bytes.Buffer would instead grow to whatever a subprocess decides to
// write, which is an unbounded allocation driven by a file on disk — the one
// thing docs/RESOURCE-BUDGET.md forbids outright.
const maxOutput = 1 << 20

// Prober runs a known ffprobe binary.
type Prober struct {
	Path string

	// Timeout bounds one probe. A file on a sleeping drive or a dying disk can
	// hang forever, and a scan that hangs is indistinguishable from a scan
	// that crashed.
	Timeout time.Duration
}

// New finds ffprobe, preferring an explicit path and falling back to PATH.
func New(path string) (*Prober, error) {
	if path == "" {
		found, err := exec.LookPath("ffprobe")
		if err != nil {
			return nil, fmt.Errorf("ffprobe not found: %w", err)
		}
		path = found
	}
	return &Prober{Path: path, Timeout: 30 * time.Second}, nil
}

// Info is what one probe learned about a file.
type Info struct {
	Duration time.Duration

	// BitRate is the whole file's, in bits per second, as the container
	// declares it. Zero for a container that does not say — Matroska often
	// does not — in which case size over duration is the only answer, and
	// that is the caller's to compute because only the caller knows the size.
	BitRate int64

	// Chapters are the file's own chapters, in file order, with Index filled
	// in and ItemID left for the store. Empty for the many files that declare
	// none.
	Chapters []domain.Chapter

	// Tags are the container's own metadata about the whole file, which is
	// where a music file's artist, album and track number live. Empty for
	// most video, which says what it is in its path instead.
	Tags Tags

	// Streams are what is inside the container. Read at playback time rather
	// than stored, because what matters about them — can this client decode
	// it — is a question about the client, and the answer changes with the
	// client and not with the file.
	Streams []Stream
}

// Tags is what a container says about itself.
//
// The handful of fields a music library is built from, named as the thing they
// mean rather than as the twelve spellings the formats use between them:
// ffprobe has already normalised ID3, Vorbis comments and MP4 atoms onto
// these names, which is the one job worth letting a subprocess do here.
type Tags struct {
	Title       string
	Artist      string
	AlbumArtist string
	Album       string
	Date        string
	Genre       string

	// Composer is who reads an audiobook: there is no tag for a narrator, and
	// this is where every tool that writes one puts the name.
	Composer string

	// Track and Disc are numbers, read out of the "3/12" form the tags are
	// routinely written in.
	Track int
	Disc  int
}

// Stream is one track in a file.
type Stream struct {
	Index    int
	Type     string // video, audio, subtitle
	Codec    string
	Profile  string
	Width    int
	Height   int
	Channels int
	BitRate  int64
	Language string
	Title    string

	// Layout is how the channels are arranged: "5.1(side)", "stereo".
	Layout string

	// ColorTransfer and ColorPrimaries are what tell high dynamic range from
	// ordinary: "smpte2084" is HDR10, "arib-std-b67" HLG.
	ColorTransfer  string
	ColorPrimaries string

	// BitDepth is per channel, and FrameRate in frames per second. Zero for
	// a stream that is not a picture, or does not say.
	BitDepth  int
	FrameRate float64

	// Default, Forced and Hearing are the container's dispositions, which are
	// how a file says which track to show without being asked and which one
	// carries only the translated foreign dialogue.
	Default bool
	Forced  bool
	Hearing bool
}

// Video returns the first video stream, or nil for a file with none.
func (i Info) Video() *Stream { return i.first("video") }

// Audio returns the first audio stream, or nil.
func (i Info) Audio() *Stream { return i.first("audio") }

// Subtitles returns every subtitle stream in the file.
func (i Info) Subtitles() []Stream {
	var out []Stream
	for _, stream := range i.Streams {
		if stream.Type == "subtitle" {
			out = append(out, stream)
		}
	}
	return out
}

func (i Info) first(kind string) *Stream {
	for idx := range i.Streams {
		if i.Streams[idx].Type == kind {
			return &i.Streams[idx]
		}
	}
	return nil
}

type probeOutput struct {
	Format struct {
		Duration string `json:"duration"`
		BitRate  string `json:"bit_rate"`
		Tags     struct {
			Title       string `json:"title"`
			Artist      string `json:"artist"`
			AlbumArtist string `json:"album_artist"`
			Album       string `json:"album"`
			Date        string `json:"date"`
			Genre       string `json:"genre"`
			Composer    string `json:"composer"`
			Track       string `json:"track"`
			Disc        string `json:"disc"`
		} `json:"tags"`
	} `json:"format"`
	Streams []struct {
		Index     int    `json:"index"`
		CodecType string `json:"codec_type"`
		CodecName string `json:"codec_name"`
		Profile   string `json:"profile"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		Channels  int    `json:"channels"`
		BitRate   string `json:"bit_rate"`
		Layout    string `json:"channel_layout"`
		Transfer  string `json:"color_transfer"`
		Primaries string `json:"color_primaries"`
		Pixels    string `json:"pix_fmt"`
		FrameRate string `json:"avg_frame_rate"`
		Tags      struct {
			Language string `json:"language"`
			Title    string `json:"title"`
		} `json:"tags"`
		Disposition struct {
			Default         int `json:"default"`
			Forced          int `json:"forced"`
			HearingImpaired int `json:"hearing_impaired"`
		} `json:"disposition"`
	} `json:"streams"`
	Chapters []struct {
		StartTime string `json:"start_time"`
		EndTime   string `json:"end_time"`
		Tags      struct {
			Title string `json:"title"`
		} `json:"tags"`
	} `json:"chapters"`
}

// Duration reports how long a file plays for.
func (p *Prober) Duration(ctx context.Context, path string) (time.Duration, error) {
	info, err := p.Probe(ctx, path)
	if err != nil {
		return 0, err
	}
	return info.Duration, nil
}

// Probe measures a file: how long it runs, and what chapters it declares.
//
// One subprocess for both, because the expensive part of a probe is opening
// the file and reading its header, and asking twice would double the cost of a
// scan to learn two things from the same bytes.
func (p *Prober) Probe(ctx context.Context, path string) (Info, error) {
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// One invocation for all three questions — how long, what chapters, what
	// is inside — because the expensive part is opening the file and reading
	// its header, and asking three times would pay that three times.
	cmd := exec.CommandContext(ctx, p.Path,
		"-v", "error",
		"-show_entries",
		"format=duration,bit_rate:format_tags=title,artist,album,album_artist,date,genre,composer,track,disc:"+
			"stream=index,codec_type,codec_name,profile,width,height,channels,bit_rate,"+
			"channel_layout,color_transfer,color_primaries,pix_fmt,avg_frame_rate:"+
			"stream_tags=language,title:stream_disposition=default,forced,hearing_impaired",
		"-show_chapters",
		"-of", "json",
		path)

	out := &capped{limit: maxOutput}
	cmd.Stdout = out
	cmd.Stderr = nil

	if err := cmd.Run(); err != nil {
		return Info{}, fmt.Errorf("probe %s: %w", path, err)
	}

	var parsed probeOutput
	if err := json.Unmarshal(out.buf, &parsed); err != nil {
		return Info{}, fmt.Errorf("probe %s: %w", path, err)
	}
	if parsed.Format.Duration == "" {
		return Info{}, fmt.Errorf("probe %s: no duration reported", path)
	}
	seconds, err := strconv.ParseFloat(parsed.Format.Duration, 64)
	if err != nil {
		return Info{}, fmt.Errorf("probe %s: %w", path, err)
	}

	info := Info{
		Duration: time.Duration(seconds * float64(time.Second)),
		BitRate:  bitRate(parsed.Format.BitRate),
		Tags: Tags{
			Title:       parsed.Format.Tags.Title,
			Artist:      parsed.Format.Tags.Artist,
			AlbumArtist: parsed.Format.Tags.AlbumArtist,
			Album:       parsed.Format.Tags.Album,
			Date:        parsed.Format.Tags.Date,
			Genre:       parsed.Format.Tags.Genre,
			Composer:    parsed.Format.Tags.Composer,
			Track:       leadingNumber(parsed.Format.Tags.Track),
			Disc:        leadingNumber(parsed.Format.Tags.Disc),
		},
	}
	for _, st := range parsed.Streams {
		stream := Stream{
			Index: st.Index, Type: st.CodecType, Codec: st.CodecName, Profile: st.Profile,
			Width: st.Width, Height: st.Height, Channels: st.Channels,
			Language: st.Tags.Language, Title: st.Tags.Title,
			Layout: st.Layout, ColorTransfer: st.Transfer, ColorPrimaries: st.Primaries,
			BitDepth: bitDepth(st.Pixels), FrameRate: frameRate(st.FrameRate),
			Default: st.Disposition.Default == 1,
			Forced:  st.Disposition.Forced == 1,
			Hearing: st.Disposition.HearingImpaired == 1,
		}
		if st.BitRate != "" {
			if rate, err := strconv.ParseInt(st.BitRate, 10, 64); err == nil {
				stream.BitRate = rate
			}
		}
		info.Streams = append(info.Streams, stream)
	}
	for i, ch := range parsed.Chapters {
		start, startErr := parseSeconds(ch.StartTime)
		end, endErr := parseSeconds(ch.EndTime)
		if startErr != nil || endErr != nil || end <= start {
			// A chapter with no usable bounds is dropped rather than guessed
			// at: it would otherwise become a marker with the wrong end, and a
			// Skip Intro button that skips into the episode.
			continue
		}
		info.Chapters = append(info.Chapters, domain.Chapter{
			Index: i + 1,
			Title: ch.Tags.Title,
			Start: start,
			End:   end,
		})
	}
	return info, nil
}

// leadingNumber reads the number at the front of a tag that may carry a total
// as well: "3", "3/12", "03". Anything else is no number rather than a wrong
// one, because a track number is used to order an album and a guess would
// reorder it.
// bitRate reads a declared bit rate. Unparseable or negative is zero, which
// means "not declared" everywhere this is read.
func bitRate(value string) int64 {
	rate, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil || rate <= 0 {
		return 0
	}
	return rate
}

func leadingNumber(value string) int {
	value = strings.TrimSpace(value)
	if cut := strings.IndexAny(value, "/ "); cut > 0 {
		value = value[:cut]
	}
	n, err := strconv.Atoi(strings.TrimLeft(value, "0"))
	if err != nil || n < 0 || n > 10_000 {
		return 0
	}
	return n
}

// deepPixels is the depth in the name of a pixel format, "yuv420p10le", which
// eight bit ones leave out.
var deepPixels = regexp.MustCompile(`p0?(9|10|12|14|16)(le|be)$`)

func bitDepth(pixels string) int {
	if pixels == "" {
		return 0
	}
	if found := deepPixels.FindStringSubmatch(pixels); found != nil {
		depth, _ := strconv.Atoi(found[1])
		return depth
	}
	return 8
}

// frameRate reads a rate written as a fraction, "24000/1001". A picture that
// does not move is "0/0", which is no rate.
func frameRate(value string) float64 {
	above, below, _ := strings.Cut(value, "/")
	frames, err := strconv.ParseFloat(above, 64)
	seconds, belowErr := strconv.ParseFloat(below, 64)
	if err != nil || belowErr != nil || frames <= 0 || seconds <= 0 {
		return 0
	}
	return math.Round(frames/seconds*1000) / 1000
}

func parseSeconds(value string) (time.Duration, error) {
	if value == "" {
		return 0, errors.New("empty")
	}
	seconds, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0, err
	}
	if seconds < 0 {
		return 0, errors.New("negative")
	}
	return time.Duration(seconds * float64(time.Second)), nil
}

// capped collects output up to a limit and discards the rest, so a subprocess
// cannot make this process grow.
type capped struct {
	buf   []byte
	limit int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.limit - len(c.buf); room > 0 {
		if len(p) <= room {
			c.buf = append(c.buf, p...)
		} else {
			c.buf = append(c.buf, p[:room]...)
		}
	}
	// Claims the whole write either way: reporting a short write would make
	// ffprobe's own stdout fail, and the truncated JSON is handled where it is
	// parsed.
	return len(p), nil
}

var _ io.Writer = (*capped)(nil)
