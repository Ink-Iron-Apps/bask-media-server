package scan

import (
	"context"
	"encoding/json"

	"github.com/inknironapps/bask-media-server/internal/ffprobe"
)

// probeVersion is raised whenever ffprobe.Info learns something new, so that
// files read by an older server are read once more.
const probeVersion = 1

// probe measures a file, from memory where the file has not changed.
//
// A library is scanned several times a day and almost nothing in it is new.
// Opening every file each time is thousands of small reads, and on a hard
// disk that is long enough to starve whatever else the machine is doing,
// playback included.
//
// Not being able to remember is not a reason to fail a scan: the file is
// simply measured again.
func (s *Scanner) probe(ctx context.Context, f found) (ffprobe.Info, error) {
	if s.DB != nil {
		answer, err := s.DB.Probe(ctx, f.path, f.size, f.mod, probeVersion)
		if err != nil && s.Log != nil {
			s.Log.Debug("could not look up what a file held", "path", f.path, "error", err)
		}
		if answer != nil {
			var info ffprobe.Info
			if err := json.Unmarshal(answer, &info); err == nil {
				return info, nil
			}
		}
	}

	info, err := s.Prober.Probe(ctx, f.path)
	if err != nil || s.DB == nil {
		return info, err
	}
	if answer, err := json.Marshal(info); err == nil {
		if err := s.DB.SaveProbe(ctx, f.path, f.size, f.mod, probeVersion, answer); err != nil && s.Log != nil {
			s.Log.Debug("could not remember what a file held", "path", f.path, "error", err)
		}
	}
	return info, nil
}
