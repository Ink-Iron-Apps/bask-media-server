package domain

import "time"

// Book is what is known about an audiobook beyond what every item has.
//
// It hangs off the album-shaped item that is the book. The files inside are
// ordinary tracks, which is what lets a client that knows nothing of
// audiobooks still play one.
type Book struct {
	ItemID int64

	// Folder is where the book lives, or the file itself for a book that is
	// one file beside others. It is the book's identity: the title is
	// something people correct, and two readings of one novel share theirs.
	Folder string

	Subtitle    string
	Authors     []string
	Narrators   []string
	Series      string
	Position    string // where it comes in the series: "3", "0.5", "1-3"
	Publisher   string
	Description string
	Language    string
	ASIN        string
	ISBN        string
}

// BookPlace is one file of a book and where it starts, counted from the
// beginning of the book.
type BookPlace struct {
	Item  Item
	Start time.Duration
}

// BookTail is how close to its end a book counts as finished.
//
// Not [WatchedFraction], which is a film's rule: nine tenths of the way
// through a thirty hour book there are three hours left, and marking it
// finished there would lose somebody their place.
const BookTail = time.Minute

// BookFinished reports whether a place is close enough to the end of a book
// to call it finished.
func BookFinished(offset, duration time.Duration) bool {
	if duration <= 0 {
		return false
	}
	// A very short book has a proportionately short tail, so a picture book
	// of two minutes is not finished halfway.
	return duration-offset <= min(BookTail, duration/20)
}
