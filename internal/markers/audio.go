package markers

import (
	"sort"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/fingerprint"
)

// Limits are what counts as a believable marker.
//
// The detector finds the stretches of audio two episodes share. Those are
// usually the intro and the credits, but they are also sometimes a shared
// "previously on", a silent gap, or a production logo, so an answer is only
// accepted inside bounds a real intro or credits sequence falls in.
type Limits struct {
	Min time.Duration
	Max time.Duration

	// MaxDistance is how many of a hash's 32 bits two frames may disagree on
	// and still count as the same audio. Same source through two encoders
	// lands in the low single digits; unrelated audio sits near sixteen.
	MaxDistance int
}

// IntroLimits and CreditsLimits are the two cases this runs in.
//
// An intro is short and an intro that claims to be four minutes has found
// something else. Credits are genuinely long — a film's can run twelve
// minutes — but they are also the easiest thing to over-claim, because what
// follows the credits of one episode and the credits of another is often the
// same silence, so they get a ceiling too.
var (
	IntroLimits   = Limits{Min: 10 * time.Second, Max: 3 * time.Minute, MaxDistance: 6}
	CreditsLimits = Limits{Min: 15 * time.Second, Max: 6 * time.Minute, MaxDistance: 6}
)

// Span is a stretch of one item.
type Span struct {
	Start time.Duration
	End   time.Duration
}

// Length is how long the span runs for.
func (s Span) Length() time.Duration { return s.End - s.Start }

const (
	// maxRunsPerPair bounds how many separate stretches one pair of episodes
	// may contribute. Two is the real world — a sting and a title sequence —
	// and the rest of the allowance is for a show that also shares a recap.
	maxRunsPerPair = 4

	// maxSpansPerItem bounds how many markers of one kind an episode can come
	// out of a pass with. A fourth shared stretch inside the first ten
	// minutes is a sign the matcher has latched onto something that is not an
	// intro, not a show with four of them.
	maxSpansPerItem = 3
)

