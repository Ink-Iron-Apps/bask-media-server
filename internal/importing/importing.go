// Package importing brings over what a Plex, Jellyfin or Emby server knows
// about a household:
// what has been watched and when, how far into things people are, and the
// playlists and collections somebody arranged by hand.
//
// It can bring over the posters, summaries and credits as well, so a library
// has them without a key for any metadata service.
//
// None of it is on disk beside the media, so it is the part of moving that a
// scan cannot do. The two libraries are matched by file path, which is the one
// thing both servers read from the same place, and which cannot confuse two
// films with one name.
//
// Nothing is written to the other server. Everything here can be run again: what is newer
// on this server is left alone, and what came over before is not added twice.
//
// Smart playlists and collections stay behind, and are counted. They are
// questions rather than lists, and a list of last month's answers under the
// same name would be wrong a little more every day.
package importing

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/inknironapps/bask-media-server/internal/artwork"
	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/store"
)

// ownerAccount is the account a Plex server numbers its owner. The history
// holds everybody's plays, and only the owner's belong to the one account
// being filled here.
const ownerAccount = 1

// favouriteRating matches what a rating sent by a Plex client means to this
// server.
const favouriteRating = 6

// From is the kind of server an import reads.
type From string

const (
	FromPlex From = "plex"
	// FromJellyfin is Emby as well, which it was made from and still answers
	// like. Which of the two it is gets asked, not guessed.
	FromJellyfin From = "jellyfin"
)

// Options is one import.
type Options struct {
	// From is [FromPlex] unless it says otherwise.
	From    From
	DB      *store.DB
	Address string
	Token   string

	// Theirs is the name of the account over there whose watching it is.
	// Empty is the server's first administrator. Plex numbers its owner, and
	// has no need of it.
	Theirs string

	// User is the account on this server that the household half belongs to.
	User domain.User

	// Household is what somebody did: watched state, history and lists.
	// Details is what the server knows about the things themselves.
	Household bool
	Details   bool

	// Artwork is where pictures are kept. Nil brings over the words alone.
	Artwork *artwork.Cache
}

// Result is what came over, and what did not.
type Result struct {
	Matched     int // files both servers have
	Missing     int // files only the other server has
	Progress    int
	Plays       int
	OtherPlays  int // plays by other people
	Favourites  int
	Playlists   int
	Kept        int // playlists already here by that name
	Collections int
	Smart       int // smart lists left behind
	Dropped     int // list entries for something not here
	Described   int // things given details they did not have
	Pictures    int
	Lost        int // pictures that could not be had
}

// String is the line somebody reads when it is over.
func (r Result) String() string {
	parts := []string{fmt.Sprintf("%d files matched", r.Matched)}
	add := func(count int, what string) {
		if count > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", count, what))
		}
	}
	add(r.Progress, "watched or started")
	add(r.Plays, "plays")
	add(r.Favourites, "favourites")
	add(r.Playlists, "playlists")
	add(r.Collections, "collections")
	add(r.Described, "given details")
	add(r.Pictures, "pictures")
	add(r.Lost, "pictures could not be copied")
	add(r.Missing, "files are not in this library")
	add(r.Dropped, "list entries left out because of that")
	add(r.Smart, "smart lists left behind")
	add(r.Kept, "playlists were already here")
	add(r.OtherPlays, "plays by other people left out")
	return strings.Join(parts, " · ")
}

// Report is told where the import has got to.
type Report func(note string, done, total int)

// source is a server being read, answering in Plex's shape whichever it is:
// that is the shape this began with, and it has room for the other.
type source interface {
	name() string
	sections(ctx context.Context) ([]directory, error)
	// leaves is every file in a library.
	leaves(ctx context.Context, section directory, page pageFunc) error
	// history is oldest first.
	history(ctx context.Context, page pageFunc) error
	playlists(ctx context.Context) ([]row, error)
	playlistItems(ctx context.Context, key string) ([]row, error)
	collections(ctx context.Context, section directory) ([]row, error)
	collectionItems(ctx context.Context, key string) ([]row, error)
	details(ctx context.Context, keys []string) ([]row, error)

	// picture is the address of an image as a JPEG that fills this box, and
	// do fetches it.
	picture(from string, width, height int) string
	do(ctx context.Context, target, accept string) (*http.Response, error)

	// cleanPoster is another poster to use for a thing whose own has been
	// drawn on, or nothing.
	cleanPoster(ctx context.Context, r row) string
}

type pageFunc func(rows []row, done, total int) error

func newSource(opts Options) (source, error) {
	switch opts.From {
	case FromPlex, "":
		return newPlex(opts.Address, opts.Token)
	case FromJellyfin:
		return newJellyfin(opts.Address, opts.Token, opts.Theirs)
	}
	return nil, fmt.Errorf("nothing here can read a %q server", opts.From)
}

// serverAddress is what somebody typed as one, checked.
func serverAddress(typed, example string) (string, error) {
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(typed), "/"))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", errors.New("that is not a server address: it should look like " + example)
	}
	return parsed.String(), nil
}

