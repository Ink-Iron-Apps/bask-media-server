package subsync

import (
	"math"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// The thresholds come from Bask's trial on twenty real titles: subtitles that
// belonged to the video scored 0.27 and up, with a clear lead over the next
// best place, while the subtitles of another video never passed 0.16. Between
// the two nothing is changed, because a wrong correction is worse than none.
const (
	maxShift = 60 * time.Second

	// Below this a viewer does not notice, and the measurement cannot tell.
	noticeable = 500 * time.Millisecond

	clearScore     = 0.24
	clearLead      = 0.10
	unrelatedScore = 0.18
	unrelatedLead  = 0.05

	// How far a stretch's own best place may sit from the shared one and
	// still count as agreeing with it.
	agreement = 400 * time.Millisecond

	// Captions come up slightly ahead of the voice. Well timed files measured
	// this much early, so this much is not an error.
	customaryLead = 200 * time.Millisecond

	// Another speed has to be this much better than none, since neighbouring
	// speeds score nearly alike on a short video.
	speedAdvantage = 0.04

	// fewestCues is how many lines a file needs before it says anything.
	fewestCues = 20
)

// speeds are the common frame-rate conversions, and none first.
var speeds = []float64{1, 25 / 23.976, 23.976 / 25, 24 / 23.976, 23.976 / 24, 25.0 / 24, 24.0 / 25}

// Align finds the shift and speed at which subtitle lines fall on speech.
//
// Every shift up to a minute either way is scored at every common frame-rate
// conversion, over several separate stretches of the video.
func Align(stretches []Profile, cues []Cue) domain.Timing {
	unsure := domain.Timing{Verdict: domain.TimingUnsure, Speed: 1}
	if len(stretches) < 2 || len(cues) < fewestCues {
		return unsure
	}

	asAuthored := scoreAt(stretches, cues, 1)
	best := asAuthored
	for _, speed := range speeds[1:] {
		candidate := scoreAt(stretches, cues, speed)
		if candidate.score > best.score && candidate.score > asAuthored.score+speedAdvantage {
			best = candidate
		}
	}

	if best.score < unrelatedScore && best.lead < unrelatedLead {
		return domain.Timing{Verdict: domain.TimingUnrelated, Speed: 1}
	}
	if best.score < clearScore || best.lead < clearLead || best.agreeing < 2 {
		return unsure
	}
	delay := min(max(best.shift+customaryLead, -maxShift), maxShift)
	if best.speed == 1 && delay.Abs() < noticeable {
		return domain.Timing{Verdict: domain.TimingRight, Speed: 1}
	}
	return domain.Timing{Verdict: domain.TimingWrong, Speed: best.speed, Delay: delay}
}

type placement struct {
	score, lead, speed float64
	shift              time.Duration
	agreeing           int
}

func scoreAt(stretches []Profile, cues []Cue, speed float64) placement {
	const (
		reach  = int(maxShift / Step)
		shifts = 2*reach + 1
	)
	total := make([]float64, shifts)
	heard := make([]float64, shifts)
	shown := make([]int, shifts)
	ownBest := make([]int, 0, len(stretches))
	weight := 0

	steps := func(at, start time.Duration) int {
		return int(math.Round((float64(at)/speed - float64(start)) / float64(Step)))
	}

	for _, stretch := range stretches {
		values := stretch.Values
		length := len(values)
		sums := make([]float64, length+1)
		var squares float64
		for i, value := range values {
			sums[i+1] = sums[i] + value
			squares += value * value
		}
		mean := sums[length] / float64(length)
		deviation := math.Sqrt(math.Max(squares/float64(length)-mean*mean, 1e-12))

		clear(heard)
		clear(shown)
		for _, cue := range cues {
			from, to := steps(cue.Start, stretch.Start), steps(cue.End, stretch.Start)
			// Only the shifts that bring this line into the stretch at all.
			for shift := max(-reach, 1-to); shift <= min(reach, length-1-from); shift++ {
				a, b := max(from+shift, 0), min(to+shift, length)
				if b <= a {
					continue
				}
				heard[shift+reach] += sums[b] - sums[a]
				shown[shift+reach] += b - a
			}
		}

		best, bestScore := 0, math.Inf(-1)
		for i := range shifts {
			share := float64(shown[i]) / float64(length)
			// Correlation of "a line is showing" with "somebody is speaking".
			// The floor keeps a shift that shows almost nothing from scoring
			// on luck.
			score := (heard[i] - sums[length]*share) /
				(float64(length) * deviation * math.Sqrt(math.Max(share*(1-share), 0.02)))
			total[i] += score * float64(length)
			if score > bestScore {
				best, bestScore = i, score
			}
		}
		ownBest = append(ownBest, best)
		weight += length
	}

	peak := 0
	for i := range total {
		if total[i] > total[peak] {
			peak = i
		}
	}
	apart := func(i int) time.Duration { return (time.Duration(i-peak) * Step).Abs() }
	runnerUp := math.Inf(-1)
	for i := range total {
		if apart(i) > 2*time.Second {
			runnerUp = math.Max(runnerUp, total[i])
		}
	}
	agreeing := 0
	for _, own := range ownBest {
		if apart(own) <= agreement {
			agreeing++
		}
	}
	return placement{
		score:    total[peak] / float64(weight),
		lead:     (total[peak] - runnerUp) / float64(weight),
		speed:    speed,
		shift:    time.Duration(peak-reach) * Step,
		agreeing: agreeing,
	}
}
