package markers_test

import (
	"math/rand/v2"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/fingerprint"
	"github.com/inknironapps/bask-media-server/internal/markers"
)

// frames is how many fingerprint frames a duration covers, so a test can talk
// in seconds and leave the frame rate to the fingerprint package.
func frames(d time.Duration) int { return int(d / fingerprint.FrameDuration) }

// noise is audio nothing else shares: distinct hashes, deterministically so a
// failure is reproducible.
func noise(seed uint64, n int) []uint32 {
	r := rand.New(rand.NewPCG(seed, 0x9e3779b9))
	out := make([]uint32, n)
	for i := range out {
		out[i] = r.Uint32()
	}
	return out
}

// episode is an intro followed by content of its own, which is the shape the
// detector exists for.
func episode(itemID int64, intro []uint32, contentSeed uint64, content int) fingerprint.Print {
	hashes := make([]uint32, 0, len(intro)+content)
	hashes = append(hashes, intro...)
	hashes = append(hashes, noise(contentSeed, content)...)
	return fingerprint.Print{ItemID: itemID, Hashes: hashes}
}

// only is the one span an episode is expected to have. Most of these tests
// describe a show with a single intro, so saying so once keeps them reading as
// they did before an episode could have two.
func only(t *testing.T, spans map[int64][]markers.Span, itemID int64) markers.Span {
	t.Helper()
	list := spans[itemID]
	if len(list) != 1 {
		t.Fatalf("episode %d: got %d spans, want 1: %+v", itemID, len(list), list)
	}
	return list[0]
}

func TestFromAudioFindsWhatEpisodesShare(t *testing.T) {
	intro := noise(1, frames(80*time.Second))
	prints := []fingerprint.Print{
		episode(11, intro, 100, frames(5*time.Minute)),
		episode(12, intro, 200, frames(5*time.Minute)),
		episode(13, intro, 300, frames(5*time.Minute)),
	}

	spans := markers.FromAudio(prints, markers.IntroLimits)

	if len(spans) != 3 {
		t.Fatalf("got %d spans, want one per episode: %+v", len(spans), spans)
	}
	for id := range spans {
		span := only(t, spans, id)
		if span.Start > 2*fingerprint.FrameDuration {
			t.Errorf("episode %d: intro starts at %v, want the beginning", id, span.Start)
		}
		if diff := span.Length() - 80*time.Second; diff < -2*time.Second || diff > 2*time.Second {
			t.Errorf("episode %d: intro is %v, want about 80s", id, span.Length())
		}
	}
}

// Two episodes are routinely not encoded identically, so the same intro comes
// back with a few bits wrong per frame. A detector that needed exact equality
// would find nothing on a real library.
func TestFromAudioToleratesAnImperfectMatch(t *testing.T) {
	intro := noise(2, frames(90*time.Second))
	reencoded := make([]uint32, len(intro))
	r := rand.New(rand.NewPCG(7, 7))
	for i, h := range intro {
		// Up to three flipped bits out of 32, which is what a different
		// encoder of the same audio looks like.
		for range r.IntN(4) {
			h ^= 1 << uint(r.IntN(32))
		}
		reencoded[i] = h
	}

	prints := []fingerprint.Print{
		episode(21, intro, 100, frames(4*time.Minute)),
		episode(22, reencoded, 200, frames(4*time.Minute)),
	}

	spans := markers.FromAudio(prints, markers.IntroLimits)
	if len(spans) != 2 {
		t.Fatalf("a re-encode should still match: %+v", spans)
	}
	for id := range spans {
		if span := only(t, spans, id); span.Length() < 60*time.Second {
			t.Errorf("episode %d: matched only %v of a 90s intro", id, span.Length())
		}
	}
}

// Nothing in common means no marker. A button that skips the first ninety
// seconds of the episode is worse than no button.
func TestFromAudioClaimsNothingFromUnrelatedEpisodes(t *testing.T) {
	prints := []fingerprint.Print{
		{ItemID: 31, Hashes: noise(11, frames(5*time.Minute))},
		{ItemID: 32, Hashes: noise(12, frames(5*time.Minute))},
		{ItemID: 33, Hashes: noise(13, frames(5*time.Minute))},
	}

	if spans := markers.FromAudio(prints, markers.IntroLimits); len(spans) != 0 {
		t.Fatalf("unrelated audio produced markers: %+v", spans)
	}
}

