package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// Audiobooks.
//
// A book is stored the way an album is, an author over a book over its files,
// with a row in books for the rest. The place somebody has reached is kept
// once, on the book, counted from its beginning. The files keep theirs too,
// because a client that only knows albums reports and reads those, and every
// report about a file moves the book's place with it.

// bookFileOrder is the order a book's files are read in, and has to agree
// with [DB.Children] or the two would disagree about where a file starts.
const bookFileOrder = "disc, idx, taken_at, year, sort_title, id"

// ensureBook finds or creates the book a file belongs to, and writes what is
// known about it once per scan.
func (w *Writer) ensureBook(ctx context.Context, f Found) (int64, error) {
	key := fmt.Sprintf("%d/%s", f.SectionID, f.Book.Folder)
	if id, ok := w.books[key]; ok {
		return id, w.applyPoster(ctx, id, f.AlbumPoster)
	}
	authorID, err := w.ensureContainer(ctx, itemSpec{
		sectionID: f.SectionID, kind: domain.KindArtist, title: f.Artist, poster: f.AlbumPoster,
	})
	if err != nil {
		return 0, err
	}

	var id int64
	err = w.tx.QueryRowContext(ctx,
		`SELECT item_id FROM books WHERE section_id = ? AND folder = ?`, f.SectionID, f.Book.Folder).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if id, err = w.newBook(ctx, authorID, f); err != nil {
			return 0, err
		}
	case err != nil:
		return 0, fmt.Errorf("look up book: %w", err)
	default:
		if err := w.renameBook(ctx, id, authorID, f); err != nil {
			return 0, err
		}
		if err := w.applyPoster(ctx, id, f.AlbumPoster); err != nil {
			return 0, err
		}
	}
	if err := w.describeBook(ctx, id, f); err != nil {
		return 0, err
	}
	w.books[key] = id
	return id, nil
}

// newBook creates the item for a book, or takes over the one it had before
// its folder was moved.
func (w *Writer) newBook(ctx context.Context, authorID int64, f Found) (int64, error) {
	title := f.Album
	var (
		other  int64
		folder string
	)
	err := w.tx.QueryRowContext(ctx,
		`SELECT b.item_id, b.folder FROM books b JOIN items i ON i.id = b.item_id
		  WHERE i.section_id = ? AND i.kind = 'album' AND i.parent_id = ?
		    AND i.scanned_title = ? AND i.scanned_year = ?`,
		f.SectionID, authorID, title, f.Year).Scan(&other, &folder)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("look up book: %w", err)
	}
	if err == nil {
		if _, gone := os.Stat(folder); errors.Is(gone, os.ErrNotExist) {
			// The same book under a new folder name, so the same item and
			// everybody's place in it.
			return other, nil
		}
		// Another reading of the same book, which has to be told apart by
		// something a person would recognise.
		title += " (" + another(f.Book) + ")"
	}
	return w.upsertItem(ctx, itemSpec{
		sectionID: f.SectionID, kind: domain.KindAlbum, parentID: &authorID,
		title: title, year: f.Year, poster: f.AlbumPoster,
	})
}

func another(b *domain.Book) string {
	switch {
	case len(b.Narrators) > 0:
		return "read by " + b.Narrators[0]
	case b.ASIN != "":
		return b.ASIN
	default:
		return b.Folder
	}
}

