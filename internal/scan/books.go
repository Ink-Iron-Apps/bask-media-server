package scan

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/store"
)

// BookDetails is what the files beside a book say about it.
//
// Two are read. Audiobookshelf writes metadata.json, which holds what somebody
// corrected by hand, and downloaders keep Audible's own record as
// "<title>.metadata.json". The first wins wherever it has an answer.
type BookDetails struct {
	Title       string
	Subtitle    string
	Authors     []string
	Narrators   []string
	Series      string
	Position    string
	Genres      []string
	Tags        []string
	Year        int
	Publisher   string
	Description string
	Language    string
	ASIN        string
	ISBN        string
	Chapters    []domain.Chapter
}

// BookFile is one file of an audiobook, placed.
type BookFile struct {
	// Folder is the book's identity: its folder, or the file itself where a
	// book is a single file sitting beside other books.
	Folder string
	Single bool

	Author string
	Title  string

	Series   string
	Position string
	ASIN     string

	Disc   int
	Number int
	// Part is the file's own name with the book's title and number taken
	// off, which is a chapter's title where the files are chapters.
	Part string

	Details *BookDetails
}

// UnknownAuthor is where a book is filed when nothing names who wrote it.
const UnknownAuthor = "Unknown Author"

// maxBookDetails bounds a details file. Audible's are about ten kilobytes and
// Audiobookshelf's grow with the chapters; past this it is something else.
const maxBookDetails = 4 << 20

var (
	// "[B0DVJ5WJ2X]" or "[1774248247]", Audible's id at the end of a name.
	bookID = regexp.MustCompile(`\s*\[([A-Z0-9]{10})\]\s*$`)
	// "3 Paradise", "0.5 Camp Cacophony", "1-3 The Trilogy", "01 - The Nine
	// Bridges": where a book comes in its series.
	bookPosition = regexp.MustCompile(`^(\d{1,3}(?:\.\d{1,2})?(?:-\d{1,3}(?:\.\d{1,2})?)?)(?:\s+-\s+|\.\s+|\s+)(.+)$`)
	// A file with its place in the middle of its name: "Title [ID] - 04 - Chapter One".
	bookPart = regexp.MustCompile(`^.* - (\d{1,4})(?: - (.*))?$`)
	// "3 - Skandar: Chapter One", as tags and chapter lists number them.
	numberedTitle = regexp.MustCompile(`^\d{1,4}\s+-\s+(.+)$`)
	// "Expeditionary Force #12", which is how Audiobookshelf writes a series.
	numberedSeries = regexp.MustCompile(`^(.*?)\s*#([0-9][0-9.\-]*)$`)
	htmlTag        = regexp.MustCompile(`<[^>]*>`)
	htmlBreak      = regexp.MustCompile(`(?i)<br\s*/?>|</p>`)
	blankLines     = regexp.MustCompile(`\n{3,}`)
)

// ParseBook places one file of an audiobook library from where it sits.
//
// The layouts read are the ones Audiobookshelf documents and every downloader
// writes: Author/Series/Book, Author/Book, and a book as one file directly
// under its author. The folder is what says which files belong together; the
// details say what the book is called.
func ParseBook(root, path string, details *BookDetails) BookFile {
	dir := filepath.Dir(path)
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	out := BookFile{}
	if m := discDir.FindStringSubmatch(filepath.Base(dir)); m != nil && withinRoot(root, dir) {
		out.Disc, _ = strconv.Atoi(m[1])
		dir = filepath.Dir(dir)
	}

	var above []string
	if rel, err := filepath.Rel(root, dir); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		above = strings.Split(filepath.ToSlash(rel), "/")
	}

	out.Folder = dir
	name := ""
	switch len(above) {
	case 0:
		// Loose at the top of the library: a book of one file.
		out.Folder, out.Single, name = path, true, base
	case 1:
		// Directly under one folder. That folder is the author where the
		// files are whole books, and the book itself where they are parts of
		// one. A numbered file is a part, and so is one with details beside it.
		if details != nil || isBookPart(base) {
			name = above[0]
			break
		}
		out.Folder, out.Single, name = path, true, base
		out.Author = bookName(above[0])
	default:
		out.Author, name = bookName(above[0]), above[len(above)-1]
		if len(above) > 2 {
			out.Series = bookName(above[len(above)-2])
		}
	}

	if m := bookID.FindStringSubmatch(name); m != nil {
		out.ASIN = m[1]
		name = strings.TrimSpace(bookID.ReplaceAllString(name, ""))
	}
	if out.Series != "" {
		// Only inside a series: "1984" and "11 22 63" are titles.
		if m := bookPosition.FindStringSubmatch(name); m != nil {
			out.Position, name = m[1], m[2]
		}
	}
	out.Title = bookName(name)

	if details != nil {
		// A file loose beside other books is not described by a details file
		// in the folder they share.
		if !out.Single {
			out.Details = details
			out.Title = first(details.Title, out.Title)
			out.ASIN = first(details.ASIN, out.ASIN)
			if details.Series != "" {
				out.Series, out.Position = details.Series, first(details.Position, out.Position)
			}
			if out.Author == "" && len(details.Authors) > 0 {
				out.Author = details.Authors[0]
			}
		}
	}

	if !out.Single {
		out.Number, out.Part = partOf(base)
	}
	return out
}

