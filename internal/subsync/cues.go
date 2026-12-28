package subsync

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/inknironapps/bask-media-server/internal/subtitles"
)

// Cue is one line of dialogue and when it is on screen.
type Cue struct{ Start, End time.Duration }

var (
	// Sound descriptions, speaker tags and lyrics: [door slams], (sighs),
	// ♪ la la ♪. Nobody is speaking a line of the script while they show.
	notSpoken = regexp.MustCompile(`\[[^\]]*\]|\([^)]*\)|♪[^♪]*♪?`)
	markup    = regexp.MustCompile(`<[^>]*>|\{[^}]*\}`)
	word      = regexp.MustCompile(`[\p{L}\p{N}]`)
)

// longestLine is how long a line counts for. One left standing long after it
// was said says nothing about speech.
const longestLine = 8 * time.Second

// SpokenCues reads the stretches during which a subtitle shows somebody
// speaking, in order and without overlaps. None when the format is not one of
// the text formats.
func SpokenCues(body []byte) []Cue {
	var (
		cues []Cue
		open bool
		cue  Cue
		text strings.Builder
	)
	finish := func() {
		spoken := notSpoken.ReplaceAllString(markup.ReplaceAllString(text.String(), ""), "")
		text.Reset()
		if open && cue.End > cue.Start && word.MatchString(spoken) {
			cue.End = min(cue.End, cue.Start+longestLine)
			cues = append(cues, cue)
		}
		open = false
	}

	for line := range strings.Lines(string(body)) {
		line = strings.TrimRight(line, "\r\n")
		if start, end, ok := subtitles.BlockTimes(line); ok {
			finish()
			open, cue = true, Cue{start, end}
			continue
		}
		if start, end, ok := subtitles.DialogueTimes(line); ok {
			finish()
			// The text is the tenth field and may itself contain commas.
			if fields := strings.SplitN(line, ",", 10); len(fields) == 10 {
				open, cue = true, Cue{start, end}
				text.WriteString(fields[9])
				finish()
			}
			continue
		}
		if strings.TrimSpace(line) == "" {
			finish()
		} else if open {
			text.WriteString(line)
			text.WriteByte('\n')
		}
	}
	finish()

	slices.SortStableFunc(cues, func(a, b Cue) int { return int(a.Start - b.Start) })
	merged := cues[:0]
	for _, cue := range cues {
		if last := len(merged) - 1; last >= 0 && cue.Start <= merged[last].End {
			merged[last].End = max(merged[last].End, cue.End)
			continue
		}
		merged = append(merged, cue)
	}
	return merged
}