// renameBook follows a title, a year or an author that was corrected in the
// files beside a book. One that was corrected here is left alone.
func (w *Writer) renameBook(ctx context.Context, id, authorID int64, f Found) error {
	var taken bool
	if err := w.tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM items WHERE section_id = ? AND kind = 'album' AND parent_id = ?
		    AND scanned_title = ? AND scanned_year = ? AND id <> ?)`,
		f.SectionID, authorID, f.Album, f.Year, id).Scan(&taken); err != nil {
		return fmt.Errorf("look up book: %w", err)
	}
	if taken {
		return nil
	}
	if _, err := w.tx.ExecContext(ctx,
		`UPDATE items SET
		    title = CASE WHEN title = scanned_title THEN ?1 ELSE title END,
		    sort_title = CASE WHEN title = scanned_title THEN ?2 ELSE sort_title END,
		    year = CASE WHEN year = scanned_year THEN ?3 ELSE year END,
		    scanned_title = ?1, scanned_year = ?3, parent_id = ?4, updated_at = ?5
		  WHERE id = ?6 AND (scanned_title <> ?1 OR scanned_year <> ?3 OR parent_id <> ?4)`,
		f.Album, SortTitle(f.Album), f.Year, authorID, millis(w.now), id); err != nil {
		return fmt.Errorf("rename book: %w", err)
	}
	return nil
}

func (w *Writer) describeBook(ctx context.Context, id int64, f Found) error {
	b := f.Book
	if _, err := w.tx.ExecContext(ctx,
		`INSERT INTO books (item_id, section_id, folder, subtitle, authors, narrators, series, position,
		    publisher, description, language, asin, isbn)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(item_id) DO UPDATE SET
		    folder = excluded.folder, subtitle = excluded.subtitle, authors = excluded.authors,
		    narrators = excluded.narrators, series = excluded.series, position = excluded.position,
		    publisher = excluded.publisher, description = excluded.description,
		    language = excluded.language, asin = excluded.asin, isbn = excluded.isbn`,
		id, f.SectionID, b.Folder, b.Subtitle, listOf(b.Authors), listOf(b.Narrators), b.Series, b.Position,
		b.Publisher, b.Description, b.Language, b.ASIN, b.ISBN); err != nil {
		return fmt.Errorf("describe book: %w", err)
	}
	if b.Description != "" {
		if _, err := w.tx.ExecContext(ctx,
			`UPDATE items SET summary = ?, updated_at = ? WHERE id = ? AND locked = 0 AND summary <> ?`,
			b.Description, millis(w.now), id, b.Description); err != nil {
			return fmt.Errorf("describe book: %w", err)
		}
	}
	if len(f.BookChapters) > 0 {
		var own bool
		if err := w.tx.QueryRowContext(ctx,
			`SELECT own_chapters FROM books WHERE item_id = ?`, id).Scan(&own); err != nil {
			return fmt.Errorf("read book: %w", err)
		}
		if !own {
			if err := replaceChaptersTx(ctx, w.tx, id, f.BookChapters); err != nil {
				return err
			}
		}
	}
	if len(f.BookTags) > 0 {
		var held int
		if err := w.tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM item_tags it JOIN tags t ON t.id = it.tag_id
			  WHERE it.item_id = ? AND t.kind = ?`, id, string(TagTag)).Scan(&held); err != nil {
			return fmt.Errorf("read tags: %w", err)
		}
		if held == 0 {
			return replaceTagsTx(ctx, w.tx, TagTag, id, f.BookTags)
		}
	}
	return nil
}

func listOf(names []string) string {
	if len(names) == 0 {
		return "[]"
	}
	encoded, err := json.Marshal(names)
	if err != nil {
		return "[]"
	}
	return string(encoded)
}

func namesIn(encoded string) []string {
	var out []string
	_ = json.Unmarshal([]byte(encoded), &out)
	return out
}

// bookPart is where an item sits in an audiobook: the book itself, one of its
// files, or, for everything else on the server, neither.
type bookPart struct {
	isBook bool
	bookID int64
	start  time.Duration
	length time.Duration
	total  time.Duration
}