// isBookPart reports whether a file's name numbers it as one of several.
func isBookPart(base string) bool {
	if bookPart.MatchString(base) {
		return true
	}
	return leadingNumber.MatchString(base)
}

// partOf reads a file's place in its book and what it is called there.
func partOf(base string) (int, string) {
	if m := bookPart.FindStringSubmatch(base); m != nil {
		number, _ := strconv.Atoi(m[1])
		return number, bookName(m[2])
	}
	if m := leadingNumber.FindStringSubmatch(base); m != nil {
		number, _ := strconv.Atoi(m[1])
		return number, bookName(m[2])
	}
	return 0, bookName(bookID.ReplaceAllString(base, ""))
}

// bookName reads a folder or file name as a title. An underscore before a
// space is where a colon could not be written in a file name.
func bookName(name string) string {
	name = strings.ReplaceAll(name, "_ ", ": ")
	if !strings.Contains(name, " ") {
		name = strings.ReplaceAll(name, "_", " ")
	}
	return strings.Join(strings.Fields(name), " ")
}

func first(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

// partTitle takes the numbering and the book's own name off a chapter's
// title: "3 - The Novice: Chapter 2" is "Chapter 2" to somebody already
// looking at The Novice.
func partTitle(title, book string) string {
	title = strings.TrimSpace(title)
	if m := numberedTitle.FindStringSubmatch(title); m != nil {
		title = m[1]
	}
	if book != "" && len(title) > len(book) && strings.EqualFold(title[:len(book)], book) {
		if rest := strings.TrimSpace(strings.TrimLeft(title[len(book):], " :-")); rest != "" {
			return rest
		}
	}
	return title
}

// bookDetailsIn reads what the files in a folder say about the book there, or
// nil where none does.
func bookDetailsIn(dir string) *BookDetails {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var shelf, audible *BookDetails
	for _, entry := range entries {
		name := strings.ToLower(entry.Name())
		if entry.IsDir() || !strings.HasSuffix(name, "metadata.json") {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Size() > maxBookDetails {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		if name == "metadata.json" {
			shelf = parseShelfDetails(raw)
		} else if audible == nil {
			audible = parseAudibleDetails(raw)
		}
	}
	return mergeDetails(shelf, audible)
}

func mergeDetails(a, b *BookDetails) *BookDetails {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	out := *a
	out.Title = first(a.Title, b.Title)
	out.Subtitle = first(a.Subtitle, b.Subtitle)
	if a.Series == "" {
		out.Series, out.Position = b.Series, b.Position
	}
	out.Publisher = first(a.Publisher, b.Publisher)
	out.Description = first(a.Description, b.Description)
	out.Language = first(a.Language, b.Language)
	out.ASIN = first(a.ASIN, b.ASIN)
	out.ISBN = first(a.ISBN, b.ISBN)
	if len(a.Authors) == 0 {
		out.Authors = b.Authors
	}
	if len(a.Narrators) == 0 {
		out.Narrators = b.Narrators
	}
	if len(a.Genres) == 0 {
		out.Genres = b.Genres
	}
	if a.Year == 0 {
		out.Year = b.Year
	}
	return &out
}

// words reads a JSON list of names that some versions write as one string.
type words []string

func (w *words) UnmarshalJSON(raw []byte) error {
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		*w = list
		return nil
	}
	var one string
	if err := json.Unmarshal(raw, &one); err == nil && strings.TrimSpace(one) != "" {
		*w = []string{one}
	}
	return nil
}

// text reads a value that is a string in one file and a number in the next.
type text string

func (t *text) UnmarshalJSON(raw []byte) error {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	switch v := value.(type) {
	case string:
		*t = text(v)
	case float64:
		*t = text(strconv.FormatFloat(v, 'f', -1, 64))
	}
	return nil
}

func parseShelfDetails(raw []byte) *BookDetails {
	var in struct {
		Tags     words `json:"tags"`
		Chapters []struct {
			Start float64 `json:"start"`
			End   float64 `json:"end"`
			Title string  `json:"title"`
		} `json:"chapters"`
		Title         string `json:"title"`
		Subtitle      string `json:"subtitle"`
		Authors       words  `json:"authors"`
		Narrators     words  `json:"narrators"`
		Series        words  `json:"series"`
		Genres        words  `json:"genres"`
		PublishedYear text   `json:"publishedYear"`
		Publisher     string `json:"publisher"`
		Description   string `json:"description"`
		ISBN          text   `json:"isbn"`
		ASIN          text   `json:"asin"`
		Language      string `json:"language"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil
	}
	out := &BookDetails{
		Title: bookTitle(in.Title, in.Subtitle), Subtitle: strings.TrimSpace(in.Subtitle),
		Authors: tidy(in.Authors), Narrators: tidy(in.Narrators),
		Genres: tidy(in.Genres), Tags: tidy(in.Tags),
		Year: yearOf(string(in.PublishedYear)), Publisher: strings.TrimSpace(in.Publisher),
		Description: plainText(in.Description), Language: strings.TrimSpace(in.Language),
		ASIN: strings.TrimSpace(string(in.ASIN)), ISBN: strings.TrimSpace(string(in.ISBN)),
	}
	if series := tidy(in.Series); len(series) > 0 {
		out.Series = series[0]
		if m := numberedSeries.FindStringSubmatch(series[0]); m != nil {
			out.Series, out.Position = strings.TrimSpace(m[1]), m[2]
		}
	}
	for _, c := range in.Chapters {
		if c.End <= c.Start || c.Start < 0 {
			continue
		}
		out.Chapters = append(out.Chapters, domain.Chapter{
			Index: len(out.Chapters) + 1, Title: partTitle(c.Title, out.Title),
			Start: seconds(c.Start), End: seconds(c.End),
		})
	}
	return out
}

func parseAudibleDetails(raw []byte) *BookDetails {
	type named struct {
		Name string `json:"name"`
	}
	var in struct {
		ASIN      string  `json:"asin"`
		Title     string  `json:"title"`
		Subtitle  string  `json:"subtitle"`
		Authors   []named `json:"authors"`
		Narrators []named `json:"narrators"`
		Publisher string  `json:"publisher_name"`
		Summary   string  `json:"publisher_summary"`
		Blurb     string  `json:"merchandising_summary"`
		Language  string  `json:"language"`
		Released  string  `json:"release_date"`
		Series    []struct {
			Title    string `json:"title"`
			Sequence text   `json:"sequence"`
		} `json:"series"`
		Ladders []struct {
			Ladder []named `json:"ladder"`
		} `json:"category_ladders"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || in.Title == "" {
		return nil
	}
	names := func(list []named) []string {
		out := make([]string, 0, len(list))
		for _, one := range list {
			out = append(out, one.Name)
		}
		return tidy(out)
	}
	out := &BookDetails{
		Title: bookTitle(in.Title, in.Subtitle), Subtitle: strings.TrimSpace(in.Subtitle),
		Authors: names(in.Authors), Narrators: names(in.Narrators),
		Year: yearOf(in.Released), Publisher: strings.TrimSpace(in.Publisher),
		Description: plainText(first(in.Summary, in.Blurb)),
		ASIN:        strings.TrimSpace(in.ASIN),
	}
	if in.Language != "" {
		out.Language = strings.ToUpper(in.Language[:1]) + in.Language[1:]
	}
	if len(in.Series) > 0 {
		out.Series, out.Position = strings.TrimSpace(in.Series[0].Title), string(in.Series[0].Sequence)
	}
	var genres []string
	for _, ladder := range in.Ladders {
		// The last rung is the genre; the ones above it are shelves.
		if n := len(ladder.Ladder); n > 0 {
			genres = append(genres, ladder.Ladder[n-1].Name)
		}
	}
	out.Genres = tidy(genres)
	return out
}

// bookTitle takes off what a shop adds to a title: that it is unabridged, and
// the subtitle, which is kept in a field of its own.
func bookTitle(title, subtitle string) string {
	title = strings.TrimSpace(title)
	if n := len("(unabridged)"); len(title) > n && strings.EqualFold(title[len(title)-n:], "(unabridged)") {
		title = strings.TrimSpace(title[:len(title)-n])
	}
	if subtitle = strings.TrimSpace(subtitle); subtitle != "" {
		if short, found := strings.CutSuffix(title, ": "+subtitle); found && short != "" {
			title = short
		}
	}
	return title
}

// tidy drops the empty and repeated names from a list, keeping its order.
func tidy(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, name := range in {
		name = strings.Join(strings.Fields(html.UnescapeString(name)), " ")
		if name == "" || seen[strings.ToLower(name)] {
			continue
		}
		seen[strings.ToLower(name)] = true
		out = append(out, name)
	}
	return out
}

// plainText is a description without its markup. Shops write theirs in HTML,
// and a client that shows it as text would show the tags.
func plainText(in string) string {
	in = htmlBreak.ReplaceAllString(in, "\n\n")
	in = html.UnescapeString(htmlTag.ReplaceAllString(in, ""))
	return strings.TrimSpace(blankLines.ReplaceAllString(in, "\n\n"))
}

func seconds(value float64) time.Duration {
	return time.Duration(value * float64(time.Second)).Round(time.Millisecond)
}

// bookFound turns one file of an audiobook into a row.
func (s *Scanner) bookFound(ctx context.Context, section domain.Section, f found) (store.Found, bool) {
	book := f.book
	var (
		duration time.Duration
		chapters []domain.Chapter
		tags     Tags
		narrator string
	)
	if s.Prober != nil {
		if info, err := s.Prober.Probe(ctx, f.path); err == nil {
			duration, chapters = info.Duration, info.Chapters
			tags = Tags{
				Title: info.Tags.Title, Artist: info.Tags.Artist, AlbumArtist: info.Tags.AlbumArtist,
				Album: info.Tags.Album, Date: info.Tags.Date, Genre: info.Tags.Genre,
				Track: info.Tags.Track, Disc: info.Tags.Disc,
			}
			narrator = info.Tags.Composer
		} else if s.Log != nil {
			s.Log.Debug("could not probe", "path", f.path, "error", err)
		}
	}

	details := book.Details
	if details == nil {
		// Nothing beside the book, so what its files say about it.
		details = &BookDetails{Genres: splitGenres(tags.Genre), Year: yearOf(tags.Date)}
		if author := first(tags.AlbumArtist, tags.Artist); author != "" {
			details.Authors = []string{author}
		}
		if narrator != "" {
			details.Narrators = tidy(strings.Split(narrator, ","))
		}
	}
	author := first(book.Author, tags.AlbumArtist, tags.Artist, UnknownAuthor)
	title := first(book.Title, bookTitle(tags.Album, ""), UnknownAlbum)

	number, part := book.Number, partTitle(tags.Title, title)
	if number == 0 {
		number = tags.Track
	}
	if part == "" || strings.EqualFold(part, title) {
		part = first(partTitle(book.Part, title), part)
	}
	if part == "" {
		part = title
		if number > 0 {
			part = fmt.Sprintf("Part %d", number)
		}
	}
	disc := book.Disc
	if disc == 0 {
		disc = tags.Disc
	}

	out := store.Found{
		SectionID: section.ID, Kind: domain.KindTrack,
		Path: f.path, Size: f.size, Container: containerOf(f.path), ModifiedAt: f.mod,
		Duration: duration, Title: part, Year: details.Year,
		Artist: author, Album: title, Disc: disc, TrackNum: number,
		Genres: details.Genres, AlbumPoster: s.bookCover(f), Chapters: chapters,
		Book: &domain.Book{
			Folder: book.Folder, Subtitle: details.Subtitle,
			Authors: details.Authors, Narrators: details.Narrators,
			Series: book.Series, Position: book.Position,
			Publisher: details.Publisher, Description: details.Description,
			Language: details.Language, ASIN: book.ASIN, ISBN: details.ISBN,
		},
		BookChapters: details.Chapters, BookTags: details.Tags,
	}
	if len(out.Book.Authors) == 0 {
		out.Book.Authors = []string{author}
	}
	return out, true
}

// bookCover is a book's picture. A book that is one file beside others has to
// use the one inside it, because the folder's belongs to no book in particular.
func (s *Scanner) bookCover(f found) string {
	if s.Artwork == nil {
		return ""
	}
	if !f.book.Single {
		return s.cover(f.cover, f.path)
	}
	return s.embeddedIn(f.path, f.path)
}
