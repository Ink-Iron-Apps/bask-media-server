package store

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// aBook is a book of three files of ten, twenty and thirty minutes.
func aBook(t *testing.T) (*DB, int64, *BookSummary, []domain.BookPlace) {
	t.Helper()
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "bms.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	section, err := db.CreateSection(ctx, "Audiobooks", domain.SectionAudiobooks, []string{"/books"})
	if err != nil {
		t.Fatal(err)
	}
	var found []Found
	for i := 1; i <= 3; i++ {
		found = append(found, Found{
			SectionID: section.ID, Kind: domain.KindTrack, Artist: "Author", Album: "Book", Title: fmt.Sprint("Part ", i),
			TrackNum: i, Path: fmt.Sprintf("/books/Author/Book/%d.m4a", i), Container: "m4a",
			Duration: time.Duration(i) * 10 * time.Minute, Book: &domain.Book{Folder: "/books/Author/Book"},
		})
	}
	writer := db.NewWriter(0)
	if err := writer.AddAll(ctx, found); err != nil {
		t.Fatal(err)
	}
	user, err := db.CreateUser(ctx, "listener", false)
	if err != nil {
		t.Fatal(err)
	}
	books, err := db.Books(ctx, user.ID, BookFilter{})
	if err != nil || len(books) != 1 {
		t.Fatalf("got %d books, %v", len(books), err)
	}
	files, err := db.BookFiles(ctx, books[0].Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	return db, user.ID, &books[0], files
}

func TestOnePlacePerBook(t *testing.T) {
	ctx := context.Background()
	db, user, book, files := aBook(t)
	place := func() *domain.Progress {
		t.Helper()
		b, err := db.Book(ctx, user, book.Item.ID)
		if err != nil {
			t.Fatal(err)
		}
		return b.Progress
	}
	report := func(file int, offset time.Duration, watched bool) {
		t.Helper()
		item := files[file].Item
		if err := db.SaveProgress(ctx, domain.Progress{
			UserID: user, ItemID: item.ID, Offset: offset, Duration: item.Duration, Watched: watched,
		}); err != nil {
			t.Fatal(err)
		}
	}

	if book.Duration != time.Hour || place() != nil {
		t.Fatalf("duration %s, place %+v", book.Duration, place())
	}
	report(1, 5*time.Minute, false)
	if got := place(); got == nil || got.Offset != 15*time.Minute || got.Watched {
		t.Errorf("five minutes into the second file is %+v, want 15m", got)
	}
	report(0, 0, false)
	if got := place(); got.Offset != 15*time.Minute {
		t.Errorf("a file marked unheard moved the place to %s", got.Offset)
	}

	listening, err := db.Listening(ctx, user, 0)
	if err != nil || len(listening) != 1 {
		t.Errorf("listening to %d books, %v", len(listening), err)
	}
	if row, err := db.ContinueWatching(ctx, user, 0); err != nil || len(row) != 0 {
		t.Errorf("a book is in the row of films: %+v, %v", row, err)
	}

	// Nine tenths of the last file is not the end of the book.
	report(2, 27*time.Minute, false)
	if got := place(); got.Watched || got.Offset != 57*time.Minute {
		t.Errorf("three minutes from the end is %+v", got)
	}
	report(2, 30*time.Minute, true)
	if got := place(); !got.Watched || got.ViewCount != 1 {
		t.Errorf("the end of the last file is %+v", got)
	}
	if listening, _ = db.Listening(ctx, user, 0); len(listening) != 0 {
		t.Error("a finished book is still being listened to")
	}

	// And reported as a whole book, which is how Bask does it.
	if err := db.SaveProgress(ctx, domain.Progress{UserID: user, ItemID: book.Item.ID, Offset: 56 * time.Minute}); err != nil {
		t.Fatal(err)
	}
	if got := place(); got.Watched || got.Offset != 56*time.Minute || got.Duration != time.Hour {
		t.Errorf("got %+v", got)
	}
}

func TestChosenChaptersSurviveARescan(t *testing.T) {
	ctx := context.Background()
	db, _, book, files := aBook(t)

	chapters, err := db.BookChapters(ctx, book.Item.ID, files)
	if err != nil || len(chapters) != 3 || chapters[2].Start != 30*time.Minute || chapters[2].End != time.Hour {
		t.Fatalf("a chapter per file: %+v, %v", chapters, err)
	}
	mine := []domain.Chapter{{Index: 1, Title: "Mine", End: time.Hour}}
	if err := db.SetBookChapters(ctx, book.Item.ID, mine); err != nil {
		t.Fatal(err)
	}
	writer := db.NewWriter(0)
	if err := writer.AddAll(ctx, []Found{{
		SectionID: book.Item.SectionID, Kind: domain.KindTrack, Artist: "Author", Album: "Book", Title: "Part 1", TrackNum: 1,
		Path: "/books/Author/Book/1.m4a", Container: "m4a", Duration: 10 * time.Minute,
		Book: &domain.Book{Folder: "/books/Author/Book"}, BookChapters: []domain.Chapter{{Index: 1, Title: "Theirs", End: time.Minute}},
	}}); err != nil {
		t.Fatal(err)
	}
	if chapters, _ = db.BookChapters(ctx, book.Item.ID, files); len(chapters) != 1 || chapters[0].Title != "Mine" {
		t.Errorf("got %+v", chapters)
	}
	if err := db.SetBookChapters(ctx, files[0].Item.ID, mine); err != ErrNotFound {
		t.Errorf("a file is not a book: %v", err)
	}
}

func TestProgressInFilesComesOverAsAPlaceInTheBook(t *testing.T) {
	ctx := context.Background()
	db, user, book, files := aBook(t)
	bring := func(at int64, progress ...domain.Progress) *domain.Progress {
		t.Helper()
		for i := range progress {
			progress[i].UserID, progress[i].UpdatedAt = user, time.Unix(at, 0)
		}
		if _, err := db.ImportProgress(ctx, progress); err != nil {
			t.Fatal(err)
		}
		got, err := db.Book(ctx, user, book.Item.ID)
		if err != nil || got.Progress == nil {
			t.Fatalf("no place in the book: %v", err)
		}
		return got.Progress
	}
	heard := func(file int) domain.Progress {
		return domain.Progress{ItemID: files[file].Item.ID, Offset: files[file].Item.Duration, Duration: files[file].Item.Duration, Watched: true}
	}
	if got := bring(1000, heard(1), heard(0)); got.Offset != 30*time.Minute || got.Watched {
		t.Errorf("two files heard is %+v, want 30m", got)
	}
	if got := bring(2000, domain.Progress{ItemID: files[2].Item.ID, Offset: 4 * time.Minute}); got.Offset != 34*time.Minute {
		t.Errorf("four minutes into the third is %+v, want 34m", got)
	}
	if got := bring(500, heard(0)); got.Offset != 34*time.Minute {
		t.Errorf("something older moved the place to %s", got.Offset)
	}
	if got := bring(3000, heard(2)); !got.Watched {
		t.Errorf("the last file heard is %+v", got)
	}
}
