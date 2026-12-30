package plexapi

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/inknironapps/bask-media-server/internal/artwork"
	"github.com/inknironapps/bask-media-server/internal/cloud"
	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/nowplaying"
	"github.com/inknironapps/bask-media-server/internal/playback"
	"github.com/inknironapps/bask-media-server/internal/scan"
	"github.com/inknironapps/bask-media-server/internal/serve"
	"github.com/inknironapps/bask-media-server/internal/store"
	"github.com/inknironapps/bask-media-server/internal/subtitles"
)

// Server serves the Plex-compatible surface.
type Server struct {
	// Store is the library, unrestricted. Handlers do not query it directly:
	// they call s.db(ctx), which narrows it to what the request's credential
	// may see. The exceptions are the reads that decide the restriction —
	// resolving a token, reading a server-wide setting — and they say so by
	// naming this field.
	Store *store.DB
	Log   *slog.Logger
	Name  string // friendlyName a client shows for this server
	// MachineID is this server's permanent identity. A client that sees it
	// change treats BMS as a different server and forgets every setting,
	// every playback position and every download it had, so it is generated
	// once and stored.
	MachineID string
	Version   string

	// Artwork is optional: with no cache the library serves no images, which
	// is a poster-less client rather than a broken one.
	Artwork *artwork.Cache

	// Subtitles converts subtitle text on the way out. Optional: without one
	// this server still serves a sidecar as it is and SubRip as WebVTT.
	Subtitles *subtitles.Converter

	// Playing is the register of who is watching what. Nil means this
	// presenter reports nothing and nothing here can be terminated;
	// playback positions are written either way.
	Playing *nowplaying.Registry

	// Rescan looks at the disk again when a client asks. Nil means a request
	// to refresh a library is refused.
	Rescan Rescanner

	// Fetcher searches a provider for subtitles a file does not have. Nil
	// means this server does not offer that, which is also what no key
	// looks like.
	Fetcher *subtitles.Fetcher

	// Prober and Transcoder are what convert a film for a client that cannot
	// play it, or not over the link it has. Without both, every film is sent
	// as the file it is.
	Prober     Prober
	Transcoder Transcoder

	// Cloud verifies what the Bask account service signs, for the clients
	// that arrive with an assertion rather than a token this server issued.
	// Nil is a server nobody has claimed: local accounts, local tokens, and
	// nothing reaches anywhere. See docs/CLOUD-ACCOUNTS.md.
	Cloud *cloud.Service

	// RootRedirect is where a browser that asks for the root is sent: the
	// watching interface when one is mounted, otherwise the admin panel.
	//
	// The root of a Plex-dialect server belongs to the API, because that is
	// the request a client makes to check its token. A person typing the
	// address into a browser is asking a different question with the same
	// URL, and answering it with a MediaContainer -- or a 404 -- leaves them
	// guessing which path to try. Empty means no interface is mounted and the
	// root answers only as the API.
	RootRedirect string
}

type credKey struct{}

// Handler builds the routes. Go's pattern-matching mux covers everything here,
// so there is no router dependency and no reflection in the hot path.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Unauthenticated: a client asks who this is before it has a token, and
	// Bask's "connect to a server" flow needs exactly this much.
	mux.HandleFunc("GET /identity", s.identity)

	// The root, which is two requests wearing one URL: a browser is sent to
	// an interface, and everything else is answered as the API. Registered
	// unauthenticated because the redirect happens before any credential
	// would be read; the container behind it is not.
	mux.HandleFunc("GET /{$}", s.root)

	authed := func(pattern string, h http.HandlerFunc) {
		mux.Handle(pattern, s.authenticate(h))
	}

	mux.HandleFunc("POST /bask/session", s.startSession)
	authed("GET /bask/settings", s.clientSettings)
	authed("PUT /bask/settings", s.saveClientSettings)
	authed("GET /bask/devices", s.devices)
	authed("PUT /bask/devices/{id}", s.seeDevice)
	authed("DELETE /bask/devices/{id}", s.forgetDevice)
	authed("POST /bask/devices/update", s.wantVersion)

	// Audiobooks, whole: one place per book, chapters counted from its start.
	authed("GET /bask/books", s.books)
	authed("GET /bask/books/listening", s.listening)
	authed("GET /bask/books/{key}", s.book)
	authed("PUT /bask/books/{key}/place", s.saveBookPlace)

	// Universes in one order, each taken as a playlist of one's own.
	authed("GET /bask/timelines", s.timelines)
	authed("POST /bask/timelines/{id}", s.takeTimeline)

	authed("GET /library/sections", s.sections)
	authed("GET /library/sections/{id}/all", s.sectionAll)
	// Both methods: the programs that manage a library use GET, and Plex's
	// own clients POST.
	authed("GET /library/sections/{id}/refresh", s.refresh)
	authed("POST /library/sections/{id}/refresh", s.refresh)
	// What a library can be narrowed by, and the values of each: a client's
	// filter sheet is two requests, the menu and then the shelf.
	authed("GET /library/sections/{id}/filters", s.filters)
	authed("GET /library/sections/{id}/genre", s.genreValues)
	// The other words a library can be narrowed by, on the routes Plex's
	// clients already ask for.
	authed("GET /library/sections/{id}/label", s.labelValues)
	authed("GET /library/sections/{id}/tag", s.tagValues)
	authed("GET /library/sections/{id}/mood", s.moodValues)
	authed("GET /library/sections/{id}/style", s.styleValues)
	// The credits a library can be narrowed by, and the pictures of the
	// people in them.
	authed("GET /library/sections/{id}/director", s.directorValues)
	authed("GET /library/sections/{id}/writer", s.writerValues)
	authed("GET /library/sections/{id}/producer", s.producerValues)
	authed("GET /library/sections/{id}/actor", s.actorValues)
	authed("GET /library/sections/{id}/studio", s.studioValues)
	authed("GET /library/people/{key}", s.personThumb)
	authed("GET /library/people/{key}/media", s.personMedia)
	// The rest of the furniture around a grid: what it sorts by, which
	// letters its titles start with, and the per-library settings request a
	// client makes on opening one.
	authed("GET /library/sections/{id}/sorts", s.sorts)
	authed("GET /library/sections/{id}/firstCharacter", s.firstCharacter)
	authed("GET /library/sections/{id}/prefs", s.prefs)
	authed("GET /library/metadata/{key}", s.metadata)
	authed("GET /library/metadata/{key}/children", s.children)
	// Every episode of a show in one list, with the specials where they
	// belong. This is what a client walks to play a series through.
	authed("GET /library/metadata/{key}/allLeaves", s.allLeaves)
	authed("GET /library/metadata/{key}/grandchildren", s.grandchildren)
	authed("GET /library/metadata/{key}/extras", s.extrasOf)
	// Subtitles from a provider: offered by GET, fetched by PUT, which is
	// Plex's own arrangement and the one Bask already speaks.
	authed("GET /library/metadata/{key}/subtitles", s.searchSubtitles)
	authed("PUT /library/metadata/{key}/subtitles", s.fetchSubtitle)
	s.transcodeRoutes(mux, authed)
	authed("GET /library/parts/{id}", s.streamPart)
	authed("PUT /library/parts/{id}", s.selectStreams)
	// Sidecar subtitles, which a client fetches by the key on the stream. The
	// extension is part of the name a Plex client builds, and it is also how
	// it says which format it wants.
	authed("GET /library/streams/{key}", s.subtitleStream)
	authed("GET /library/metadata/{key}/thumb", s.thumb)
	authed("GET /library/metadata/{key}/art", s.art)
	// Plex clients ask for a resized image through one endpoint, passing the
	// image they want as a url parameter. Serving it ourselves is what keeps a
	// poster wall from pulling full-size images to a phone.
	authed("GET /photo/:/transcode", s.photoTranscode)
	// Playlists, which Plex keeps at the root rather than under a library.
	authed("GET /playlists", s.playlists)
	authed("POST /playlists", s.playlists)
	authed("GET /playlists/{playlist}", s.playlist)
	authed("GET /playlists/{playlist}/items", s.playlistItems)
	authed("PUT /playlists/{playlist}/items", s.playlistItems)
	authed("DELETE /playlists/{playlist}/items/{entry}", s.removePlaylistItem)
	authed("PUT /playlists/{playlist}/items/{entry}/move", s.movePlaylistItem)
	authed("DELETE /playlists/{playlist}", s.deletePlaylist)

	// Collections, which it keeps under the library they appear in.
	authed("GET /library/sections/{id}/collections", s.collections)
	authed("GET /library/collections/{id}/children", s.collectionChildren)

	// The heart. Plex has no favourites, only a ten point rating, and this
	// is where one becomes the other.
	authed("PUT /:/rate", s.rate)
	authed("GET /:/rate", s.rate)

	authed("GET /hubs/search", s.searchHubs)
	authed("GET /library/search", s.searchResults)
	authed("GET /search", s.search)
	// The home screen, a library's own, and the lists behind their rows.
	authed("GET /hubs", s.hubs)
	authed("GET /hubs/sections/{id}", s.sectionHubs)
	authed("GET /hubs/home/continueWatching", s.continueItems)
	authed("GET /hubs/continueWatching/items", s.continueItems)
	authed("GET /hubs/sections/{id}/continueWatching/items", s.continueItems)
	authed("GET /hubs/home/onDeck", s.onDeckItems)
	authed("GET /library/onDeck", s.onDeckItems)
	authed("GET /hubs/home/recentlyAdded", s.recentItems)
	authed("GET /library/recentlyAdded", s.recentItems)
	authed("GET /hubs/metadata/{key}/related", s.relatedHubs)
	authed("GET /library/metadata/{key}/related", s.relatedHubs)
	authed("GET /library/all", s.everything)
	authed("GET /:/timeline", s.timeline)
	authed("GET /:/scrobble", s.scrobble)
	authed("GET /:/unscrobble", s.unscrobble)

	return mux
}

