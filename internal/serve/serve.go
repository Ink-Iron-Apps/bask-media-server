// Package serve sends files to clients.
//
// One copy of this rather than one per surface: the Plex-compatible API and
// the web interface both hand out the same media files and the same cached
// images, and range requests, conditional requests and If-Range are exactly
// the thing not to implement twice. http.ServeContent does all of it, and
// rule 1 of the resource budget — nothing reads a whole file — is kept here
// by never holding more than its copy buffer.
package serve

import (
	"net/http"
	"os"
	"time"

	"github.com/inknironapps/bask-media-server/internal/artwork"
)

// File sends a media file, with seeking.
//
// The error is the caller's to turn into a status: a missing file means the
// row outlived what was on disk, which is a 404 and a note for the next scan,
// not a server fault.
func File(w http.ResponseWriter, r *http.Request, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return err
	}
	w.Header().Set("Accept-Ranges", "bytes")
	http.ServeContent(w, r, path, info.ModTime(), file)
	return nil
}

// Image sends a cached poster or backdrop at the size asked for, rendering
// that size once if it has not been asked for before, with any badges drawn
// on it.
func Image(w http.ResponseWriter, r *http.Request, cache *artwork.Cache, key string, width, height int, badges ...string) error {
	file, err := cache.OpenBadged(r.Context(), key, width, height, badges)
	if err != nil {
		return err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return err
	}
	// Kept for an hour and then asked about, because the address names the
	// title and not the picture: a new poster, or a file replaced by one that
	// earns another badge, arrives at the same address. The tag is the name of
	// the rendition, which does change with the picture, so asking costs a
	// 304. Not the file's time, which moves whenever it is used.
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("ETag", `"`+info.Name()+`"`)
	http.ServeContent(w, r, info.Name(), time.Time{}, file)
	return nil
}

// Photo sends a picture from the library at the size asked for.
//
// Different from [Image] in where the picture lives: a poster was fetched and
// is in the cache, while a photograph is in the library and stays there —
// only the thumbnail is cached. Asking for no size at all serves the original
// file, which is what a client showing one picture full screen wants and what
// costs this server nothing but a copy.
func Photo(w http.ResponseWriter, r *http.Request, cache *artwork.Cache, path string, width, height, orientation int) error {
	file, err := cache.OpenFrom(r.Context(), path, width, height, orientation)
	if err != nil {
		return err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return err
	}
	// A thumbnail's name carries the source file's size and mtime as well as
	// the size asked for, so it can be kept as long as the original is
	// unchanged. The original itself is served under its own name and gets
	// the same treatment, because a photograph that changed is a different
	// mtime and so a different URL.
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
	return nil
}
