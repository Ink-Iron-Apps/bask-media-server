package jobs

import (
	"context"
	"errors"
)

// ScanLibrary looks at a whole library, or every library for zero. A scan
// that is already running is an answer rather than a failure: whoever asked
// wants the library looked at, and it is being looked at.
func (r *Runner) ScanLibrary(ctx context.Context, sectionID int64) error {
	_, err := r.Start(ctx, KindScan, sectionID)
	if errors.Is(err, ErrBusy) {
		return nil
	}
	return err
}