// authenticate resolves X-Plex-Token, from the header or the query string,
// since clients use both and a stream URL can only carry the query form.
func (s *Server) authenticate(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("X-Plex-Token")
		if token == "" {
			token = r.URL.Query().Get("X-Plex-Token")
		}

		// An account-service assertion, either in its own header or in the
		// token header a client already sends everywhere. Checked first so a
		// JWS is never put through the token lookup, which would hash it and
		// report it as simply unknown.
		assertion := r.Header.Get(AssertionHeader)
		if assertion == "" && looksLikeAnAssertion(token) {
			assertion = token
		}
		if assertion != "" && s.Cloud != nil {
			cred, err := s.CloudCredential(r.Context(), assertion)
			if err != nil {
				s.refuseCloud(w, err)
				return
			}
			next(w, r.WithContext(context.WithValue(r.Context(), credKey{}, cred)))
			return
		}

		cred, err := s.Store.Credential(r.Context(), token)
		if errors.Is(err, store.ErrNotFound) {
			// 401 with the header Plex clients expect, so a client prompts for
			// a sign-in rather than reporting a broken server.
			w.Header().Set("X-Plex-Protocol", "1.0")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if err != nil {
			s.logger().Error("token lookup failed", "error", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		// What the client calls itself, for the token list. Plex clients send
		// it in their own headers; worth showing, never a gate.
		s.Store.NoteTokenDevice(r.Context(), cred.TokenID, deviceFrom(r))
		next(w, r.WithContext(context.WithValue(r.Context(), credKey{}, cred)))
	}
}

func userFrom(ctx context.Context) *domain.User {
	cred := credFrom(ctx)
	if cred == nil {
		return nil
	}
	return &cred.User
}

// credFrom is the credential this request authenticated with, nil on the
// unauthenticated identity route.
func credFrom(ctx context.Context) *domain.Credential {
	cred, _ := ctx.Value(credKey{}).(*domain.Credential)
	return cred
}

// db is the library as this request's credential may see it. Handlers read
// through this and never through s.Store, so a library hidden from a device is
// hidden from every answer rather than only from the list of libraries.
func (s *Server) db(ctx context.Context) *store.DB {
	return s.Store.Scoped(credFrom(ctx))
}

// deviceFrom reads how a Plex client described itself, for the token list.
// Client-supplied, so it is shown and never trusted.
func deviceFrom(r *http.Request) string {
	for _, header := range []string{"X-Plex-Device-Name", "X-Plex-Model", "X-Plex-Product", "X-Plex-Client-Identifier"} {
		if value := strings.TrimSpace(r.Header.Get(header)); value != "" {
			return value
		}
	}
	return ""
}

func (s *Server) logger() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// friendlyName is what clients show for this server.
//
// Read per request rather than held, because the admin interface can rename
// the server while it is running and a client that asked a second ago should
// see the new name without the server being restarted. It is one indexed point
// read against a table with a handful of rows.
func (s *Server) friendlyName(ctx context.Context) string {
	stored, err := s.Store.ServerValue(ctx, store.KeyFriendlyName)
	if err != nil {
		s.logger().Warn("could not read the server name", "error", err)
		return s.Name
	}
	if stored != "" {
		return stored
	}
	return s.Name
}

// root answers the address somebody pasted into a browser and the address a
// client checks its token against, which are the same address.
//
// A browser is redirected to an interface. Anything else gets the root
// MediaContainer, which is what a Plex client reads to learn a server's
// identity once it holds a credential -- and, because it is authenticated, the
// cheapest way for a client to find out whether the token it was given works.
func (s *Server) root(w http.ResponseWriter, r *http.Request) {
	if s.RootRedirect != "" && wantsHTML(r) {
		http.Redirect(w, r, s.RootRedirect, http.StatusFound)
		return
	}
	s.authenticate(s.serverInfo)(w, r)
}

// wantsHTML reports whether this request came from something rendering pages
// rather than reading an API.
//
// Browsers put text/html first in Accept; Plex clients ask for XML or JSON, or
// send no Accept header at all. A request that says it will take anything
// (*/*) is a tool rather than a browser, so it is answered as the API.
func wantsHTML(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept"), ",") {
		if media, _, _ := strings.Cut(strings.TrimSpace(part), ";"); media == "text/html" {
			return true
		}
	}
	return false
}

func (s *Server) serverInfo(w http.ResponseWriter, r *http.Request) {
	converts := s.converts()
	write(w, r, container{
		Size:              0,
		MachineIdentifier: s.MachineID,
		Version:           plexVersion(s.Version),
		FriendlyName:      s.friendlyName(r.Context()),
		// Whether this server belongs to a Bask account. Reported here and
		// not on /identity, which anybody can read.
		Claimed:         s.claimed(r.Context()),
		TranscoderVideo: &converts,
	})
}

// claimed reports whether this server is linked to an account service.
func (s *Server) claimed(ctx context.Context) bool {
	if s.Cloud == nil {
		return false
	}
	link, err := s.Cloud.Link(ctx)
	if err != nil {
		if !errors.Is(err, cloud.ErrNotLinked) {
			s.logger().Warn("could not read the account link", "error", err)
		}
		return false
	}
	return link != nil
}

func (s *Server) identity(w http.ResponseWriter, r *http.Request) {
	write(w, r, container{
		Size:              0,
		MachineIdentifier: s.MachineID,
		Version:           plexVersion(s.Version),
		FriendlyName:      s.friendlyName(r.Context()),
		Claimed:           false,
	})
}

func (s *Server) sections(w http.ResponseWriter, r *http.Request) {
	sections, err := s.db(r.Context()).Sections(r.Context())
	if err != nil {
		s.fail(w, "list sections", err)
		return
	}

	out := container{
		Identifier:     "com.plexapp.plugins.library",
		MediaTagPrefix: "/system/bundle/media/flags/",
		AllowSync:      true,
		Title1:         s.friendlyName(r.Context()),
	}
	for _, sec := range sections {
		e := entry{
			Elem:      "Directory",
			Key:       strconv.FormatInt(sec.ID, 10),
			Type:      sectionType(sec.Kind),
			Title:     sec.Title,
			Agent:     "tv.plex.agents.none",
			Scanner:   "BMS Scanner",
			Language:  "en-US",
			UUID:      s.MachineID + "-" + strconv.FormatInt(sec.ID, 10),
			UpdatedAt: millisOf(sec.UpdatedAt),
			Books:     sec.Kind == domain.SectionAudiobooks,
		}
		for _, root := range sec.Roots {
			e.Location = append(e.Location, location{ID: sec.ID, Path: root})
		}
		out.Directory = append(out.Directory, e)
	}
	out.Size = len(out.Directory)
	write(w, r, out)
}

// sectionType is what a client calls this kind of library. The names are
// Plex's, because a client decides which interface to show from this string:
// "artist" is a music library and "photo" is a photo one.
func sectionType(kind domain.SectionKind) string {
	switch kind {
	case domain.SectionShows:
		return "show"
	case domain.SectionMusic, domain.SectionAudiobooks:
		return "artist"
	case domain.SectionPhotos:
		return "photo"
	default:
		return "movie"
	}
}

func (s *Server) sectionAll(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad section", http.StatusBadRequest)
		return
	}
	section, err := s.db(r.Context()).Section(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "no such section", http.StatusNotFound)
		return
	}
	if err != nil {
		s.fail(w, "read section", err)
		return
	}

	kind := section.Kind.TopKind()
	viewGroup := string(kind)
	if want, nested := nestedWanted(r, kind); nested {
		want.Section = id
		if countOnly(r) {
			want.Size = 1
		}
		items, total, err := s.db(r.Context()).Inside(r.Context(), want)
		if err != nil {
			s.fail(w, "list items", err)
			return
		}
		if countOnly(r) {
			items = nil
		}
		s.list(w, r, section.Title, items, total)
		return
	}

	page := pageFrom(r)
	page.Genres = genresWanted(r)
	for _, kind := range store.TagKinds() {
		if kind == store.TagGenre {
			continue
		}
		if values := wordsWanted(r, kind); len(values) > 0 {
			page.Words = append(page.Words, store.WordFilter{
				Kinds: []store.TagKind{kind}, Values: values,
			})
		}
	}
	// One menu per role, because Plex names the role in the parameter.
	for _, role := range domain.CreditRoles() {
		if names := creditsWanted(r, role); len(names) > 0 {
			page.People = append(page.People, store.CreditFilter{
				Roles: []domain.CreditRole{role}, Names: names,
			})
		}
	}
	page.Studio = strings.TrimSpace(r.URL.Query().Get("studio"))
	page.Sort, page.Desc = store.ParseSort(r.URL.Query().Get("sort"))
	if countOnly(r) {
		page.Size = 1
	}
	items, total, err := s.db(r.Context()).SectionItems(r.Context(), id, kind, page)
	if err != nil {
		s.fail(w, "list items", err)
		return
	}
	if countOnly(r) {
		items = nil
	}

	out := container{
		Identifier:          "com.plexapp.plugins.library",
		MediaTagPrefix:      "/system/bundle/media/flags/",
		AllowSync:           true,
		LibrarySectionID:    section.ID,
		LibrarySectionTitle: section.Title,
		Title1:              section.Title,
		Title2:              "All " + section.Title,
		ViewGroup:           viewGroup,
		TotalSize:           total,
		Offset:              page.Start,
	}
	s.appendItems(r.Context(), &out, section, items, extrasFrom(r))
	write(w, r, out)
}

