package scan

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/store"
)

func TestBookPlacedFromItsFolders(t *testing.T) {
	root := filepath.FromSlash("/books")
	at := func(parts string) string { return filepath.Join(root, filepath.FromSlash(parts)) }
	tests := []struct {
		name, path, folder             string
		author, series, position, book string
		asin, part                     string
		number, disc                   int
		single                         bool
	}{
		{
			name: "author, series and book", path: "A.F. Steadman/Skandar/3 Skandar and the Chaos Trials [B0CQ328WSQ]/Skandar and the Chaos Trials [B0CQ328WSQ] - 04 - Chapter One_ The Storm.m4a",
			folder: "A.F. Steadman/Skandar/3 Skandar and the Chaos Trials [B0CQ328WSQ]", author: "A.F. Steadman", series: "Skandar", position: "3",
			book: "Skandar and the Chaos Trials", asin: "B0CQ328WSQ", number: 4, part: "Chapter One: The Storm",
		},
		{
			name: "between two books", path: "Craig Alanson/Expeditionary Force/3.5 - Trouble on Paradise/05 - CHAPTER ONE.m4a",
			folder: "Craig Alanson/Expeditionary Force/3.5 - Trouble on Paradise", author: "Craig Alanson", series: "Expeditionary Force", position: "3.5",
			book: "Trouble on Paradise", number: 5, part: "CHAPTER ONE",
		},
		{
			name: "no series", path: "Andy Weir/The Martian [B00B5HZGUG]/The Martian [B00B5HZGUG] - 001 - Sol 6.m4a",
			folder: "Andy Weir/The Martian [B00B5HZGUG]", author: "Andy Weir", book: "The Martian", asin: "B00B5HZGUG", number: 1, part: "Sol 6",
		},
		{
			name: "a title that is a number is not a place in a series", path: "George Orwell/1984 The Novel/01 - One.mp3",
			folder: "George Orwell/1984 The Novel", author: "George Orwell", book: "1984 The Novel", number: 1, part: "One",
		},
		{
			name: "a disc folder belongs to the book above it", path: "Drew Karpyshyn/Star Wars_ Legends/Revan/CD2/03 - Track.mp3",
			folder: "Drew Karpyshyn/Star Wars_ Legends/Revan", author: "Drew Karpyshyn", series: "Star Wars: Legends", book: "Revan", disc: 2, number: 3, part: "Track",
		},
		{
			name: "whole books side by side", path: "Terry Pratchett/Mort.m4b",
			folder: "Terry Pratchett/Mort.m4b", author: "Terry Pratchett", book: "Mort", single: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ParseBook(root, at(tt.path), nil)
			want := BookFile{
				Folder: at(tt.folder), Single: tt.single, Author: tt.author, Title: tt.book, Series: tt.series,
				Position: tt.position, ASIN: tt.asin, Disc: tt.disc, Number: tt.number, Part: tt.part,
			}
			if got != want {
				t.Errorf("got  %+v\nwant %+v", got, want)
			}
		})
	}
}

const shelfJSON = `{"tags":["Kids"],"chapters":[
  {"id":0,"start":0,"end":15.5,"title":"1 - Gateway: Opening Credits"},
  {"id":1,"start":15.5,"end":40,"title":"2 - Gateway: Chapter 1: The Door"}],
  "title":"Gateway: Expeditionary Force, Book 18 (Unabridged)","subtitle":"Expeditionary Force, Book 18",
  "authors":["Craig Alanson"],"narrators":["R.C. Bray"],"series":["Expeditionary Force #18"],
  "genres":["Space Opera"],"publishedYear":"2025","publisher":"Podium","description":"<p>One.</p><p>Two &amp; three.</p>","asin":"B0EXAMPLE1"}`

const audibleJSON = `{"asin":"B0EXAMPLE1","title":"Gateway","subtitle":"Expeditionary Force, Book 18","language":"english",
  "authors":[{"name":"Someone Else"}],"release_date":"2024-01-02","publisher_name":"Other",
  "series":[{"title":"Expeditionary Force","sequence":"18"}]}`