// FromAudio finds the stretches each fingerprint shares with the others.
//
// Compared pairwise within one season, which is the set that shares an intro.
// A season is a handful of episodes, so the pairs are a handful too; the work
// per pair is bounded by the fingerprint rather than by the file, and no audio
// is held at all — see the fingerprint package.
//
// Each episode can come back with more than one span, in start order, because
// plenty of shows have more than one thing worth skipping at the front: a
// sting or a recap at 0:00 and the real title sequence after the cold open.
// Star Trek: Strange New Worlds is the usual example, and a detector that
// reports only the longest of the two leaves the other unskippable.
//
// An episode with no agreement gets no marker. That is the right answer far
// more often than a guess: a Skip Intro button that skips the first ninety
// seconds of the episode is worse than no button.
func FromAudio(prints []fingerprint.Print, limits Limits) map[int64][]Span {
	if len(prints) < 2 {
		// Nothing to agree with. A single-episode season is common enough —
		// a special, a pilot, a season still being downloaded — and claiming
		// an intro from one file would be claiming it from nothing.
		return nil
	}

	// Both halves of the evidence: the spans the pairs proposed, and how many
	// pairs had anything to say about this episode at all. The second is what
	// decides how much corroboration to insist on — in a two-episode season
	// there is only ever one pair, so one is all there can be.
	type evidence struct {
		spans []Span
		pairs int
	}
	byItem := make(map[int64]*evidence, len(prints))
	add := func(itemID int64, spans []Span) {
		found := byItem[itemID]
		if found == nil {
			found = &evidence{}
			byItem[itemID] = found
		}
		found.spans = append(found.spans, spans...)
		found.pairs++
	}

	for i := range prints {
		for j := i + 1; j < len(prints); j++ {
			runsA, runsB, ok := sharedRuns(prints[i], prints[j], limits)
			if !ok {
				continue
			}
			add(prints[i].ItemID, runsA)
			add(prints[j].ItemID, runsB)
		}
	}

	out := make(map[int64][]Span, len(byItem))
	for itemID, found := range byItem {
		if spans := consensus(found.spans, found.pairs, limits); len(spans) > 0 {
			out[itemID] = spans
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Markers turns detected spans into markers of a kind.
func Markers(spans map[int64][]Span, kind domain.MarkerType) []domain.Marker {
	out := make([]domain.Marker, 0, len(spans))
	for itemID, list := range spans {
		for _, span := range list {
			out = append(out, domain.Marker{
				ItemID: itemID,
				Type:   kind,
				Start:  span.Start,
				End:    span.End,
				Source: domain.SourceAudio,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ItemID != out[j].ItemID {
			return out[i].ItemID < out[j].ItemID
		}
		return out[i].Start < out[j].Start
	})
	return out
}

// consensus turns one episode's pile of proposals into the spans the pairs
// agree on.
//
// Grouped before averaging, which is the whole point: a show with a sting and
// a title sequence has some pairs matching one and some the other, and a
// median taken over the pile would land between them — a span starting at the
// sting and ending at the titles, which is neither, and which is long enough
// that the limits then throw it away and the episode gets no marker at all.
//
// Inside a group it is the median of each edge rather than the longest or the
// first: one pair can match further than the intro really runs, and the median
// of several is not moved by one of them.
//
// [pairs] is how many other episodes had anything in common with this one,
// which is what decides how much corroboration a second span has to have.
func consensus(spans []Span, pairs int, limits Limits) []Span {
	if len(spans) == 0 {
		return nil
	}

	groups := group(spans)
	// Best-supported first, and the longest where they are level: that group
	// is the episode's intro if it has one, and it is accepted on as little
	// evidence as there is, which in a two-episode season is one pair.
	sort.Slice(groups, func(i, j int) bool {
		if len(groups[i]) != len(groups[j]) {
			return len(groups[i]) > len(groups[j])
		}
		return median(groups[i]).Length() > median(groups[j]).Length()
	})

	var kept []Span
	for i, group := range groups {
		// Everything after the first has to have been found by two pairs,
		// where there were two pairs to find it. A second stretch only one
		// pair of an eight-episode season matched is a coincidence far more
		// often than it is a second intro, and it would put a second Skip
		// button over the middle of the episode.
		if i > 0 && pairs > 1 && len(group) < 2 {
			continue
		}
		span := median(group)
		if span.Length() < limits.Min || span.Length() > limits.Max {
			continue
		}
		kept = append(kept, span)
		if len(kept) == maxSpansPerItem {
			break
		}
	}

	// In start order, which is the order a viewer meets them.
	sort.Slice(kept, func(i, j int) bool { return kept[i].Start < kept[j].Start })
	return kept
}

// group collects proposals that describe the same stretch.
//
// Two pairs measuring one intro disagree by frames, not by minutes, so sharing
// most of the shorter span is the test. Anything that shares less than that is
// a different stretch of the episode and gets a group of its own.
func group(spans []Span) [][]Span {
	sorted := make([]Span, len(spans))
	copy(sorted, spans)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Start < sorted[j].Start })

	var out [][]Span
	for _, span := range sorted {
		placed := false
		for i := range out {
			if sameStretch(out[i][0], span) {
				out[i] = append(out[i], span)
				placed = true
				break
			}
		}
		if !placed {
			out = append(out, []Span{span})
		}
	}
	return out
}

func median(spans []Span) Span {
	starts := make([]time.Duration, len(spans))
	ends := make([]time.Duration, len(spans))
	for i, s := range spans {
		starts[i], ends[i] = s.Start, s.End
	}
	sort.Slice(starts, func(i, j int) bool { return starts[i] < starts[j] })
	sort.Slice(ends, func(i, j int) bool { return ends[i] < ends[j] })
	return Span{Start: starts[len(starts)/2], End: ends[len(ends)/2]}
}

// overlap is how much time two spans have in common.
func overlap(a, b Span) time.Duration {
	start := max(a.Start, b.Start)
	end := min(a.End, b.End)
	if end <= start {
		return 0
	}
	return end - start
}

// sameStretch reports whether two spans are two measurements of one stretch of
// audio rather than two different ones.
func sameStretch(a, b Span) bool {
	shorter := min(a.Length(), b.Length())
	return shorter > 0 && overlap(a, b)*2 >= shorter
}

func overlapsAny(list []Span, span Span) bool {
	for _, each := range list {
		if overlap(each, span) > 0 {
			return true
		}
	}
	return false
}

// sharedRuns finds the stretches of frames two fingerprints have in common,
// and where each falls in each file.
//
// Offsets are proposed by exact hash matches — the two recordings of one intro
// produce identical hashes for at least a few frames — and then each proposal
// is checked by walking both sequences at that alignment and measuring how far
// the agreement extends. The check is what makes the result tolerant: a frame
// may disagree on up to MaxDistance bits, and a handful of bad frames in a row
// ends a run rather than one.
//
// All the runs rather than the longest one. A sting and a title sequence with
// a cold open between them are two runs, usually at two different alignments
// because the cold opens are not the same length, and the longest of the two
// is not the only one a viewer wants to skip. The returned slices are parallel:
// index i of each is the same shared audio, located in each file.
func sharedRuns(a, b fingerprint.Print, limits Limits) ([]Span, []Span, bool) {
	if len(a.Hashes) == 0 || len(b.Hashes) == 0 {
		return nil, nil, false
	}

	index := make(map[uint32][]int32, len(a.Hashes))
	for i, h := range a.Hashes {
		if !fingerprint.Informative(h) {
			continue
		}
		// Frames whose hash occurs everywhere carry no information about
		// alignment — silence is the usual culprit — so a hash that repeats
		// beyond a handful of frames is left out of the index entirely.
		if len(index[h]) > 8 {
			continue
		}
		index[h] = append(index[h], int32(i))
	}

	votes := make(map[int]int, len(b.Hashes))
	for j, h := range b.Hashes {
		if !fingerprint.Informative(h) {
			continue
		}
		for _, i := range index[h] {
			votes[int(i)-j]++
		}
	}
	if len(votes) == 0 {
		return nil, nil, false
	}

	type offset struct {
		shift int
		count int
	}
	ordered := make([]offset, 0, len(votes))
	for shift, count := range votes {
		ordered = append(ordered, offset{shift, count})
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].count != ordered[j].count {
			return ordered[i].count > ordered[j].count
		}
		return ordered[i].shift < ordered[j].shift
	})

	// Only the best few alignments are checked. A real match is at or near the
	// top of this list; walking the rest would be most of the cost of the pass
	// for none of the answer. A second intro is a real match too, so this has
	// to be wide enough to hold both — two stretches of shared audio put two
	// alignments near the top, not one.
	const checked = 12
	var found []run
	for _, cand := range ordered[:min(checked, len(ordered))] {
		found = append(found, runsAt(a.Hashes, b.Hashes, cand.shift, limits.MaxDistance)...)
	}
	if len(found) == 0 {
		return nil, nil, false
	}

	// Longest first, so where two alignments describe one stretch of audio it
	// is the better-measured of them that is kept.
	sort.Slice(found, func(i, j int) bool { return found[i].length > found[j].length })

	var runsA, runsB []Span
	for _, r := range found {
		spanA := Span{Start: a.At(r.startA), End: a.At(r.startA + r.length)}
		spanB := Span{Start: b.At(r.startB), End: b.At(r.startB + r.length)}
		if spanA.Length() < limits.Min || spanA.Length() > limits.Max {
			continue
		}
		// Neighbouring alignments find the same audio shifted by a frame. A
		// stretch overlapping one already taken is that, not another intro.
		if overlapsAny(runsA, spanA) || overlapsAny(runsB, spanB) {
			continue
		}
		runsA = append(runsA, spanA)
		runsB = append(runsB, spanB)
		if len(runsA) == maxRunsPerPair {
			break
		}
	}
	if len(runsA) == 0 {
		return nil, nil, false
	}
	return runsA, runsB, true
}

// run is one stretch of agreement at one alignment, in frames.
type run struct {
	startA, startB, length int
}

// runsAt walks two fingerprints at one alignment and returns every stretch
// where they agree.
//
// A run survives a few disagreeing frames — a cut, a dropped frame, one
// encoder's transient — and ends when they pile up, which is where the shared
// audio actually stops. Where the walk finds several, they are all returned:
// at an alignment that happens to fit both, a sting and a title sequence are
// two runs with the cold open disagreeing in between.
func runsAt(a, b []uint32, shift, maxDistance int) []run {
	const tolerated = 4 // consecutive disagreeing frames before a run is over

	// A run may skip over audio that says nothing, but not over much of it:
	// a second of silence inside an intro is a cut, and a minute of it is two
	// unrelated stretches of a file either side of a quiet passage.
	maxQuiet := int(5 * time.Second / fingerprint.FrameDuration)

	var (
		out      []run
		runStart = -1
		runEnd   = -1
		bad      int
		quiet    int
		informed int
	)
	// end closes the run being walked, keeping it if it was mostly audio that
	// said something: a run that was not is mostly a quiet passage two files
	// happen to share.
	end := func() {
		if runStart >= 0 && runEnd >= runStart {
			if length := runEnd - runStart + 1; informed*2 >= length {
				out = append(out, run{startA: runStart + shift, startB: runStart, length: length})
			}
		}
		runStart, runEnd, bad, quiet, informed = -1, -1, 0, 0, 0
	}

	for j := range b {
		i := j + shift
		if i < 0 {
			continue
		}
		if i >= len(a) {
			break
		}
		// Frames carrying no information are neither evidence nor
		// counter-evidence: they are stepped over, up to a limit. Counting
		// them as matches is what makes a detector report that every episode
		// of a show shares its every silent passage.
		if !fingerprint.Informative(a[i]) || !fingerprint.Informative(b[j]) {
			if runStart >= 0 {
				quiet++
				if quiet > maxQuiet {
					end()
				}
			}
			continue
		}
		if fingerprint.Distance(a[i], b[j]) <= maxDistance {
			bad, quiet = 0, 0
			if runStart < 0 {
				runStart, informed = j, 0
			}
			informed++
			runEnd = j
			continue
		}
		if runStart < 0 {
			continue
		}
		bad++
		if bad > tolerated {
			end()
		}
	}
	end()
	return out
}