// maxMetadataKeys bounds one request for several items. A client pages through
// a library fifty or a hundred at a time.
const maxMetadataKeys = 200

// metadata answers for one item, or for several named with commas between
// them, which is how a client reads the streams of a whole page at once. Of
// several, the ones that are gone are left out; only when nothing is left is
// that an error.
func (s *Server) metadata(w http.ResponseWriter, r *http.Request) {
	keys := strings.Split(r.PathValue("key"), ",")
	if len(keys) > maxMetadataKeys {
		http.Error(w, "too many keys", http.StatusBadRequest)
		return
	}
	items := make([]domain.Item, 0, len(keys))
	for _, key := range keys {
		id, err := strconv.ParseInt(key, 10, 64)
		if err != nil {
			http.Error(w, "bad key", http.StatusBadRequest)
			return
		}
		item, err := s.db(r.Context()).Item(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			s.fail(w, "read item", err)
			return
		}
		items = append(items, *item)
	}
	if len(items) == 0 {
		http.Error(w, "no such item", http.StatusNotFound)
		return
	}
	// A page comes from one library, and an item that does not is rendered
	// without the library's name rather than under the wrong one.
	sectionID := items[0].SectionID
	for _, item := range items {
		if item.SectionID != sectionID {
			sectionID = 0
		}
	}
	section, err := s.db(r.Context()).Section(r.Context(), sectionID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, "read section", err)
		return
	}

	out := container{
		Identifier:     "com.plexapp.plugins.library",
		MediaTagPrefix: "/system/bundle/media/flags/",
		AllowSync:      true,
	}
	if section != nil {
		out.LibrarySectionID, out.LibrarySectionTitle = section.ID, section.Title
	}
	s.appendItems(r.Context(), &out, section, items, allExtras)
	if len(items) == 1 && truthy(r.URL.Query().Get("checkFiles")) {
		checkFiles(out.Metadata[0].Media)
	}
	if len(items) == 1 && items[0].Kind == domain.KindShow && truthy(r.URL.Query().Get("includeOnDeck")) {
		if next := s.nextOf(r.Context(), items[0].ID); next != nil {
			out.Metadata[0].OnDeck = &deck{Metadata: *next}
		}
	}
	write(w, r, out)
}

