package subtitles

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// Moving a subtitle to where the speech is.
//
// Only the times are rewritten, in place, on the finished text: the words,
// the styling and the cue settings of a file belong to whoever wrote it. The
// file on disk is never touched, so a correction can always be taken back.

var (
	// 00:01:02,500 --> 00:01:05,000 with either separator. WebVTT may leave
	// the hour off entirely.
	blockLine = regexp.MustCompile(`(?m)(?:(\d{1,3}):)?(\d{2}):(\d{2})[.,](\d{1,3})([ \t]*-->[ \t]*)(?:(\d{1,3}):)?(\d{2}):(\d{2})[.,](\d{1,3})`)

	// Dialogue: 0,0:01:02.50,0:01:05.00,Default,… in hundredths.
	dialogueLine = regexp.MustCompile(`(?m)^(Dialogue[ \t]*:[^,\n]*,[ \t]*)(\d{1,2}):(\d{2}):(\d{2})[.,](\d{2})([ \t]*,[ \t]*)(\d{1,2}):(\d{2}):(\d{2})[.,](\d{2})`)
)

// BlockTimes reads the times of a SubRip or WebVTT timing line.
func BlockTimes(line string) (start, end time.Duration, ok bool) {
	m := blockLine.FindStringSubmatch(line)
	if m == nil {
		return 0, 0, false
	}
	return clock(m[1], m[2], m[3], m[4]), clock(m[6], m[7], m[8], m[9]), true
}

// DialogueTimes reads the times of a line of dialogue in an ASS file.
func DialogueTimes(line string) (start, end time.Duration, ok bool) {
	m := dialogueLine.FindStringSubmatch(line)
	if m == nil {
		return 0, 0, false
	}
	return clock(m[2], m[3], m[4], m[5]), clock(m[7], m[8], m[9], m[10]), true
}

// Retime moves every line of a subtitle by what was measured.
func Retime(body []byte, format Format, timing domain.Timing) []byte {
	if format == ASS {
		return dialogueLine.ReplaceAllFunc(body, func(line []byte) []byte {
			m := dialogueLine.FindSubmatch(line)
			start, end, _ := DialogueTimes(string(line))
			return fmt.Appendf(nil, "%s%s%s%s", m[1], hundredths(timing.Apply(start)), m[6], hundredths(timing.Apply(end)))
		})
	}
	separator := ","
	if format == VTT {
		separator = "."
	}
	return blockLine.ReplaceAllFunc(body, func(line []byte) []byte {
		m := blockLine.FindSubmatch(line)
		start, end, _ := BlockTimes(string(line))
		return fmt.Appendf(nil, "%s%s%s", thousandths(timing.Apply(start), separator), m[5], thousandths(timing.Apply(end), separator))
	})
}

// clock adds up the parts of a time. A fraction is read as written: ".5" is
// half a second.
func clock(hours, minutes, seconds, fraction string) time.Duration {
	number := func(s string) time.Duration {
		n, _ := strconv.Atoi(s)
		return time.Duration(n)
	}
	part := number(fraction) * time.Second / time.Duration(math.Pow10(len(fraction)))
	return number(hours)*time.Hour + number(minutes)*time.Minute + number(seconds)*time.Second + part
}

func thousandths(d time.Duration, separator string) string {
	ms := d.Round(time.Millisecond).Milliseconds()
	return fmt.Sprintf("%02d:%02d:%02d%s%03d", ms/3600000, ms/60000%60, ms/1000%60, separator, ms%1000)
}

func hundredths(d time.Duration) string {
	cs := d.Round(10*time.Millisecond).Milliseconds() / 10
	return fmt.Sprintf("%d:%02d:%02d.%02d", cs/360000, cs/6000%60, cs/100%60, cs%100)
}
