package scan

import "testing"

func TestEpisodeNamesWithoutTheRelease(t *testing.T) {
	for base, want := range map[string]string{
		"Arrow.S01E01.Pilot.1080p.WEB-DL.DD5.1.H.264-ECI":                    "Pilot",
		"Arrow.S02E03.720p.x265-ZMNT":                                        "Episode 3",
		"Arrow - S04E07 - Brotherhood Bluray-1080p":                          "Brotherhood",
		"Cosmos (2014) - S01E07 - The Clean Room SDTV":                       "The Clean Room",
		"The Curse of Oak Island - S02E01 - Once In, Forever In WEBDL-1080p": "Once In, Forever In",
		"Show - S01E02 - Name [Bluray-1080p][x265]":                          "Name",
		"Show.S01E02.Name.PROPER.AMZN.WEB-DL.1080p":                          "Name",
		"Show.S01E02.Name.WEB.h264-GRP":                                      "Name",
		"Show - S01E02 - The Web":                                            "The Web",
		"Show - S01E02 - A Proper Send-Off":                                  "A Proper Send-Off",
		"Show - S01E02 - 1080 Degrees":                                       "1080 Degrees",
		"S01E01 - Part 1":                                                    "Part 1",
		"Show - S01E02":                                                      "Episode 2",
	} {
		number := 2
		switch base[:5] {
		case "Arrow":
			number = 3
		}
		if got := episodeName(base, number); got != want {
			t.Errorf("%q is %q, want %q", base, got, want)
		}
	}
}
