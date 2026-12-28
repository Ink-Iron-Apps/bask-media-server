package scan

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// Place is a folder inside a library, with the library root it is under.
type Place struct {
	Root string
	Dir  string
}

// foldCase is whether two spellings of a path that differ only in case are
// the same file. They are on Windows, where the program naming a folder and
// the library holding it often disagree about capitals.
const foldCase = runtime.GOOS == "windows"

func sameName(a, b string) bool {
	if foldCase {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// under returns what is left of path below dir, and whether it is there at
// all. The folder itself is under itself, with nothing left.
func under(dir, path string) (string, bool) {
	dir, path = filepath.Clean(dir), filepath.Clean(path)
	if sameName(dir, path) {
		return "", true
	}
	prefix := dir
	if !os.IsPathSeparator(prefix[len(prefix)-1]) {
		prefix += string(filepath.Separator)
	}
	if len(path) <= len(prefix) || !sameName(path[:len(prefix)], prefix) {
		return "", false
	}
	return path[len(prefix):], true
}

func anyHolds(places []Place, path string) bool {
	for _, place := range places {
		if _, ok := under(place.Dir, path); ok {
			return true
		}
	}
	return false
}

// Locate turns a path another program named into the folders of this library
// it could mean.
//
// A path inside one of the library's roots is that folder. Anything else was
// named by a program that sees the same files under another address — a
// container's /media/movies for this machine's P:\Movies — so its last folder
// is looked for under every root. Guessing is safe here because a scan only
// ever records what is on disk: a folder that is not there and never was
// changes nothing.
func Locate(section domain.Section, path string) []Place {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	for _, root := range section.Roots {
		if rest, ok := under(root, path); ok {
			return []Place{{Root: root, Dir: folderOf(section.Kind, root, rest)}}
		}
	}

	// Split on both separators, because the other program may be on another
	// operating system.
	parts := strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) > 1 && isFile(section.Kind, parts[len(parts)-1]) {
		parts = parts[:len(parts)-1]
	}
	if len(parts) == 0 {
		return nil
	}
	name := parts[len(parts)-1]
	if name == "." || name == ".." {
		return nil
	}
	var out []Place
	for _, root := range section.Roots {
		out = append(out, Place{Root: root, Dir: folderOf(section.Kind, root, name)})
	}
	return out
}

// Holds reports whether a path is inside one of this library's folders.
func Holds(section domain.Section, path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	for _, root := range section.Roots {
		if _, ok := under(root, path); ok {
			return true
		}
	}
	return false
}

// folderOf is the folder a path below a root names, spelled the way the disk
// spells it. Files are rows by exact path, so walking a folder under another
// capitalisation would add everything in it a second time.
func folderOf(kind domain.SectionKind, root, rest string) string {
	dir := root
	if rest == "" {
		return dir
	}
	parts := strings.Split(rest, string(filepath.Separator))
	if isFile(kind, parts[len(parts)-1]) {
		parts = parts[:len(parts)-1]
	}
	for _, part := range parts {
		dir = filepath.Join(dir, spelled(dir, part))
	}
	return dir
}

func spelled(dir, name string) string {
	if !foldCase {
		return name
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return name
	}
	found := name
	for _, entry := range entries {
		if entry.Name() == name {
			return name
		}
		if strings.EqualFold(entry.Name(), name) {
			found = entry.Name()
		}
	}
	return found
}

// isFile reads a name rather than the disk, because the file may be the thing
// that was just deleted.
func isFile(kind domain.SectionKind, name string) bool {
	return (&Scanner{}).wanted(kind, name)
}

// Folders scans part of a library: what is in these folders is written, what
// was in them and is gone is removed, and the rest is not looked at.
func (s *Scanner) Folders(ctx context.Context, section domain.Section, places []Place) (Result, error) {
	reachable := make([]Place, 0, len(places))
	for _, place := range places {
		if !s.canLook(place) || anyHolds(reachable, place.Dir) {
			continue
		}
		reachable = append(reachable, place)
	}
	if len(reachable) == 0 {
		return Result{}, nil
	}
	return s.run(ctx, section, reachable)
}

// canLook reports whether an absent file in this folder would mean a deleted
// one. A drive that is unplugged has no files in it either, and must not
// empty the library.
func (s *Scanner) canLook(place Place) bool {
	_, err := os.ReadDir(place.Root)
	if err == nil {
		_, err = os.ReadDir(place.Dir)
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
	}
	if err != nil && s.Log != nil {
		s.Log.Warn("not scanning a folder that cannot be read", "path", place.Dir, "error", err)
	}
	return err == nil
}
