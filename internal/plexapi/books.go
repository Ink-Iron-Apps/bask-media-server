package plexapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/store"
)

// Audiobooks for Bask.
//
// Plex has no idea of a book, only of an album whose tracks each remember
// their own place, so there is nothing of its to imitate. These routes speak
// of whole books: one place in each, and chapters counted from its start
// whichever file they fall in.

type bookJSON struct {
	Key         string   `json:"key"`
	SectionID   int64    `json:"sectionId"`
	Title       string   `json:"title"`
	SortTitle   string   `json:"sortTitle"`
	Subtitle    string   `json:"subtitle,omitempty"`
	Author      string   `json:"author"`
	AuthorKey   string   `json:"authorKey"`
	Authors     []string `json:"authors"`
	Narrators   []string `json:"narrators"`
	Series      string   `json:"series,omitempty"`
	Position    string   `json:"seriesPosition,omitempty"`
	Year        int      `json:"year,omitempty"`
	Genres      []string `json:"genres"`
	Publisher   string   `json:"publisher,omitempty"`
	Language    string   `json:"language,omitempty"`
	Description string   `json:"description,omitempty"`
	ASIN        string   `json:"asin,omitempty"`
	Thumb       string   `json:"thumb,omitempty"`
	DurationMS  int64    `json:"durationMs"`
	AddedAt     int64    `json:"addedAt"`

	PlaceMS   int64 `json:"placeMs"`
	Finished  bool  `json:"finished"`
	UpdatedAt int64 `json:"updatedAt,omitempty"`

	Files    []bookFileJSON    `json:"files,omitempty"`
	Chapters []bookChapterJSON `json:"chapters,omitempty"`
}

type bookFileJSON struct {
	Key        string `json:"key"`
	PartKey    string `json:"partKey"`
	Title      string `json:"title"`
	Container  string `json:"container"`
	Size       int64  `json:"size"`
	StartMS    int64  `json:"startMs"`
	DurationMS int64  `json:"durationMs"`
}

type bookChapterJSON struct {
	Title   string `json:"title"`
	StartMS int64  `json:"startMs"`
	EndMS   int64  `json:"endMs"`
}

func bookFor(b store.BookSummary) bookJSON {
	key := strconv.FormatInt(b.Item.ID, 10)
	out := bookJSON{
		Key: key, SectionID: b.Item.SectionID, Title: b.Item.Title, SortTitle: b.Item.SortTitle,
		Subtitle: b.Book.Subtitle, Author: b.Author, AuthorKey: strconv.FormatInt(b.AuthorID, 10),
		Authors: orEmpty(b.Book.Authors), Narrators: orEmpty(b.Book.Narrators),
		Series: b.Book.Series, Position: b.Book.Position, Year: b.Item.Year, Genres: orEmpty(b.Item.Genres),
		Publisher: b.Book.Publisher, Language: b.Book.Language, ASIN: b.Book.ASIN,
		DurationMS: b.Duration.Milliseconds(), AddedAt: b.Item.AddedAt.Unix(),
	}
	if b.Item.PosterKey != "" {
		out.Thumb = "/library/metadata/" + key + "/thumb"
	}
	if b.Progress != nil {
		out.PlaceMS, out.Finished = b.Progress.Offset.Milliseconds(), b.Progress.Watched
		out.UpdatedAt = b.Progress.UpdatedAt.Unix()
	}
	return out
}

func orEmpty(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func (s *Server) books(w http.ResponseWriter, r *http.Request) {
	filter := store.BookFilter{}
	if raw := r.URL.Query().Get("section"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			http.Error(w, "bad section", http.StatusBadRequest)
			return
		}
		filter.SectionID = id
	}
	found, err := s.db(r.Context()).Books(r.Context(), userFrom(r.Context()).ID, filter)
	s.answerBooks(w, found, err)
}

func (s *Server) listening(w http.ResponseWriter, r *http.Request) {
	found, err := s.db(r.Context()).Listening(r.Context(), userFrom(r.Context()).ID, 0)
	s.answerBooks(w, found, err)
}

func (s *Server) answerBooks(w http.ResponseWriter, found []store.BookSummary, err error) {
	if err != nil {
		s.fail(w, "list books", err)
		return
	}
	out := make([]bookJSON, 0, len(found))
	for _, one := range found {
		out = append(out, bookFor(one))
	}
	answerJSON(w, map[string]any{"books": out})
}

func (s *Server) book(w http.ResponseWriter, r *http.Request) {
	found, ok := s.bookNamed(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	files, err := s.db(ctx).BookFiles(ctx, found.Item.ID)
	if err != nil {
		s.fail(w, "read book files", err)
		return
	}
	chapters, err := s.db(ctx).BookChapters(ctx, found.Item.ID, files)
	if err != nil {
		s.fail(w, "read book chapters", err)
		return
	}
	out := bookFor(*found)
	out.Description = found.Item.Summary
	for _, file := range files {
		if len(file.Item.Parts) == 0 {
			continue
		}
		part := file.Item.Parts[0]
		out.Files = append(out.Files, bookFileJSON{
			Key: strconv.FormatInt(file.Item.ID, 10), PartKey: "/library/parts/" + strconv.FormatInt(part.ID, 10),
			Title: file.Item.Title, Container: part.Container, Size: part.Size,
			StartMS: file.Start.Milliseconds(), DurationMS: file.Item.Duration.Milliseconds(),
		})
	}
	for _, c := range chapters {
		out.Chapters = append(out.Chapters, bookChapterJSON{
			Title: c.Title, StartMS: c.Start.Milliseconds(), EndMS: c.End.Milliseconds(),
		})
	}
	answerJSON(w, out)
}

func (s *Server) bookNamed(w http.ResponseWriter, r *http.Request) (*store.BookSummary, bool) {
	id, err := strconv.ParseInt(r.PathValue("key"), 10, 64)
	if err != nil {
		http.Error(w, "bad book", http.StatusBadRequest)
		return nil, false
	}
	found, err := s.db(r.Context()).Book(r.Context(), userFrom(r.Context()).ID, id)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "no such book", http.StatusNotFound)
		return nil, false
	}
	if err != nil {
		s.fail(w, "read book", err)
		return nil, false
	}
	return found, true
}

// saveBookPlace records where somebody has got to, counted from the start of
// the book. Finished says so outright; without it, the last minute does.
func (s *Server) saveBookPlace(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PlaceMS  int64 `json:"placeMs"`
		Finished *bool `json:"finished"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil || body.PlaceMS < 0 {
		http.Error(w, "bad place", http.StatusBadRequest)
		return
	}
	found, ok := s.bookNamed(w, r)
	if !ok {
		return
	}
	if err := keepBookPlace(r.Context(), s.db(r.Context()), userFrom(r.Context()).ID, found,
		time.Duration(body.PlaceMS)*time.Millisecond, body.Finished); err != nil {
		s.fail(w, "save place", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func keepBookPlace(ctx context.Context, db *store.DB, userID int64, b *store.BookSummary, place time.Duration, finished *bool) error {
	p := domain.Progress{UserID: userID, ItemID: b.Item.ID, Duration: b.Duration, Offset: min(place, b.Duration)}
	if finished != nil {
		p.Watched = *finished
		if *finished {
			p.Offset = b.Duration
		} else if domain.BookFinished(p.Offset, p.Duration) {
			// Marked as not finished from the very end means starting over.
			p.Offset = 0
		}
	}
	return db.SaveProgress(ctx, p)
}