func (s *Server) children(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("key"), 10, 64)
	if err != nil {
		http.Error(w, "bad key", http.StatusBadRequest)
		return
	}
	parent, err := s.db(r.Context()).Item(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "no such item", http.StatusNotFound)
		return
	}
	if err != nil {
		s.fail(w, "read item", err)
		return
	}

	page := pageFrom(r)
	items, total, err := s.db(r.Context()).Children(r.Context(), id, page)
	if err != nil {
		s.fail(w, "list children", err)
		return
	}
	section, err := s.db(r.Context()).Section(r.Context(), parent.SectionID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, "read section", err)
		return
	}

	out := container{
		Identifier:     "com.plexapp.plugins.library",
		MediaTagPrefix: "/system/bundle/media/flags/",
		AllowSync:      true,
		ViewGroup:      childViewGroup(parent.Kind),
		Title1:         parent.Title,
		TotalSize:      total,
		Offset:         page.Start,
	}
	if section != nil {
		out.LibrarySectionID, out.LibrarySectionTitle = section.ID, section.Title
	}
	s.appendItems(r.Context(), &out, section, items, extrasFrom(r))
	write(w, r, out)
}

// childViewGroup is what is under one of these, which is how a client lays
// the next screen out: a grid of albums, a list of tracks, a wall of
// thumbnails.
//
// A photo album holds both albums and photographs, and "photo" is what Plex
// calls that mixture — the clients that read this show a wall of thumbnails
// with the folders among them, which is the right screen either way.
func childViewGroup(kind domain.Kind) string {
	switch kind {
	case domain.KindSeason:
		return "episode"
	case domain.KindShow:
		return "season"
	case domain.KindArtist:
		return "album"
	case domain.KindAlbum:
		return "track"
	case domain.KindPhotoAlbum:
		return "photo"
	default:
		return string(kind)
	}
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("query")
	if query == "" {
		write(w, r, container{Size: 0})
		return
	}
	items, total, err := s.db(r.Context()).Search(r.Context(), query, pageFrom(r))
	if err != nil {
		s.fail(w, "search", err)
		return
	}
	out := container{Identifier: "com.plexapp.plugins.library", TotalSize: total}
	s.appendItems(r.Context(), &out, nil, items, extrasFrom(r))
	write(w, r, out)
}

// timeline records playback progress. Plex clients call it every few seconds
// while playing, so it does the least work it can: resolve, write, 200.
func (s *Server) timeline(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	q := r.URL.Query()

	id, err := ratingKeyOf(q.Get("ratingKey"), q.Get("key"))
	if err != nil {
		http.Error(w, "bad ratingKey", http.StatusBadRequest)
		return
	}
	offset, _ := strconv.ParseInt(q.Get("time"), 10, 64)
	duration, _ := strconv.ParseInt(q.Get("duration"), 10, 64)

	p := domain.Progress{
		UserID:   user.ID,
		ItemID:   id,
		Offset:   time.Duration(offset) * time.Millisecond,
		Duration: time.Duration(duration) * time.Millisecond,
	}
	if q.Get("state") == "stopped" && domain.Finished(p.Offset, p.Duration) {
		p.Watched = true
	}
	if err := s.db(r.Context()).SaveProgress(r.Context(), p); err != nil {
		s.fail(w, "save progress", err)
		return
	}

	key := streamKey(r, id)
	switch {
	case q.Get("state") == "stopped":
		s.stopConverting(key)
		s.forget(key)
	default:
		s.report(r, nowplaying.Stream{
			Key: key, ItemID: id, Position: p.Offset, Duration: p.Duration,
			// The timeline is the one request that knows.
			Paused: q.Get("state") == "paused", PausedKnown: true,
		})
	}

	// Plex's own way of telling a client it has been stopped. The client
	// shows the sentence and stops, which is a better end to somebody's
	// evening than a player that simply stalls — and it costs nothing,
	// because the client was going to make this request anyway.
	if s.Playing != nil {
		if reason, stopping := s.Playing.Stopping(key); stopping {
			write(w, r, container{
				TerminationCode: plexTerminationStopped,
				TerminationText: reason,
			})
			return
		}
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) scrobble(w http.ResponseWriter, r *http.Request)   { s.setWatched(w, r, true) }
func (s *Server) unscrobble(w http.ResponseWriter, r *http.Request) { s.setWatched(w, r, false) }

func (s *Server) setWatched(w http.ResponseWriter, r *http.Request, watched bool) {
	user := userFrom(r.Context())
	id, err := ratingKeyOf(r.URL.Query().Get("key"), r.URL.Query().Get("ratingKey"))
	if err != nil {
		http.Error(w, "bad key", http.StatusBadRequest)
		return
	}

	item, err := s.db(r.Context()).Item(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "no such item", http.StatusNotFound)
		return
	}
	if err != nil {
		s.fail(w, "read item", err)
		return
	}

	p := domain.Progress{UserID: user.ID, ItemID: id, Duration: item.Duration, Watched: watched}
	if watched {
		p.Offset = item.Duration
	}
	if err := s.db(r.Context()).SaveProgress(r.Context(), p); err != nil {
		s.fail(w, "save progress", err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// streamPart serves the file itself.
//
// http.ServeContent does the work, which is the point: ranges, If-Range,
// If-Modified-Since and seeking are the standard library's problem, and this
// process holds one 32 KiB copy buffer per stream rather than any part of the
// file. A seek in a player is a Range header, so this is also what makes
// scrubbing work without a transcoder.
func (s *Server) streamPart(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad part", http.StatusBadRequest)
		return
	}
	p, err := s.db(r.Context()).Part(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "no such part", http.StatusNotFound)
		return
	}
	if err != nil {
		s.fail(w, "read part", err)
		return
	}

	// Where stopping a direct play actually happens: nothing is being
	// encoded, so the only thing this server controls is whether it keeps
	// handing over the file.
	key := streamKey(r, p.ItemID)
	if s.refused(w, key) {
		return
	}
	if s.tooManyStreams(w, r, key) {
		return
	}
	// Reported from here as well as from the timeline, so a client appears on
	// the page as soon as it starts reading rather than when it first says
	// where it has got to.
	s.report(r, nowplaying.Stream{Key: key, ItemID: p.ItemID, Mode: string(playback.ModeDirect)})

	if err := serve.File(w, r, p.Path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// The row outlived the file. Report it as gone rather than as a
			// server fault, and let the next scan prune the row.
			s.logger().Warn("part file is missing", "path", p.Path, "error", err)
			http.Error(w, "file is gone", http.StatusNotFound)
			return
		}
		s.fail(w, "stream part", err)
	}
}

