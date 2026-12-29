package plexapi

import (
	"errors"
	"io/fs"
	"os"
	"time"
)

// fileWait is how long a disk may take to say whether a file is there. One
// that was asleep takes longer, and is not worth holding up a page for.
const fileWait = 2 * time.Second

// checkFiles says of each file whether it is there and can be opened. One
// the disk was too slow about is left unsaid rather than guessed at.
func checkFiles(all []media) {
	type answer struct{ exists, accessible bool }
	deadline := time.After(fileWait)
	for m := range all {
		for p := range all[m].Part {
			one := &all[m].Part[p]
			if one.File == "" {
				continue
			}
			answers := make(chan answer, 1)
			go func(path string) {
				file, err := os.Open(path)
				if err == nil {
					_ = file.Close()
				}
				answers <- answer{exists: !errors.Is(err, fs.ErrNotExist), accessible: err == nil}
			}(one.File)
			select {
			case got := <-answers:
				one.Exists, one.Accessible = &got.exists, &got.accessible
			case <-deadline:
				return
			}
		}
	}
}
