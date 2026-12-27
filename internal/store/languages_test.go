package store

import (
	"testing"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

func TestTheBestSubtitleIsTheOneTurnedOn(t *testing.T) {
	inside := domain.Subtitle{Language: "eng", Codec: "subrip"}
	with := func(change func(*domain.Subtitle)) domain.Subtitle {
		sub := inside
		change(&sub)
		return sub
	}
	// Best first.
	order := []struct {
		name string
		sub  domain.Subtitle
	}{
		{"inside the file", inside},
		{"for the hard of hearing", with(func(s *domain.Subtitle) { s.Hearing = true })},
		{"beside the file", with(func(s *domain.Subtitle) { s.External = true })},
		{"pictures", with(func(s *domain.Subtitle) { s.Codec = "hdmv_pgs_subtitle" })},
		{"foreign parts only", with(func(s *domain.Subtitle) { s.Forced = true })},
		{"no language given", with(func(s *domain.Subtitle) { s.Language = "" })},
	}
	for i := 1; i < len(order); i++ {
		better, worse := subtitleRank(order[i-1].sub, "eng"), subtitleRank(order[i].sub, "eng")
		if better <= worse || worse == 0 {
			t.Errorf("%s (%d) should come before %s (%d)", order[i-1].name, better, order[i].name, worse)
		}
	}
	for name, sub := range map[string]domain.Subtitle{
		"another language": with(func(s *domain.Subtitle) { s.Language = "fre" }),
		"a commentary":     with(func(s *domain.Subtitle) { s.Title = "Director's Commentary" }),
	} {
		if got := subtitleRank(sub, "eng"); got != 0 {
			t.Errorf("%s ranks %d", name, got)
		}
	}
	if got := subtitleRank(inside, ""); got != 0 {
		t.Errorf("with no language wanted it ranks %d", got)
	}
}

func TestThePreferredLanguageIsHeardUnlessAnotherWasChosen(t *testing.T) {
	file := func() []domain.Stream {
		return []domain.Stream{
			{PartID: 1, Index: 0, Video: true},
			{PartID: 1, Index: 1, Language: "eng", Title: "Commentary"},
			{PartID: 1, Index: 2, Language: "jpn", Default: true},
			{PartID: 1, Index: 3, Language: "eng"},
		}
	}
	heard := func(streams []domain.Stream, language string) int {
		selectAudio(streams, language)
		found := -1
		for _, st := range streams {
			if st.Selected {
				if found >= 0 {
					t.Error("two are selected")
				}
				found = st.Index
			}
		}
		return found
	}
	if got := heard(file(), ""); got != 2 {
		t.Errorf("with no preference stream %d is heard", got)
	}
	if got := heard(file(), "eng"); got != 3 {
		t.Errorf("preferring English stream %d is heard", got)
	}
	if got := heard(file(), "fre"); got != 2 {
		t.Errorf("preferring what is not there stream %d is heard", got)
	}
	chose := file()
	chose[1].Selected = true
	if got := heard(chose, "eng"); got != 1 {
		t.Errorf("having chosen the commentary stream %d is heard", got)
	}
}