// selectStreams remembers which sound and which subtitle this account wants
// with a file, so that they are the ones selected the next time, on whichever
// device that is.
//
// Zero is Plex's way of saying no subtitle. There is no such thing for sound.
func (s *Server) selectStreams(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad part", http.StatusBadRequest)
		return
	}
	ctx, q := r.Context(), r.URL.Query()
	sound, words := q.Has("audioStreamID"), q.Has("subtitleStreamID")
	soundID, soundErr := strconv.ParseInt(q.Get("audioStreamID"), 10, 64)
	wordsID, wordsErr := strconv.ParseInt(q.Get("subtitleStreamID"), 10, 64)
	if !sound && !words || sound && soundErr != nil || words && (wordsErr != nil || wordsID < 0) {
		http.Error(w, "which stream", http.StatusBadRequest)
		return
	}
	part, err := s.db(ctx).Part(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "no such part", http.StatusNotFound)
		return
	}
	if err != nil {
		s.fail(w, "read part", err)
		return
	}

	// Looked up before anything is written, so that a request naming one good
	// stream and one bad one changes nothing.
	var chosen *domain.Subtitle
	if wordsID != 0 {
		chosen, err = s.db(ctx).Subtitle(ctx, wordsID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && chosen.PartID != part.ID) {
			http.Error(w, "that file has no such subtitle", http.StatusNotFound)
			return
		}
		if err != nil {
			s.fail(w, "read subtitle", err)
			return
		}
	}
	user := userFrom(ctx).ID
	if sound {
		index, ours := streamIndex(soundID, part.ID)
		err := store.ErrNotFound
		if ours {
			err = s.db(ctx).ChooseAudio(ctx, user, part.ID, index)
		}
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "that file has no such sound", http.StatusNotFound)
			return
		}
		if err != nil {
			s.fail(w, "choose audio", err)
			return
		}
	}
	if words {
		if err := s.db(ctx).ChooseSubtitle(ctx, user, part.ID, chosen); err != nil {
			s.fail(w, "choose subtitle", err)
			return
		}
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) thumb(w http.ResponseWriter, r *http.Request) { s.serveImage(w, r, false) }
func (s *Server) art(w http.ResponseWriter, r *http.Request)   { s.serveImage(w, r, true) }

// serveImage sends an item's poster or backdrop, resized when asked.
func (s *Server) serveImage(w http.ResponseWriter, r *http.Request, backdrop bool) {
	if s.Artwork == nil {
		http.Error(w, "no artwork", http.StatusNotFound)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("key"), 10, 64)
	if err != nil {
		http.Error(w, "bad key", http.StatusBadRequest)
		return
	}
	item, err := s.db(r.Context()).Item(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "no such item", http.StatusNotFound)
		return
	}
	if err != nil {
		s.fail(w, "read item", err)
		return
	}

	s.writeItemImage(w, r, item, backdrop, intQuery(r, "width"), intQuery(r, "height"))
}

// photoTranscode serves Plex's resize endpoint.
//
// The url parameter is one of this server's own image paths, so the id and
// which image is wanted are parsed out of it rather than trusted as a target
// to fetch: an endpoint that resizes whatever URL it is handed is an open
// proxy, and this one is reachable with any valid token.
func (s *Server) photoTranscode(w http.ResponseWriter, r *http.Request) {
	if s.Artwork == nil {
		http.Error(w, "no artwork", http.StatusNotFound)
		return
	}
	raw := r.URL.Query().Get("url")
	if raw == "" {
		http.Error(w, "no url", http.StatusBadRequest)
		return
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		http.Error(w, "bad url", http.StatusBadRequest)
		return
	}

	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	// library/metadata/{id}/{thumb|art}
	if len(segments) != 4 || segments[0] != "library" || segments[1] != "metadata" {
		http.Error(w, "unsupported url", http.StatusBadRequest)
		return
	}
	id, err := strconv.ParseInt(segments[2], 10, 64)
	if err != nil {
		http.Error(w, "bad url", http.StatusBadRequest)
		return
	}
	item, err := s.db(r.Context()).Item(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "no such item", http.StatusNotFound)
		return
	}
	if err != nil {
		s.fail(w, "read item", err)
		return
	}

	s.writeItemImage(w, r, item, segments[3] == "art", intQuery(r, "width"), intQuery(r, "height"))
}

// writeItemImage sends whichever picture stands for an item.
//
// Two sources, because the two kinds of library work differently: a film's
// poster was fetched and lives in the artwork cache, while a photograph is
// the picture — it stays in the library and only its thumbnail is cached.
func (s *Server) writeItemImage(w http.ResponseWriter, r *http.Request, item *domain.Item, backdrop bool, width, height int) {
	if part, found := s.photoSource(r.Context(), item); found {
		if err := serve.Photo(w, r, s.Artwork, part.Path, width, height, part.Orientation); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				http.Error(w, "file is gone", http.StatusNotFound)
				return
			}
			s.fail(w, "serve photo", err)
		}
		return
	}

	key := item.PosterKey
	if backdrop {
		key = item.ArtKey
	}
	if key == "" {
		http.Error(w, "no image", http.StatusNotFound)
		return
	}
	var badges []string
	if !backdrop {
		badges = s.badges(r.Context(), item)
	}
	s.writeImage(w, r, key, width, height, badges...)
}

// badges is what to write on an item's poster. A failure draws none: a
// poster without them is worth more than no poster.
func (s *Server) badges(ctx context.Context, item *domain.Item) []string {
	found, err := s.db(ctx).Badges(ctx, item)
	if err != nil {
		s.logger().Warn("could not work out a poster's badges", "item", item.ID, "error", err)
	}
	return found
}

// photoSource is the file a photograph is shown from, or — for an album of
// them — the earliest photograph inside it, which is the only cover it has.
func (s *Server) photoSource(ctx context.Context, item *domain.Item) (domain.Part, bool) {
	switch item.Kind {
	case domain.KindPhoto:
		parts := item.Parts
		if len(parts) == 0 {
			found, err := s.db(ctx).Parts(ctx, item.ID)
			if err != nil {
				s.logger().Warn("could not read a photograph's file", "item", item.ID, "error", err)
				return domain.Part{}, false
			}
			parts = found
		}
		if len(parts) > 0 {
			return parts[0], true
		}
	case domain.KindPhotoAlbum:
		part, err := s.db(ctx).AlbumCover(ctx, item.ID)
		if err == nil {
			return *part, true
		}
		if !errors.Is(err, store.ErrNotFound) {
			s.logger().Warn("could not read an album cover", "item", item.ID, "error", err)
		}
	}
	return domain.Part{}, false
}

func (s *Server) writeImage(w http.ResponseWriter, r *http.Request, key string, width, height int, badges ...string) {
	if err := serve.Image(w, r, s.Artwork, key, width, height, badges...); err != nil {
		if errors.Is(err, artwork.ErrNotCached) {
			http.Error(w, "no image", http.StatusNotFound)
			return
		}
		s.fail(w, "serve artwork", err)
	}
}