func TestBookDetailsAreReadFromBesideTheBook(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{"metadata.json": shelfJSON, "Gateway.metadata.json": audibleJSON} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := bookDetailsIn(dir)
	if got == nil {
		t.Fatal("nothing read")
	}
	if got.Title != "Gateway" || got.Series != "Expeditionary Force" || got.Position != "18" {
		t.Errorf("title %q, series %q, position %q", got.Title, got.Series, got.Position)
	}
	if got.Year != 2025 || got.Publisher != "Podium" || got.Authors[0] != "Craig Alanson" {
		t.Errorf("the corrected file should win: %+v", got)
	}
	if got.Language != "English" {
		t.Errorf("language %q, want what only the other file says", got.Language)
	}
	if got.Description != "One.\n\nTwo & three." {
		t.Errorf("description %q", got.Description)
	}
	if len(got.Chapters) != 2 || got.Chapters[1].Title != "Chapter 1: The Door" || got.Chapters[1].Start != 15500*time.Millisecond {
		t.Errorf("chapters %+v", got.Chapters)
	}
}

// books scans a small library, whose files have no length because nothing
// here probes them, and gives them one.
func bookLibrary(t *testing.T) (*store.DB, *Scanner, domain.Section, string, int64) {
	t.Helper()
	ctx, root := context.Background(), t.TempDir()
	folder := filepath.Join(root, "Books", "Craig Alanson", "Expeditionary Force", "18 Gateway [B0EXAMPLE1]")
	put := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"Gateway - 02 - Two.m4a", "Gateway - 10 - Ten.m4a", "Gateway - 01 - One.m4a"} {
		put(filepath.Join(folder, name), name)
	}
	put(filepath.Join(folder, "metadata.json"), shelfJSON)
	put(filepath.Join(root, "Books", "Andy Weir", "The Martian [B00B5HZGUG]", "01 - A.m4a"), "a")
	put(filepath.Join(root, "Books", "Andy Weir", "The Martian [B082BHJMFF]", "01 - A.m4a"), "b")

	db, err := store.Open(ctx, filepath.Join(root, "bms.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	section, err := db.CreateSection(ctx, "Audiobooks", domain.SectionAudiobooks, []string{filepath.Join(root, "Books")})
	if err != nil {
		t.Fatal(err)
	}
	scanner := &Scanner{DB: db, Workers: 1}
	if _, err := scanner.Section(ctx, *section); err != nil {
		t.Fatal(err)
	}
	user, err := db.CreateUser(ctx, "listener", false)
	if err != nil {
		t.Fatal(err)
	}
	return db, scanner, *section, folder, user.ID
}

func TestAudiobookLibrary(t *testing.T) {
	ctx := context.Background()
	db, scanner, section, folder, user := bookLibrary(t)

	books, err := db.Books(ctx, user, store.BookFilter{SectionID: section.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 3 {
		t.Fatalf("got %d books, want 3: two readings of one novel are two books", len(books))
	}
	gateway := books[0]
	if gateway.Item.Title != "Gateway" || gateway.Author != "Craig Alanson" || gateway.Book.Narrators[0] != "R.C. Bray" ||
		gateway.Book.Position != "18" || gateway.Files != 3 || gateway.Item.Summary == "" {
		t.Errorf("got %+v", gateway)
	}
	files, err := db.BookFiles(ctx, gateway.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if files[0].Item.Title != "One" || files[1].Item.Title != "Two" || files[2].Item.Title != "Ten" {
		t.Errorf("files out of order: %+v", files)
	}
	chapters, err := db.BookChapters(ctx, gateway.Item.ID, files)
	if err != nil || len(chapters) != 2 || chapters[0].Title != "Opening Credits" {
		t.Errorf("chapters %+v, %v", chapters, err)
	}

	// Moving a book keeps the book, and with it everybody's place.
	moved := filepath.Join(filepath.Dir(folder), "18 - Gateway")
	if err := os.Rename(folder, moved); err != nil {
		t.Fatal(err)
	}
	if _, err := scanner.Section(ctx, section); err != nil {
		t.Fatal(err)
	}
	again, err := db.Book(ctx, user, gateway.Item.ID)
	if err != nil {
		t.Fatalf("the moved book is a different one: %v", err)
	}
	if again.Book.Folder != moved || again.Files != 3 {
		t.Errorf("got folder %q with %d files", again.Book.Folder, again.Files)
	}

	// A corrected title follows, on the same book.
	fixed := `{"title":"Gateway Renamed","authors":["Craig Alanson"],"publishedYear":"2025"}`
	if err := os.WriteFile(filepath.Join(moved, "metadata.json"), []byte(fixed), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := scanner.Section(ctx, section); err != nil {
		t.Fatal(err)
	}
	if again, err = db.Book(ctx, user, gateway.Item.ID); err != nil || again.Item.Title != "Gateway Renamed" {
		t.Errorf("got %+v, %v", again, err)
	}
	if books, _ = db.Books(ctx, user, store.BookFilter{}); len(books) != 3 {
		t.Errorf("got %d books after two rescans, want 3", len(books))
	}
}