// A show whose episodes share a two-second production logo has no intro, and
// the limits are what keep that from becoming one.
func TestFromAudioRejectsSomethingTooShortToBeAnIntro(t *testing.T) {
	logo := noise(3, frames(3*time.Second))
	prints := []fingerprint.Print{
		episode(41, logo, 100, frames(5*time.Minute)),
		episode(42, logo, 200, frames(5*time.Minute)),
	}

	if spans := markers.FromAudio(prints, markers.IntroLimits); len(spans) != 0 {
		t.Fatalf("a three-second match is not an intro: %+v", spans)
	}
}

// A single file has nothing to agree with, and an intro claimed from one file
// is an intro claimed from nothing.
func TestFromAudioNeedsMoreThanOneEpisode(t *testing.T) {
	intro := noise(4, frames(90*time.Second))
	prints := []fingerprint.Print{episode(51, intro, 100, frames(5*time.Minute))}

	if spans := markers.FromAudio(prints, markers.IntroLimits); len(spans) != 0 {
		t.Fatalf("one episode cannot corroborate itself: %+v", spans)
	}
}

// Credits are measured from the end of the file, so the fingerprint carries
// the offset it started at and the marker has to be reported in file time.
func TestFromAudioReportsPositionsInFileTime(t *testing.T) {
	outro := noise(5, frames(60*time.Second))
	content := frames(5 * time.Minute)
	offset := 14 * time.Minute

	tail := func(id int64, seed uint64) fingerprint.Print {
		hashes := append(noise(seed, content), outro...)
		return fingerprint.Print{ItemID: id, Offset: offset, Hashes: hashes}
	}
	spans := markers.FromAudio([]fingerprint.Print{tail(61, 100), tail(62, 200)}, markers.CreditsLimits)

	if len(spans) != 2 {
		t.Fatalf("got %d spans: %+v", len(spans), spans)
	}
	for id := range spans {
		span := only(t, spans, id)
		want := offset + time.Duration(content)*fingerprint.FrameDuration
		if diff := span.Start - want; diff < -2*time.Second || diff > 2*time.Second {
			t.Errorf("episode %d: credits start reported at %v, want about %v", id, span.Start, want)
		}
	}
}

func TestMarkersCarryTheirSource(t *testing.T) {
	spans := map[int64][]markers.Span{7: {
		{Start: 0, End: 20 * time.Second},
		{Start: 3 * time.Minute, End: 4 * time.Minute},
	}}

	out := markers.Markers(spans, domain.MarkerIntro)

	if len(out) != 2 {
		t.Fatalf("got %d markers, want one per span: %+v", len(out), out)
	}
	for _, m := range out {
		if m.Source != domain.SourceAudio || m.Type != domain.MarkerIntro {
			t.Errorf("marker = %+v", m)
		}
	}
	// In start order, so a client drawing buttons along a timeline gets them
	// in the order a viewer meets them.
	if out[0].Start > out[1].Start {
		t.Errorf("markers out of order: %+v", out)
	}
}

// A double intro is two shared stretches with a cold open between them, and
// the cold opens are not the same length, so the two land at two different
// alignments. Strange New Worlds is the show this exists for: a sting at the
// very start and the title sequence about four minutes in.
//
// Before this, the matcher kept the longest run of each pair and took the
// median across pairs, so the answer was the titles alone — and on a season
// whose pairs disagreed about which stretch was longest, the median ran from
// the start of the sting to the end of the titles, which is too long to be an
// intro and left the episode with no marker at all.
func TestFromAudioFindsBothHalvesOfADoubleIntro(t *testing.T) {
	var (
		sting  = noise(1, frames(20*time.Second))
		titles = noise(2, frames(75*time.Second))
	)

	// Each cold open is its own length, which is what puts the titles at a
	// different alignment in every pair.
	coldOpens := map[int64]time.Duration{
		71: 3 * time.Minute,
		72: 3*time.Minute + 30*time.Second,
		73: 2*time.Minute + 20*time.Second,
	}
	ids := []int64{71, 72, 73}

	prints := make([]fingerprint.Print, 0, len(ids))
	for _, id := range ids {
		cold := coldOpens[id]
		hashes := make([]uint32, 0, frames(10*time.Minute))
		hashes = append(hashes, sting...)
		hashes = append(hashes, noise(uint64(id)*10, frames(cold))...)
		hashes = append(hashes, titles...)
		hashes = append(hashes, noise(uint64(id)*10+1, frames(4*time.Minute))...)
		prints = append(prints, fingerprint.Print{ItemID: id, Hashes: hashes})
	}

	spans := markers.FromAudio(prints, markers.IntroLimits)

	for _, id := range ids {
		list := spans[id]
		if len(list) != 2 {
			t.Fatalf("episode %d: got %d spans, want the sting and the titles: %+v", id, len(list), list)
		}

		first, second := list[0], list[1]
		if first.Start > 2*fingerprint.FrameDuration {
			t.Errorf("episode %d: sting starts at %v, want the beginning", id, first.Start)
		}
		if diff := first.Length() - 20*time.Second; diff < -2*time.Second || diff > 2*time.Second {
			t.Errorf("episode %d: sting is %v, want about 20s", id, first.Length())
		}

		wantTitles := 20*time.Second + coldOpens[id]
		if diff := second.Start - wantTitles; diff < -2*time.Second || diff > 2*time.Second {
			t.Errorf("episode %d: titles start at %v, want about %v", id, second.Start, wantTitles)
		}
		if diff := second.Length() - 75*time.Second; diff < -2*time.Second || diff > 2*time.Second {
			t.Errorf("episode %d: titles are %v, want about 75s", id, second.Length())
		}
	}
}