func intQuery(r *http.Request, name string) int {
	if v := r.URL.Query().Get(name); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

// appendItems renders items into the right slice for their kind.
func (s *Server) appendItems(ctx context.Context, out *container, section *domain.Section, items []domain.Item, want extras) {
	user := userFrom(ctx)

	ids := make([]int64, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	var progress map[int64]domain.Progress
	if user != nil {
		if p, err := s.db(ctx).Progress(ctx, user.ID, ids); err == nil {
			progress = p
		} else {
			s.logger().Warn("could not read progress", "error", err)
		}
	}

	// Two queries for the whole page rather than two per row, and only when
	// the client said it wants them: a poster wall has no use for markers, and
	// a season of episodes would otherwise be fifty round trips to find out.
	var (
		markersByItem   map[int64][]domain.Marker
		chaptersByItem  map[int64][]domain.Chapter
		subtitlesByItem map[int64][]domain.Subtitle
		streamsByItem   map[int64][]domain.Stream
	)
	if want.markers {
		if m, err := s.db(ctx).Markers(ctx, ids); err == nil {
			markersByItem = m
		} else {
			s.logger().Warn("could not read markers", "error", err)
		}
	}
	if want.chapters {
		if c, err := s.db(ctx).Chapters(ctx, ids); err == nil {
			chaptersByItem = c
		} else {
			s.logger().Warn("could not read chapters", "error", err)
		}
	}

	if want.streams {
		if subs, err := s.db(ctx).Subtitles(ctx, ids); err == nil {
			subtitlesByItem = subs
		} else {
			s.logger().Warn("could not read subtitles", "error", err)
		}
		var account int64
		if user != nil {
			account = user.ID
		}
		if streams, err := s.db(ctx).Streams(ctx, account, ids); err == nil {
			streamsByItem = streams
		} else {
			s.logger().Warn("could not read streams", "error", err)
		}
		if user != nil {
			if err := s.db(ctx).SelectSubtitles(ctx, user.ID, subtitlesByItem); err != nil {
				s.logger().Warn("could not read subtitle choices", "error", err)
			}
		}
	}

	rel := s.relatives(ctx, items, ids)

	for _, it := range items {
		e := s.renderItem(it, section, rel, progress[it.ID],
			markersByItem[it.ID], chaptersByItem[it.ID], subtitlesByItem[it.ID], streamsByItem[it.ID])
		out.Metadata = append(out.Metadata, e)
	}
	out.Size = len(out.Metadata)
	if out.TotalSize == 0 {
		out.TotalSize = out.Size
	}
}

// related is the context a page of rows is rendered against: the containers
// above them, and how many things are under each.
type related struct {
	parents map[int64]domain.Item
	counts  map[int64]int
	leaves  map[int64]store.Leaves
}

func (r related) parent(id *int64) (domain.Item, bool) {
	if id == nil {
		return domain.Item{}, false
	}
	parent, found := r.parents[*id]
	return parent, found
}

// relatives reads what a page of rows needs to know about what is around it.
//
// Two queries for the page, not two per row: a client listing an album's
// tracks shows the album and the artist on every line, and a client listing
// photo albums shows how many photographs are in each. Both answers are the
// same for every row that shares a parent, and both are what a sixty-track
// album would otherwise ask sixty times.
func (s *Server) relatives(ctx context.Context, items []domain.Item, ids []int64) related {
	out := related{}

	wanted := make([]int64, 0, len(items))
	for _, it := range items {
		if it.ParentID != nil {
			wanted = append(wanted, *it.ParentID)
		}
	}
	if len(wanted) > 0 {
		parents, err := s.db(ctx).ItemsByIDs(ctx, wanted)
		if err != nil {
			s.logger().Warn("could not read parents", "error", err)
		} else {
			out.parents = parents
			// One more level, for the artist above an album and the show
			// above a season: a track's row carries both.
			grand := make([]int64, 0, len(parents))
			for _, parent := range parents {
				if parent.ParentID != nil {
					grand = append(grand, *parent.ParentID)
				}
			}
			if len(grand) > 0 {
				if more, err := s.db(ctx).ItemsByIDs(ctx, grand); err == nil {
					for id, item := range more {
						out.parents[id] = item
					}
				}
			}
		}
	}

	var containers []int64
	for _, it := range items {
		if isContainer(it.Kind) {
			containers = append(containers, it.ID)
		}
	}
	if len(containers) > 0 {
		if counts, err := s.db(ctx).ChildCounts(ctx, containers); err == nil {
			out.counts = counts
		} else {
			s.logger().Warn("could not count children", "error", err)
		}
		if user := userFrom(ctx); user != nil {
			if leaves, err := s.db(ctx).LeafCounts(ctx, user.ID, containers); err == nil {
				out.leaves = leaves
			} else {
				s.logger().Warn("could not count what was watched", "error", err)
			}
		}
	}
	return out
}

func (s *Server) renderItem(
	it domain.Item,
	section *domain.Section,
	rel related,
	p domain.Progress,
	itemMarkers []domain.Marker,
	itemChapters []domain.Chapter,
	itemSubtitles []domain.Subtitle,
	itemStreams []domain.Stream,
) entry {
	e := entry{
		Elem:          elementFor(it.Kind),
		RatingKey:     strconv.FormatInt(it.ID, 10),
		Key:           keyFor(it.ID),
		Type:          plexType(it.Kind),
		Title:         it.Title,
		Summary:       it.Summary,
		Year:          it.Year,
		Index:         it.Index,
		Duration:      it.Duration.Milliseconds(),
		AddedAt:       millisOf(it.AddedAt),
		UpdatedAt:     millisOf(it.UpdatedAt),
		GUID:          "bms://" + string(it.Kind) + "/" + strconv.FormatInt(it.ID, 10),
		ContentRating: it.Rating,
	}
	if isContainer(it.Kind) {
		// A container's key is its children, which is how a client knows to
		// descend rather than to play.
		e.Key = keyFor(it.ID) + "/children"
	}
	if n := rel.counts[it.ID]; n > 0 {
		e.ChildCount = n
	}
	if leaves := rel.leaves[it.ID]; leaves.All > 0 {
		// Said even when it is none: a client that is not told how many were
		// watched has nothing to draw the mark from.
		e.LeafCount, e.ViewedLeafCount = leaves.All, &leaves.Seen
	}
	if it.ProviderID != "" && (it.Kind == domain.KindMovie || it.Kind == domain.KindShow || it.Kind == domain.KindEpisode) {
		e.Guids = []guid{{ID: "tmdb://" + it.ProviderID}}
	}
	// No ids: Plex's tag ids are its own, and the only thing a client does
	// with one here is put it in the filter, which takes the name. The
	// listings at /library/sections/{id}/{genre,label,mood,style} accept
	// either.
	for _, name := range it.Genres {
		e.Genre = append(e.Genre, tag{Tag: name, Filter: "genre=" + url.QueryEscape(name)})
	}
	// A label and a tag both arrive as Label, because Plex's clients have no
	// element for the second and read a free word from the first. The order
	// puts labels before tags, which is the order they were written in.
	for _, name := range it.Labels {
		e.Label = append(e.Label, tag{Tag: name, Filter: "label=" + url.QueryEscape(name)})
	}
	for _, name := range it.Tags {
		e.Label = append(e.Label, tag{Tag: name, Filter: "tag=" + url.QueryEscape(name)})
	}
	for _, name := range it.Moods {
		e.Mood = append(e.Mood, tag{Tag: name, Filter: "mood=" + url.QueryEscape(name)})
	}
	for _, name := range it.Styles {
		e.Style = append(e.Style, tag{Tag: name, Filter: "style=" + url.QueryEscape(name)})
	}

	e.Studio = it.Studio
	for _, credit := range it.People {
		crew := func(into *[]tag, field string) {
			*into = append(*into, tag{Tag: credit.Name, Filter: field + "=" + url.QueryEscape(credit.Name)})
		}
		switch credit.Role {
		case domain.CreditDirector:
			crew(&e.Director, "director")
		case domain.CreditWriter:
			crew(&e.Writer, "writer")
		case domain.CreditProducer:
			crew(&e.Producer, "producer")
		case domain.CreditActor:
			// Plex's "role" attribute is the character, not the job, which
			// reads backwards and is what the clients look for.
			//
			// The id is how a client asks for the rest of this person's work,
			// and how it tells which entry in a cast list is the person whose
			// filmography it is already showing.
			one := role{ID: credit.ID, Tag: credit.Name, Role: credit.Part}
			if credit.Thumb != "" {
				one.Thumb = "/library/people/" + url.PathEscape(credit.Thumb)
			}
			e.Role = append(e.Role, one)
		}
	}
	if it.Disc > 0 {
		// Plex carries a track's disc as the parent's index, because the disc
		// is a level the hierarchy here does not have a row for.
		e.ParentIndex = it.Disc
	}
	if it.Kind == domain.KindTrack && it.Performer != "" {
		e.OriginalTitle = it.Performer
	}
	if !it.TakenAt.IsZero() {
		e.OriginallyAvailableAt = it.TakenAt.Format("2006-01-02")
	} else if !it.Aired.IsZero() {
		e.OriginallyAvailableAt = it.Aired.UTC().Format("2006-01-02")
	}

	if parent, found := rel.parent(it.ParentID); found {
		e.ParentRatingKey = strconv.FormatInt(parent.ID, 10)
		e.ParentKey = keyFor(parent.ID) + "/children"
		e.ParentTitle = parent.Title
		if parent.Index > 0 && it.Disc == 0 {
			e.ParentIndex = parent.Index
		}
		if parent.PosterKey != "" {
			e.ParentThumb = keyFor(parent.ID) + "/thumb"
		}
		if grand, found := rel.parent(parent.ParentID); found {
			e.GrandparentRatingKey = strconv.FormatInt(grand.ID, 10)
			e.GrandparentKey = keyFor(grand.ID)
			e.GrandparentTitle = grand.Title
			if grand.ArtKey != "" {
				e.GrandparentArt = keyFor(grand.ID) + "/art"
			}
			if grand.PosterKey != "" {
				e.GrandparentThumb = keyFor(grand.ID) + "/thumb"
			}
		}
	} else if it.ParentID != nil {
		e.ParentRatingKey = strconv.FormatInt(*it.ParentID, 10)
	}

	switch {
	case it.Kind == domain.KindPhoto || it.Kind == domain.KindPhotoAlbum:
		// A photograph is its own thumbnail, and an album's is the first
		// photograph in it: neither has artwork of its own in the cache, and
		// the thumb endpoint makes one from the file.
		e.Thumb = keyFor(it.ID) + "/thumb"
	case it.PosterKey != "":
		e.Thumb = keyFor(it.ID) + "/thumb"
	case e.ParentThumb != "":
		// A track has no cover of its own; the album's is the cover.
		e.Thumb = e.ParentThumb
	case e.GrandparentThumb != "":
		e.Thumb = e.GrandparentThumb
	}
	// A season and an episode are shown in front of their series' backdrop.
	switch {
	case it.ArtKey != "":
		e.Art = keyFor(it.ID) + "/art"
	case e.GrandparentArt != "":
		e.Art = e.GrandparentArt
	case it.ParentID != nil && rel.parents[*it.ParentID].ArtKey != "":
		e.Art = keyFor(*it.ParentID) + "/art"
	}
	if section != nil {
		e.LibrarySectionID, e.LibrarySectionTitle = section.ID, section.Title
	}
	if p.Offset > 0 && !p.Watched {
		e.ViewOffset = p.Offset.Milliseconds()
	}
	if p.ViewCount > 0 {
		e.ViewCount = p.ViewCount
	}
	if !p.UpdatedAt.IsZero() {
		e.LastViewedAt = millisOf(p.UpdatedAt)
	}

	for _, m := range itemMarkers {
		e.Marker = append(e.Marker, marker{
			ID:              m.ID,
			Type:            string(m.Type),
			StartTimeOffset: m.Start.Milliseconds(),
			EndTimeOffset:   m.End.Milliseconds(),
			// Plex marks the credits that run to the end of the file, which is
			// what lets a client offer "Next episode" instead of "Skip".
			Final: m.Type == domain.MarkerCredits && reachesEnd(m.End, it.Duration),
		})
	}
	for _, ch := range itemChapters {
		e.Chapter = append(e.Chapter, chapter{
			ID:              ch.ID,
			Index:           ch.Index,
			Tag:             ch.Title,
			Title:           ch.Title,
			StartTimeOffset: ch.Start.Milliseconds(),
			EndTimeOffset:   ch.End.Milliseconds(),
		})
	}

	if len(it.Parts) > 0 {
		m := media{ID: it.ID, Duration: it.Duration.Milliseconds(), Container: it.Parts[0].Container}
		m.describe(itemStreams, it.Parts[0].ID)
		if it.Kind == domain.KindPhoto {
			width, height := displaySize(it.Parts[0])
			m.Width, m.Height = width, height
			if height > 0 {
				m.AspectRatio = float64(width) / float64(height)
			}
		}
		if it.Kind == domain.KindTrack {
			// Derived from the container and the file's own size, because a
			// track is listed in its thousands and a probe per row would make
			// opening an album a minute of ffprobe. A client that needs the
			// exact streams reads them from the file it is handed.
			m.AudioCodec = audioCodecOf(it.Parts[0].Container)
			m.AudioChannels = 2
			if it.Duration > 0 {
				m.Bitrate = int(float64(it.Parts[0].Size*8) / it.Duration.Seconds() / 1000)
			}
		}
		for _, pt := range it.Parts {
			m.Part = append(m.Part, part{
				ID:        pt.ID,
				Key:       "/library/parts/" + strconv.FormatInt(pt.ID, 10),
				File:      pt.Path,
				Size:      pt.Size,
				Container: pt.Container,
				Duration:  it.Duration.Milliseconds(),
				Stream:    append(mediaStreams(itemStreams, pt.ID), subtitleStreams(itemSubtitles, pt.ID)...),
			})
		}
		e.Media = append(e.Media, m)
	}
	return e
}

// displaySize is a photograph's dimensions as they are meant to be seen,
// which is its stored dimensions with a quarter turn applied where its EXIF
// asks for one. A client that was told 4032x3024 for a picture it then
// receives rotated lays the page out wrong.
func displaySize(p domain.Part) (width, height int) {
	if p.Orientation >= 5 && p.Orientation <= 8 {
		return p.Height, p.Width
	}
	return p.Width, p.Height
}

// audioCodecOf is what is in a file of this kind, by its extension.
//
// A mapping rather than a probe: the extension and the codec are the same
// thing for every format here except the two noted, and this is read for
// every row of every album.
func audioCodecOf(container string) string {
	switch strings.ToLower(container) {
	case "mp3":
		return "mp3"
	case "flac":
		return "flac"
	case "m4a", "m4b", "aac", "alac":
		// An M4A is AAC unless it is ALAC, which the extension does not say.
		return "aac"
	case "ogg", "oga":
		return "vorbis"
	case "opus":
		return "opus"
	case "wav", "aiff", "aif":
		return "pcm"
	case "wma":
		return "wmav2"
	case "ape":
		return "ape"
	case "wv":
		return "wavpack"
	default:
		return strings.ToLower(container)
	}
}

// subtitleStream hands over the text of one subtitle.
//
// Plex answers this only for sidecar files and returns 501 for a stream
// inside the container; BMS serves both, because pulling one stream out of a
// file with ffmpeg is the same work as converting a sidecar and a client that
// cannot demux is a client that would otherwise show nothing.
func (s *Server) subtitleStream(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	id, want := splitStreamKey(key)
	if id <= 0 {
		http.Error(w, "bad stream", http.StatusBadRequest)
		return
	}
	sub, err := s.db(r.Context()).Subtitle(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "no such stream", http.StatusNotFound)
		return
	}
	if err != nil {
		s.fail(w, "read subtitle", err)
		return
	}

	body, format, err := s.subtitles().Text(r.Context(), *sub, want)
	switch {
	case errors.Is(err, subtitles.ErrNotText):
		// A picture of words. The client's own renderer can draw it from the
		// file during a direct play; there is nothing to hand over here.
		http.Error(w, "that subtitle is a picture, not text", http.StatusNotImplemented)
		return
	case errors.Is(err, subtitles.ErrNoConverter):
		http.Error(w, "this server has no ffmpeg to convert that subtitle", http.StatusNotImplemented)
		return
	case err != nil:
		s.fail(w, "convert subtitle", err)
		return
	}

	w.Header().Set("Content-Type", format.ContentType())
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}

// splitStreamKey reads "12" and "12.srt" alike: the number is the stream and
// the extension, when there is one, is the format being asked for.
func splitStreamKey(key string) (int64, subtitles.Format) {
	name, ext, found := strings.Cut(key, ".")
	id, err := strconv.ParseInt(name, 10, 64)
	if err != nil {
		return 0, subtitles.Auto
	}
	if !found {
		return id, subtitles.Auto
	}
	return id, subtitles.FormatOf(strings.TrimPrefix(ext, "timed."))
}

func (s *Server) subtitles() *subtitles.Converter {
	if s.Subtitles != nil {
		return s.Subtitles
	}
	// Without one configured, the two conversions that need no ffmpeg still
	// work: a sidecar in the format asked for, and SubRip as WebVTT.
	return &subtitles.Converter{}
}

// subtitleStreams renders one file's subtitles as Plex Stream elements.
//
// A sidecar carries a key — the URL its text is at — and a stream inside the
// container does not, which is exactly how a Plex client tells the two apart
// and decides whether to fetch anything at all.
func subtitleStreams(subs []domain.Subtitle, partID int64) []stream {
	var out []stream
	for _, sub := range subs {
		if sub.PartID != partID {
			continue
		}
		language := scan.LanguageName(sub.Language)
		entry := stream{
			ID:              sub.ID,
			StreamType:      streamSubtitle,
			Index:           sub.StreamIndex,
			Codec:           sub.Codec,
			Language:        language,
			LanguageCode:    sub.Language,
			Title:           sub.Title,
			DisplayTitle:    subtitleTitle(sub, language),
			ExtendedTitle:   subtitleTitle(sub, language),
			Selected:        sub.Selected,
			Default:         sub.Default,
			Forced:          sub.Forced,
			HearingImpaired: sub.Hearing,
		}
		if sub.External {
			entry.Index = 0
			entry.Key = "/library/streams/" + strconv.FormatInt(sub.ID, 10)
			if subtitles.Corrected(sub) {
				// Another address for another text. Bask remembers what it
				// measured by address, and would otherwise correct the
				// corrected file a second time.
				entry.Key += ".timed"
			}
		}
		out = append(out, entry)
	}
	return out
}

// subtitleTitle is what a person picks from a menu: the language first,
// because that is what they are looking for, then what makes this track
// different from the others in the same language.
func subtitleTitle(sub domain.Subtitle, language string) string {
	parts := []string{language}
	if sub.Title != "" && !strings.EqualFold(sub.Title, language) {
		parts = append(parts, sub.Title)
	}
	if sub.Forced {
		parts = append(parts, "Forced")
	}
	if sub.Hearing {
		parts = append(parts, "SDH")
	}
	if sub.External {
		parts = append(parts, "External")
	}
	return strings.Join(parts, " · ")
}

// extras is what a client asked to be told beyond the item itself.
//
// Plex makes these opt-in per request (includeMarkers=1, includeChapters=1)
// and the clients send them only where they matter — Bask asks on the calls it
// makes before playback, and not while drawing a library. Honouring that is
// what keeps browsing a library two queries rather than two per poster.
type extras struct {
	markers  bool
	chapters bool

	// streams are the tracks inside a file and the sidecars beside it. Sent
	// on the single-item call always, because that is what a client reads
	// before playback, and on a listing only when asked: a poster wall has no
	// use for them and they would be a query per page for nothing.
	streams bool
}

// allExtras is what the single-item metadata call serves regardless of what
// was asked for: it is one row, the extra cost is two indexed lookups, and a
// client that forgot the parameter still gets a Skip Intro button.
var allExtras = extras{markers: true, chapters: true, streams: true}

func extrasFrom(r *http.Request) extras {
	q := r.URL.Query()
	return extras{
		markers:  truthy(q.Get("includeMarkers")),
		chapters: truthy(q.Get("includeChapters")),
		streams:  truthy(q.Get("includeStreams")) || truthy(q.Get("includeSubtitles")),
	}
}

// truthy accepts what the clients actually send: 1, true, yes.
func truthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

// reachesEnd reports whether a marker runs to the end of the file, allowing a
// second of slack: a credits marker and a container's own duration disagree by
// a frame or two routinely, and a client switching on "is this the end" should
// not be decided by rounding.
func reachesEnd(end, duration time.Duration) bool {
	if duration <= 0 {
		return false
	}
	return duration-end <= time.Second
}

// pageFrom reads the window the client asked for. Plex takes it as headers or
// under the same names in the query, and clients use both.
func pageFrom(r *http.Request) store.Page {
	return store.Page{Start: intFrom(r, "X-Plex-Container-Start"), Size: intFrom(r, "X-Plex-Container-Size")}
}

// countOnly is a client asking for a page of nothing, which is how it asks
// how many there are. No size at all is a different question.
func countOnly(r *http.Request) bool {
	const name = "X-Plex-Container-Size"
	asked := r.Header.Get(name)
	if asked == "" {
		asked = r.URL.Query().Get(name)
	}
	return strings.TrimSpace(asked) == "0"
}

func intFrom(r *http.Request, name string) int {
	for _, v := range []string{r.Header.Get(name), r.URL.Query().Get(name)} {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return 0
}

// ratingKeyOf accepts either a bare id or a /library/metadata/{id} key, since
// clients send both depending on the call.
func ratingKeyOf(values ...string) (int64, error) {
	for _, v := range values {
		if v == "" {
			continue
		}
		v = strings.TrimPrefix(v, "/library/metadata/")
		v = strings.TrimSuffix(v, "/children")
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			return id, nil
		}
	}
	return 0, errors.New("no usable rating key")
}

func (s *Server) fail(w http.ResponseWriter, what string, err error) {
	s.logger().Error("request failed", "what", what, "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}
