package plexapi

import (
	"math"
	"strconv"
	"strings"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/scan"
)

// A picture or a piece of sound is known by its file and its place in it, so
// its number is made of the two rather than kept: it is the same after a scan.
// The base keeps those numbers clear of the ones subtitles have.
const (
	streamIDBase   = int64(1) << 40
	streamsPerPart = 10_000
)

func streamID(partID int64, index int) int64 {
	return streamIDBase + partID*streamsPerPart + int64(index)
}

// streamIndex is the place in a file that a number stands for, or false for a
// number that belongs to some other file.
func streamIndex(id, partID int64) (int, bool) {
	index := id - streamIDBase - partID*streamsPerPart
	return int(index), index >= 0 && index < streamsPerPart
}

// mediaStreams renders the pictures and sound inside one file as Plex Stream
// elements.
func mediaStreams(streams []domain.Stream, partID int64) []stream {
	var out []stream
	for _, st := range streams {
		if st.PartID != partID {
			continue
		}
		entry := stream{
			ID:             streamID(partID, st.Index),
			StreamType:     streamAudio,
			Index:          st.Index,
			Codec:          plexCodec(st.Codec),
			Profile:        strings.ToLower(st.Profile),
			Bitrate:        int(st.BitRate / 1000),
			LanguageCode:   st.Language,
			Title:          st.Title,
			Selected:       st.Selected,
			Default:        st.Default,
			Channels:       st.Channels,
			ChannelLayout:  st.Layout,
			Width:          st.Width,
			Height:         st.Height,
			BitDepth:       st.BitDepth,
			FrameRate:      st.FrameRate,
			ColorTransfer:  st.ColorTransfer,
			ColorPrimaries: st.ColorPrimaries,
		}
		if st.Language != "" {
			entry.Language = scan.LanguageName(st.Language)
		}
		if st.Video {
			entry.StreamType = streamVideo
			entry.DisplayTitle = strings.Join(kept(pictureName(st), dynamicRange(st), strings.ToUpper(st.Codec)), " ")
			entry.ExtendedTitle = entry.DisplayTitle
		} else {
			// What a person picks from a menu: the language, then what the
			// sound is, and in the longer form what the file calls it.
			sound := strings.Join(kept(strings.ToUpper(st.Codec), channelName(st.Channels)), " ")
			entry.DisplayTitle = scan.LanguageName(st.Language) + " (" + sound + ")"
			entry.ExtendedTitle = entry.DisplayTitle
			if st.Title != "" {
				entry.ExtendedTitle = st.Title + " (" + scan.LanguageName(st.Language) + " " + sound + ")"
			}
		}
		out = append(out, entry)
	}
	return out
}

// describe puts what the file's picture and sound are on the version itself,
// which is what a client labels it by without reading the streams.
func (m *media) describe(streams []domain.Stream, partID int64) {
	var picture, sound bool
	for _, st := range streams {
		switch {
		case st.PartID != partID:
		case st.Video && !picture:
			picture = true
			m.VideoResolution = resolutionName(st.Width, st.Height)
			m.VideoCodec, m.VideoProfile = plexCodec(st.Codec), strings.ToLower(st.Profile)
			m.VideoFrameRate = frameRateName(st.FrameRate)
			m.Width, m.Height = st.Width, st.Height
			if st.Height > 0 {
				m.AspectRatio = math.Round(float64(st.Width)/float64(st.Height)*100) / 100
			}
		case !st.Video && st.Selected && !sound:
			sound = true
			m.AudioCodec, m.AudioChannels = plexCodec(st.Codec), st.Channels
		}
	}
}

func kept(words ...string) []string {
	out := words[:0]
	for _, word := range words {
		if word != "" {
			out = append(out, word)
		}
	}
	return out
}

// plexCodec is a codec under the name Plex has for it.
func plexCodec(codec string) string {
	if codec == "dts" {
		return "dca"
	}
	return codec
}

// resolutionName is the class a picture belongs to. Judged by width as well as
// height, because a wide film keeps the width and loses the height.
func resolutionName(width, height int) string {
	switch {
	case width <= 0 || height <= 0:
		return ""
	case width > 2600 || height > 1500:
		return "4k"
	case width > 1300 || height > 800:
		return "1080"
	case width > 1000 || height > 580:
		return "720"
	case height > 480:
		return "576"
	case height > 360:
		return "480"
	}
	return "sd"
}

func pictureName(st domain.Stream) string {
	switch name := resolutionName(st.Width, st.Height); name {
	case "", "sd":
		return strings.ToUpper(name)
	case "4k":
		return "4K"
	default:
		return name + "p"
	}
}

func dynamicRange(st domain.Stream) string {
	switch st.ColorTransfer {
	case "smpte2084":
		return "HDR10"
	case "arib-std-b67":
		return "HLG"
	}
	return ""
}

func frameRateName(rate float64) string {
	switch {
	case rate <= 0:
		return ""
	case rate < 24.5:
		return "24p"
	case rate < 27:
		return "PAL"
	case rate < 31:
		return "NTSC"
	}
	return strconv.Itoa(int(math.Round(rate))) + "p"
}

func channelName(channels int) string {
	switch channels {
	case 0:
		return ""
	case 1:
		return "Mono"
	case 2:
		return "Stereo"
	case 6:
		return "5.1"
	case 7:
		return "6.1"
	case 8:
		return "7.1"
	}
	return strconv.Itoa(channels) + " channels"
}