func (d *DB) bookPart(ctx context.Context, itemID int64) (bookPart, error) {
	var (
		out  bookPart
		kind string
	)
	err := d.sql.QueryRowContext(ctx,
		`SELECT i.kind, b.item_id FROM items i
		   JOIN books b ON b.item_id = CASE i.kind WHEN 'track' THEN i.parent_id ELSE i.id END
		  WHERE i.id = ?`, itemID).Scan(&kind, &out.bookID)
	if errors.Is(err, sql.ErrNoRows) {
		return bookPart{}, nil
	}
	if err != nil {
		return bookPart{}, fmt.Errorf("look up book: %w", err)
	}
	out.isBook = kind == string(domain.KindAlbum)

	rows, err := d.sql.QueryContext(ctx,
		`SELECT id, duration_ms FROM items WHERE parent_id = ? AND extra = '' ORDER BY `+bookFileOrder, out.bookID)
	if err != nil {
		return bookPart{}, fmt.Errorf("read book files: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, ms int64
		if err := rows.Scan(&id, &ms); err != nil {
			return bookPart{}, fmt.Errorf("read book files: %w", err)
		}
		length := time.Duration(ms) * time.Millisecond
		if id == itemID {
			out.start, out.length = out.total, length
		}
		out.total += length
	}
	return out, rows.Err()
}

// inBook turns a report about one file into the place in the whole book, and
// whether the report moves it.
func (b bookPart) inBook(p domain.Progress) (domain.Progress, bool) {
	if b.bookID == 0 || b.isBook || b.total <= 0 {
		return domain.Progress{}, false
	}
	within := p.Offset
	if p.Watched && within == 0 {
		within = b.length
	}
	if within <= 0 {
		// A file marked unheard says nothing about where somebody is.
		return domain.Progress{}, false
	}
	return domain.Progress{
		UserID: p.UserID, ItemID: b.bookID, Duration: b.total,
		Offset: b.start + min(within, b.length),
	}, true
}

// BookSummary is one book as a shelf shows it, and as its own page starts.
type BookSummary struct {
	Item     domain.Item
	Book     domain.Book
	Author   string
	AuthorID int64
	Duration time.Duration
	Size     int64
	Files    int

	// Progress is the viewer's place, and nil for a book they never opened.
	Progress *domain.Progress
}

// BookFilter narrows [DB.Books]. The zero value is every book.
type BookFilter struct {
	SectionID int64
	ItemID    int64

	// Listening is only the books somebody is partway through, the latest
	// first.
	Listening bool
	Limit     int
}

// Books lists audiobooks by title, with one user's place in each.
func (d *DB) Books(ctx context.Context, userID int64, filter BookFilter) ([]BookSummary, error) {
	where, args := "", []any{userID}
	if filter.SectionID != 0 {
		where += " AND i.section_id = ?"
		args = append(args, filter.SectionID)
	}
	if filter.ItemID != 0 {
		where += " AND i.id = ?"
		args = append(args, filter.ItemID)
	}
	order := "i.sort_title, i.id"
	if filter.Listening {
		where += " AND p.watched = 0 AND p.offset_ms > 0"
		order = "p.updated_at DESC"
	}
	only, scope := d.only("i.section_id")
	args = append(args, scope...)
	limit := filter.Limit
	if limit <= 0 {
		limit = -1
	}
	rows, err := d.sql.QueryContext(ctx,
		`SELECT b.item_id, b.folder, b.subtitle, b.authors, b.narrators, b.series, b.position,
		        b.publisher, b.description, b.language, b.asin, b.isbn,
		        IFNULL(a.id, 0), IFNULL(a.title, ''),
		        (SELECT IFNULL(SUM(duration_ms), 0) FROM items f WHERE f.parent_id = i.id AND f.extra = ''),
		        (SELECT COUNT(*) FROM items f WHERE f.parent_id = i.id AND f.extra = ''),
		        (SELECT IFNULL(SUM(pt.size), 0) FROM parts pt JOIN items f ON f.id = pt.item_id WHERE f.parent_id = i.id),
		        p.offset_ms, p.watched, p.view_count, p.updated_at
		   FROM books b
		   JOIN items i ON i.id = b.item_id
		   LEFT JOIN items a ON a.id = i.parent_id
		   LEFT JOIN progress p ON p.item_id = i.id AND p.user_id = ?
		  WHERE 1`+where+only+`
		  ORDER BY `+order+` LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("list books: %w", err)
	}
	defer rows.Close()

	var (
		out []BookSummary
		ids []int64
	)
	for rows.Next() {
		var (
			one                    BookSummary
			authors, narrators     string
			duration               int64
			offset, views, updated sql.NullInt64
			watched                sql.NullBool
		)
		if err := rows.Scan(&one.Book.ItemID, &one.Book.Folder, &one.Book.Subtitle, &authors, &narrators,
			&one.Book.Series, &one.Book.Position, &one.Book.Publisher, &one.Book.Description,
			&one.Book.Language, &one.Book.ASIN, &one.Book.ISBN, &one.AuthorID, &one.Author,
			&duration, &one.Files, &one.Size, &offset, &watched, &views, &updated); err != nil {
			return nil, fmt.Errorf("list books: %w", err)
		}
		one.Book.Authors, one.Book.Narrators = namesIn(authors), namesIn(narrators)
		one.Duration = time.Duration(duration) * time.Millisecond
		if offset.Valid {
			one.Progress = &domain.Progress{
				UserID: userID, ItemID: one.Book.ItemID, Duration: one.Duration,
				Offset:  time.Duration(offset.Int64) * time.Millisecond,
				Watched: watched.Bool, ViewCount: int(views.Int64), UpdatedAt: fromMillis(updated.Int64),
			}
		}
		out, ids = append(out, one), append(ids, one.Book.ItemID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list books: %w", err)
	}
	rows.Close()

	items, err := d.ItemsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Item = items[out[i].Book.ItemID]
	}
	return out, nil
}

// Book reads one audiobook. [ErrNotFound] for anything that is not one.
func (d *DB) Book(ctx context.Context, userID, itemID int64) (*BookSummary, error) {
	if itemID == 0 {
		return nil, ErrNotFound
	}
	found, err := d.Books(ctx, userID, BookFilter{ItemID: itemID})
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, ErrNotFound
	}
	return &found[0], nil
}

// Listening is the books somebody is partway through, the latest first.
func (d *DB) Listening(ctx context.Context, userID int64, limit int) ([]BookSummary, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	return d.Books(ctx, userID, BookFilter{Listening: true, Limit: limit})
}

// BookFiles is a book's files in the order they are read, each with where in
// the book it starts.
func (d *DB) BookFiles(ctx context.Context, bookID int64) ([]domain.BookPlace, error) {
	only, scope := d.only("section_id")
	rows, err := d.sql.QueryContext(ctx,
		`SELECT `+itemColumns+` FROM items WHERE parent_id = ? AND extra = ''`+only+` ORDER BY `+bookFileOrder,
		append([]any{bookID}, scope...)...)
	if err != nil {
		return nil, fmt.Errorf("read book files: %w", err)
	}
	defer rows.Close()
	items, err := d.collect(ctx, rows)
	if err != nil {
		return nil, err
	}
	out := make([]domain.BookPlace, 0, len(items))
	var start time.Duration
	for _, item := range items {
		out = append(out, domain.BookPlace{Item: item, Start: start})
		start += item.Duration
	}
	return out, nil
}

// BookChapters is the whole book's chapters, counted from its beginning.
//
// What something beside the book lists comes first, then what the files
// themselves declare, and a book with neither has a chapter per file.
func (d *DB) BookChapters(ctx context.Context, bookID int64, files []domain.BookPlace) ([]domain.Chapter, error) {
	ids := []int64{bookID}
	for _, file := range files {
		ids = append(ids, file.Item.ID)
	}
	held, err := d.Chapters(ctx, ids)
	if err != nil {
		return nil, err
	}
	if listed := held[bookID]; len(listed) > 0 {
		return listed, nil
	}
	var out []domain.Chapter
	for _, file := range files {
		inside := held[file.Item.ID]
		if len(inside) < 2 {
			inside = []domain.Chapter{{Title: file.Item.Title, End: file.Item.Duration}}
		}
		for _, c := range inside {
			out = append(out, domain.Chapter{
				ItemID: bookID, Index: len(out) + 1, Title: strings.TrimSpace(c.Title),
				Start: file.Start + c.Start, End: file.Start + c.End,
			})
		}
	}
	return out, nil
}

// SetBookChapters replaces a book's chapters with ones somebody chose, which
// a rescan then leaves alone.
func (d *DB) SetBookChapters(ctx context.Context, bookID int64, chapters []domain.Chapter) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("set chapters: %w", err)
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE books SET own_chapters = 1 WHERE item_id = ?`, bookID)
	if err != nil {
		return fmt.Errorf("set chapters: %w", err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	if err := replaceChaptersTx(ctx, tx, bookID, chapters); err != nil {
		return err
	}
	return tx.Commit()
}