func newHTTP() *http.Client {
	return &http.Client{
		Timeout: 2 * time.Minute,
		// A redirect would carry the token to wherever it points.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type importer struct {
	Options
	source source
	report Report
	result Result

	// items is what each of the other server's keys is here: files, and the seasons and
	// series above them.
	items map[string]int64
}

// Check reports whether the options could work, before anything is started.
func Check(opts Options) error {
	_, err := newSource(opts)
	return err
}

// Run imports everything and says what it did.
func Run(ctx context.Context, opts Options, report Report) (Result, error) {
	from, err := newSource(opts)
	if err != nil {
		return Result{}, err
	}
	in := &importer{Options: opts, source: from, report: report, items: map[string]int64{}}

	sections, err := from.sections(ctx)
	if err != nil {
		return Result{}, err
	}
	steps := []func(context.Context, []directory) error{in.library}
	if opts.Household {
		steps = append(steps, in.history, in.playlists, in.collections)
	}
	if opts.Details {
		// Last, because it is the slow one: a picture at a time, for hours
		// in a large library, and it carries on where it stopped.
		steps = append(steps, in.details)
	}
	for _, step := range steps {
		if err := step(ctx, sections); err != nil {
			return in.result, err
		}
	}
	return in.result, nil
}

// leafType is Plex's number for the thing in a library that is a file.
func leafType(section string) string {
	switch section {
	case "movie":
		return "1"
	case "show":
		return "4"
	case "artist":
		return "10"
	}
	return ""
}

// library matches every file and brings over how far into it the owner is.
func (in *importer) library(ctx context.Context, sections []directory) error {
	paths, err := in.DB.ItemsByPath(ctx)
	if err != nil {
		return err
	}
	for _, section := range sections {
		if leafType(section.Type) == "" {
			continue
		}
		err := in.source.leaves(ctx, section, func(rows []row, done, total int) error {
			in.report("reading "+section.Title, done, total)
			return in.leaves(ctx, rows, paths)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (in *importer) leaves(ctx context.Context, rows []row, paths map[string]int64) error {
	var (
		progress []domain.Progress
		matched  []int64
		byItem   = map[int64]row{}
	)
	for _, r := range rows {
		id := itemFor(r, paths)
		if id == 0 {
			in.result.Missing++
			continue
		}
		in.result.Matched++
		in.items[r.RatingKey] = id
		matched = append(matched, id)
		byItem[id] = r
		if !in.Household {
			continue
		}

		if p, any := progressOf(r); any {
			p.UserID, p.ItemID = in.User.ID, id
			progress = append(progress, p)
		}
		if r.UserRating >= favouriteRating {
			if err := in.DB.SetFavourite(ctx, in.User.ID, id, true); err != nil {
				return err
			}
			in.result.Favourites++
		}
	}
	written, err := in.DB.ImportProgress(ctx, progress)
	if err != nil {
		return err
	}
	in.result.Progress += written
	return in.containers(ctx, matched, byItem)
}

// containers works out which season and series here is which one there, from
// the episodes they both hold.
func (in *importer) containers(ctx context.Context, leaves []int64, byItem map[int64]row) error {
	items, err := in.DB.ItemsByIDs(ctx, leaves)
	if err != nil {
		return err
	}
	var parents []int64
	for _, item := range items {
		if item.ParentID != nil {
			parents = append(parents, *item.ParentID)
		}
	}
	above, err := in.DB.ItemsByIDs(ctx, parents)
	if err != nil {
		return err
	}
	for id, item := range items {
		if item.ParentID == nil {
			continue
		}
		r := byItem[id]
		if r.ParentKey != "" {
			in.items[r.ParentKey] = *item.ParentID
		}
		if parent, found := above[*item.ParentID]; found && parent.ParentID != nil && r.GrandparentKey != "" {
			in.items[r.GrandparentKey] = *parent.ParentID
		}
	}
	return nil
}

func itemFor(r row, paths map[string]int64) int64 {
	for _, media := range r.Media {
		for _, part := range media.Part {
			if id := paths[store.PathKey(part.File)]; id != 0 {
				return id
			}
		}
	}
	return 0
}

// progressOf reads how far somebody is into something. An offset means they
// are in the middle of it, whether or not they have seen it before.
func progressOf(r row) (domain.Progress, bool) {
	p := domain.Progress{
		Duration:  time.Duration(r.Duration) * time.Millisecond,
		ViewCount: r.ViewCount,
		UpdatedAt: store.ImportedAt(r.LastViewedAt),
	}
	switch {
	case r.ViewOffset > 0:
		p.Offset = time.Duration(r.ViewOffset) * time.Millisecond
	case r.ViewCount > 0:
		p.Watched, p.Offset = true, p.Duration
	default:
		return p, false
	}
	if p.UpdatedAt.IsZero() {
		// Marked watched without being played. Old enough never to win over
		// anything this server has seen for itself.
		p.UpdatedAt = time.Unix(1, 0).UTC()
	}
	return p, true
}

func (in *importer) history(ctx context.Context, _ []directory) error {
	return in.source.history(ctx,
		func(rows []row, done, total int) error {
			in.report("reading the history", done, total)
			plays := make([]store.NewWatch, 0, len(rows))
			for _, r := range rows {
				if r.AccountID != ownerAccount {
					in.result.OtherPlays++
					continue
				}
				if r.ViewedAt <= 0 {
					continue
				}
				play := store.NewWatch{
					UserID: in.User.ID, Name: in.User.Username,
					// Zero for something the server no longer has. The titles are
					// the record either way.
					ItemID: in.items[r.RatingKey],
					Title:  r.Title, Kind: domain.Kind(r.Type),
					Surface: strings.ToLower(in.source.name()), Client: in.source.name(),
					Started: store.ImportedAt(r.ViewedAt),
					Length:  time.Duration(r.Duration) * time.Millisecond,
				}
				if r.GrandparentTitle != "" {
					play.Title, play.Subtitle = r.GrandparentTitle, underTitle(r)
				}
				plays = append(plays, play)
			}
			written, err := in.DB.ImportHistory(ctx, plays)
			in.result.Plays += written
			return err
		})
}

func underTitle(r row) string {
	if r.Type == "episode" && r.ParentIndex != nil && r.Index != nil {
		return fmt.Sprintf("S%02dE%02d · %s", *r.ParentIndex, *r.Index, r.Title)
	}
	return r.Title
}

func (in *importer) playlists(ctx context.Context, _ []directory) error {
	lists, err := in.source.playlists(ctx)
	if err != nil {
		return err
	}
	existing, err := in.DB.Playlists(ctx, in.User.ID)
	if err != nil {
		return err
	}
	here := map[string]bool{}
	for _, list := range existing {
		here[list.Title] = true
	}
	for i, list := range lists {
		in.report("copying playlists", i, len(lists))
		switch {
		case list.smart():
			in.result.Smart++
			continue
		case here[strings.TrimSpace(list.Title)]:
			// Somebody may have changed it since. Theirs stays.
			in.result.Kept++
			continue
		}
		ids, err := in.members(in.source.playlistItems(ctx, list.RatingKey))
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			continue
		}
		made, err := in.DB.CreatePlaylist(ctx, in.User.ID, list.Title)
		if err != nil {
			return err
		}
		if _, err := in.DB.AddToPlaylist(ctx, in.User.ID, made.ID, ids); err != nil {
			// Not left behind empty, where the next run would take it for
			// one that had already come over.
			_ = in.DB.DeletePlaylist(context.WithoutCancel(ctx), in.User.ID, made.ID)
			return err
		}
		in.result.Playlists++
	}
	return nil
}

// collections are per library in Plex and shared here, so two of one name
// become one holding both.
func (in *importer) collections(ctx context.Context, sections []directory) error {
	existing, err := in.DB.EveryCollection(ctx)
	if err != nil {
		return err
	}
	here := map[string]domain.Collection{}
	for _, collection := range existing {
		here[collection.SortTitle] = collection
	}
	for _, section := range sections {
		if leafType(section.Type) == "" {
			continue
		}
		lists, err := in.source.collections(ctx, section)
		if err != nil {
			return err
		}
		for i, list := range lists {
			in.report("copying collections from "+section.Title, i, len(lists))
			if list.smart() {
				in.result.Smart++
				continue
			}
			collection, found := here[store.SortTitle(strings.TrimSpace(list.Title))]
			if found && collection.Smart != nil {
				continue
			}
			ids, err := in.members(in.source.collectionItems(ctx, list.RatingKey))
			if err != nil {
				return err
			}
			if len(ids) == 0 {
				continue
			}
			if !found {
				made, err := in.DB.CreateCollection(ctx, list.Title, list.Summary)
				if err != nil {
					return err
				}
				collection = *made
				here[collection.SortTitle] = collection
				in.result.Collections++
			}
			if err := in.addTo(ctx, collection.ID, ids); err != nil {
				return err
			}
		}
	}
	return nil
}

// addTo puts items into a collection after whatever is in it already.
func (in *importer) addTo(ctx context.Context, id int64, ids []int64) error {
	var all []int64
	seen := map[int64]bool{}
	for start := 0; ; {
		items, total, err := in.DB.CollectionItems(ctx, id, store.Page{Start: start, Size: 200})
		if err != nil {
			return err
		}
		for _, item := range items {
			all, seen[item.ID] = append(all, item.ID), true
		}
		start += len(items)
		if len(items) == 0 || start >= total {
			break
		}
	}
	before := len(all)
	for _, item := range ids {
		if !seen[item] {
			all, seen[item] = append(all, item), true
		}
	}
	if len(all) == before {
		return nil
	}
	return in.DB.SetCollectionItems(ctx, id, all)
}

// members is what a list holds, as this library's own items, in its order.
func (in *importer) members(rows []row, err error) ([]int64, error) {
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		if id := in.items[r.RatingKey]; id != 0 {
			ids = append(ids, id)
		} else {
			in.result.Dropped++
		}
	}
	return ids, nil
}