// Two stretches a single pair happened to share are not two intros. With more
// than one pair to ask, a span only one of them proposed is dropped, which is
// what keeps a second Skip button from appearing over a coincidence.
func TestFromAudioNeedsMoreThanOnePairForASecondIntro(t *testing.T) {
	intro := noise(3, frames(60*time.Second))
	shared := noise(4, frames(40*time.Second))

	// Only 81 and 82 share the second stretch; 83 has content of its own
	// where they have it.
	build := func(id int64, second []uint32) fingerprint.Print {
		hashes := make([]uint32, 0, frames(8*time.Minute))
		hashes = append(hashes, intro...)
		hashes = append(hashes, noise(uint64(id)*100, frames(90*time.Second))...)
		hashes = append(hashes, second...)
		hashes = append(hashes, noise(uint64(id)*100+1, frames(4*time.Minute))...)
		return fingerprint.Print{ItemID: id, Hashes: hashes}
	}
	prints := []fingerprint.Print{
		build(81, shared),
		build(82, shared),
		build(83, noise(9, frames(40*time.Second))),
	}

	spans := markers.FromAudio(prints, markers.IntroLimits)

	for _, id := range []int64{81, 82, 83} {
		span := only(t, spans, id)
		if span.Start > 2*fingerprint.FrameDuration {
			t.Errorf("episode %d: intro starts at %v, want the beginning", id, span.Start)
		}
	}
}

// With one other episode to compare against there is no corroboration to be
// had, so both stretches that single pair shares are kept. The alternative is
// a two-episode season — a show still downloading, or one that really has two
// episodes — losing half of a double intro for want of a third file.
func TestFromAudioKeepsBothStretchesOfASinglePair(t *testing.T) {
	var (
		sting  = noise(5, frames(25*time.Second))
		titles = noise(6, frames(70*time.Second))
	)

	build := func(id int64, cold time.Duration) fingerprint.Print {
		hashes := make([]uint32, 0, frames(9*time.Minute))
		hashes = append(hashes, sting...)
		hashes = append(hashes, noise(uint64(id)*10, frames(cold))...)
		hashes = append(hashes, titles...)
		hashes = append(hashes, noise(uint64(id)*10+1, frames(4*time.Minute))...)
		return fingerprint.Print{ItemID: id, Hashes: hashes}
	}
	prints := []fingerprint.Print{
		build(91, 2*time.Minute),
		build(92, 2*time.Minute+40*time.Second),
	}

	spans := markers.FromAudio(prints, markers.IntroLimits)

	for _, id := range []int64{91, 92} {
		if list := spans[id]; len(list) != 2 {
			t.Fatalf("episode %d: got %d spans, want both: %+v", id, len(list), list)
		}
	}
	if start := spans[91][0].Start; start > 2*fingerprint.FrameDuration {
		t.Errorf("sting starts at %v, want the beginning", start)
	}
	if diff := spans[91][1].Start - (25*time.Second + 2*time.Minute); diff < -2*time.Second || diff > 2*time.Second {
		t.Errorf("titles start at %v, want about 2m25s", spans[91][1].Start)
	}
}
