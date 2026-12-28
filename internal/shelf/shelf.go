// Package shelf answers the parts of Audiobookshelf's API that a program
// managing audiobooks calls, so that one of those can be pointed at this
// server as it is.
//
// Spokarr is the one it was written against: it asks for books, puts them in
// the library folder, asks for a scan, looks for the new book by its path,
// and then tidies its tags and chapters. What an Audiobookshelf app needs to
// play something is not here, because Bask does that.
package shelf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/store"
)

// Prefix is where this lives, and what goes on the end of the address given
// to a program that asks for an Audiobookshelf one. Its own place because
// Audiobookshelf's paths, /login among them, are too general for the root.
const Prefix = "/audiobookshelf"

// spokenVersion is the Audiobookshelf release whose API this follows. Programs
// compare it before using what came later, and API keys arrived in 2.26.
const spokenVersion = "2.26.0"

// maxBody bounds a request. The largest is a list of chapters.
const maxBody = 2 << 20

// Scanner looks at a library's folders again.
type Scanner interface {
	ScanLibrary(ctx context.Context, sectionID int64) error
}

// Server is the interface. Scan nil means a scan cannot be asked for.
type Server struct {
	Store *store.DB
	Log   *slog.Logger
	Scan  Scanner

	// ChapterSource is where chapters are looked up by Audible id, and empty
	// for the public one. Only asked when a client asks for them.
	ChapterSource string
	Client        *http.Client
}

type credKey struct{}

func (s *Server) db(ctx context.Context) *store.DB {
	return s.Store.Scoped(credOf(ctx))
}

func credOf(ctx context.Context) *domain.Credential {
	cred, _ := ctx.Value(credKey{}).(*domain.Credential)
	return cred
}

func userOf(ctx context.Context) domain.User { return credOf(ctx).User }

// Handler is everything under [Prefix].
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	open := func(pattern string, h http.HandlerFunc) {
		method, path, _ := strings.Cut(pattern, " ")
		mux.HandleFunc(method+" "+Prefix+path, h)
	}
	authed := func(pattern string, h http.HandlerFunc) { open(pattern, s.authenticate(h)) }
	owner := func(pattern string, h http.HandlerFunc) {
		authed(pattern, func(w http.ResponseWriter, r *http.Request) {
			if !userOf(r.Context()).Admin {
				http.Error(w, "this needs an administrator's token", http.StatusForbidden)
				return
			}
			h(w, r)
		})
	}

	open("GET /status", s.status)
	open("GET /ping", func(w http.ResponseWriter, _ *http.Request) { answer(w, map[string]any{"success": true}) })
	open("POST /login", s.login)

	authed("GET /api/me", s.me)
	authed("GET /api/libraries", s.libraries)
	authed("GET /api/libraries/{library}", s.library)
	authed("GET /api/libraries/{library}/items", s.items)
	authed("GET /api/items/{item}", s.item)

	owner("GET /api/users", s.users)
	owner("POST /api/users", s.createUser)
	owner("POST /api/api-keys", s.createKey)
	owner("POST /api/libraries/{library}/scan", s.scan)
	owner("POST /api/items/{item}/match", s.match)
	owner("PATCH /api/items/{item}/media", s.editMedia)
	owner("POST /api/items/{item}/chapters", s.setChapters)
	owner("GET /api/search/chapters", s.findChapters)
	return mux
}

func (s *Server) authenticate(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !found || token == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		cred, err := s.Store.Credential(r.Context(), token)
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if err != nil {
			s.fail(w, "look up token", err)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), credKey{}, cred)))
	}
}

func (s *Server) fail(w http.ResponseWriter, what string, err error) {
	if s.Log != nil {
		s.Log.Error("audiobookshelf api: "+what, "error", err)
	}
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func answer(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(value)
}

func read(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(into); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return false
	}
	return true
}

func (s *Server) status(w http.ResponseWriter, _ *http.Request) {
	answer(w, map[string]any{
		"app": "audiobookshelf", "serverVersion": spokenVersion, "isInit": true,
		"language": "en-us", "authMethods": []string{"local"}, "authFormData": map[string]any{},
	})
}

// login takes a username and one of that account's tokens, because this
// server has no passwords: the token is what goes in the password field, the
// same as it is for a Jellyfin client.
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !read(w, r, &body) {
		return
	}
	user, err := s.Store.UserForToken(r.Context(), strings.TrimSpace(body.Password))
	if errors.Is(err, store.ErrNotFound) || (err == nil && !strings.EqualFold(strings.TrimSpace(body.Username), user.Username)) {
		http.Error(w, "Invalid username or password", http.StatusUnauthorized)
		return
	}
	if err != nil {
		s.fail(w, "look up token", err)
		return
	}
	out := userFor(*user)
	out["accessToken"], out["token"] = body.Password, body.Password
	answer(w, map[string]any{"user": out, "userDefaultLibraryId": nil, "serverSettings": map[string]any{"version": spokenVersion}})
}

func userFor(u domain.User) map[string]any {
	kind := "user"
	if u.Admin {
		kind = "admin"
	}
	return map[string]any{
		"id": strconv.FormatInt(u.ID, 10), "username": u.Username, "type": kind, "email": nil,
		"isActive": true, "isLocked": false, "librariesAccessible": []string{}, "itemTagsSelected": []string{},
		"createdAt": u.CreatedAt.UnixMilli(),
	}
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) { answer(w, userFor(userOf(r.Context()))) }

func (s *Server) users(w http.ResponseWriter, r *http.Request) {
	all, err := s.Store.Users(r.Context())
	if err != nil {
		s.fail(w, "list users", err)
		return
	}
	out := make([]map[string]any, 0, len(all))
	for _, one := range all {
		out = append(out, userFor(one))
	}
	answer(w, map[string]any{"users": out})
}

// createUser refuses. A program making an account here would choose its
// password, and this server has none to choose.
func (s *Server) createUser(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "accounts are made on the Users page of the admin interface", http.StatusNotImplemented)
}

// createKey issues a token to the administrator asking, which appears with
// the others on the Users page and is revoked there.
func (s *Server) createKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if !read(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = "Audiobookshelf API key"
	}
	if runes := []rune(name); len(runes) > 64 {
		name = string(runes[:64])
	}
	if credOf(r.Context()).Restricted {
		// A token narrowed to some libraries must not be able to make itself
		// one that is not.
		http.Error(w, "this token is limited to some libraries", http.StatusForbidden)
		return
	}
	user := userOf(r.Context())
	token, err := s.Store.IssueToken(r.Context(), user.ID, name)
	if err != nil {
		s.fail(w, "issue a token", err)
		return
	}
	answer(w, map[string]any{"apiKey": map[string]any{
		"id": name, "name": name, "isActive": true, "userId": strconv.FormatInt(user.ID, 10), "apiKey": token,
	}})
}

// slashed is a path as a program in a container writes it. Spokarr finds the
// book it imported by comparing paths, and it only knows forward slashes.
func slashed(path string) string { return strings.ReplaceAll(path, `\`, "/") }

func libraryFor(section domain.Section) map[string]any {
	id := strconv.FormatInt(section.ID, 10)
	folders := make([]map[string]any, 0, len(section.Roots))
	for i, root := range section.Roots {
		folders = append(folders, map[string]any{
			"id": fmt.Sprintf("%s-%d", id, i), "fullPath": slashed(root), "libraryId": id,
		})
	}
	return map[string]any{
		"id": id, "name": section.Title, "mediaType": "book", "folders": folders,
		"icon": "audiobookshelf", "provider": "audible", "displayOrder": section.ID,
		"createdAt": section.CreatedAt.UnixMilli(), "lastUpdate": section.UpdatedAt.UnixMilli(),
	}
}

func (s *Server) libraries(w http.ResponseWriter, r *http.Request) {
	sections, err := s.db(r.Context()).Sections(r.Context())
	if err != nil {
		s.fail(w, "list libraries", err)
		return
	}
	out := []map[string]any{}
	for _, section := range sections {
		if section.Kind == domain.SectionAudiobooks {
			out = append(out, libraryFor(section))
		}
	}
	answer(w, map[string]any{"libraries": out})
}

func (s *Server) libraryNamed(w http.ResponseWriter, r *http.Request) (*domain.Section, bool) {
	id, err := strconv.ParseInt(r.PathValue("library"), 10, 64)
	if err != nil {
		http.Error(w, "Library not found", http.StatusNotFound)
		return nil, false
	}
	section, err := s.db(r.Context()).Section(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && section.Kind != domain.SectionAudiobooks) {
		http.Error(w, "Library not found", http.StatusNotFound)
		return nil, false
	}
	if err != nil {
		s.fail(w, "read library", err)
		return nil, false
	}
	return section, true
}

func (s *Server) library(w http.ResponseWriter, r *http.Request) {
	if section, ok := s.libraryNamed(w, r); ok {
		answer(w, libraryFor(*section))
	}
}

func (s *Server) items(w http.ResponseWriter, r *http.Request) {
	section, ok := s.libraryNamed(w, r)
	if !ok {
		return
	}
	books, err := s.db(r.Context()).Books(r.Context(), userOf(r.Context()).ID, store.BookFilter{SectionID: section.ID})
	if err != nil {
		s.fail(w, "list books", err)
		return
	}
	total := len(books)
	// No limit, or a limit of nothing, is everything.
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if limit > 0 {
		from := min(max(page, 0)*limit, total)
		books = books[from:min(from+limit, total)]
	}
	out := make([]map[string]any, 0, len(books))
	for _, one := range books {
		out = append(out, itemFor(one))
	}
	answer(w, map[string]any{
		"results": out, "total": total, "limit": max(limit, 0), "page": max(page, 0),
		"mediaType": "book", "minified": true,
	})
}

func itemFor(b store.BookSummary) map[string]any {
	id, library := strconv.FormatInt(b.Item.ID, 10), strconv.FormatInt(b.Item.SectionID, 10)
	series := b.Book.Series
	if series != "" && b.Book.Position != "" {
		series += " #" + b.Book.Position
	}
	return map[string]any{
		"id": id, "libraryId": library, "path": slashed(b.Book.Folder), "relPath": slashed(b.Book.Folder),
		"isFile": false, "isMissing": false, "isInvalid": false, "mediaType": "book",
		"addedAt": b.Item.AddedAt.UnixMilli(), "updatedAt": b.Item.UpdatedAt.UnixMilli(),
		"numFiles": b.Files, "size": b.Size,
		"media": map[string]any{
			"id": id, "libraryItemId": id, "tags": orEmpty(b.Item.Tags),
			"numTracks": b.Files, "numAudioFiles": b.Files, "duration": b.Duration.Seconds(), "size": b.Size,
			"metadata": map[string]any{
				"title": b.Item.Title, "titleIgnorePrefix": b.Item.SortTitle, "subtitle": b.Book.Subtitle,
				"authorName": strings.Join(b.Book.Authors, ", "), "narratorName": strings.Join(b.Book.Narrators, ", "),
				"seriesName": series, "genres": orEmpty(b.Item.Genres), "publishedYear": yearText(b.Item.Year),
				"publisher": b.Book.Publisher, "description": b.Item.Summary, "isbn": b.Book.ISBN,
				"asin": b.Book.ASIN, "language": b.Book.Language, "explicit": false, "abridged": false,
			},
		},
	}
}

func yearText(year int) any {
	if year == 0 {
		return nil
	}
	return strconv.Itoa(year)
}

func orEmpty(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func (s *Server) bookNamed(w http.ResponseWriter, r *http.Request) (*store.BookSummary, bool) {
	id, _ := strconv.ParseInt(r.PathValue("item"), 10, 64)
	book, err := s.db(r.Context()).Book(r.Context(), userOf(r.Context()).ID, id)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "Not Found", http.StatusNotFound)
		return nil, false
	}
	if err != nil {
		s.fail(w, "read book", err)
		return nil, false
	}
	// A listing carries genres alone, and what a client does with tags is
	// add to them.
	if book.Item.Tags, err = s.db(r.Context()).Tags(r.Context(), store.TagTag, book.Item.ID); err != nil {
		s.fail(w, "read tags", err)
		return nil, false
	}
	return book, true
}

func (s *Server) item(w http.ResponseWriter, r *http.Request) {
	book, ok := s.bookNamed(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	files, err := s.db(ctx).BookFiles(ctx, book.Item.ID)
	if err != nil {
		s.fail(w, "read book files", err)
		return
	}
	chapters, err := s.db(ctx).BookChapters(ctx, book.Item.ID, files)
	if err != nil {
		s.fail(w, "read chapters", err)
		return
	}
	audio := make([]map[string]any, 0, len(files))
	for i, file := range files {
		if len(file.Item.Parts) == 0 {
			continue
		}
		part := file.Item.Parts[0]
		path := slashed(part.Path)
		audio = append(audio, map[string]any{
			"index": i + 1, "ino": strconv.FormatInt(part.ID, 10), "duration": file.Item.Duration.Seconds(),
			"metadata": map[string]any{"filename": path[strings.LastIndex(path, "/")+1:], "path": path, "size": part.Size},
			"metaTags": map[string]any{"tagTitle": file.Item.Title},
		})
	}
	listed := make([]map[string]any, 0, len(chapters))
	for i, c := range chapters {
		listed = append(listed, map[string]any{
			"id": i, "start": c.Start.Seconds(), "end": c.End.Seconds(), "title": c.Title,
		})
	}
	out := itemFor(*book)
	media := out["media"].(map[string]any)
	media["audioFiles"], media["chapters"] = audio, listed
	answer(w, out)
}

func (s *Server) scan(w http.ResponseWriter, r *http.Request) {
	section, ok := s.libraryNamed(w, r)
	if !ok {
		return
	}
	if s.Scan == nil {
		http.Error(w, "this server cannot scan", http.StatusServiceUnavailable)
		return
	}
	if err := s.Scan.ScanLibrary(r.Context(), section.ID); err != nil {
		s.fail(w, "start a scan", err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// match changes nothing. It asks for a book to be described from Audible, and
// the program asking has already written that description into the folder,
// where the scan read it.
func (s *Server) match(w http.ResponseWriter, r *http.Request) {
	if book, ok := s.bookNamed(w, r); ok {
		answer(w, map[string]any{"updated": false, "libraryItem": itemFor(*book)})
	}
}

func (s *Server) editMedia(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Tags *[]string `json:"tags"`
	}
	if !read(w, r, &body) {
		return
	}
	book, ok := s.bookNamed(w, r)
	if !ok {
		return
	}
	if body.Tags != nil {
		if err := s.db(r.Context()).SetTags(r.Context(), store.TagTag, book.Item.ID, *body.Tags); err != nil {
			s.fail(w, "set tags", err)
			return
		}
		book.Item.Tags = *body.Tags
	}
	answer(w, map[string]any{"updated": body.Tags != nil, "libraryItem": itemFor(*book)})
}

func (s *Server) setChapters(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Chapters []struct {
			Start float64 `json:"start"`
			End   float64 `json:"end"`
			Title string  `json:"title"`
		} `json:"chapters"`
	}
	if !read(w, r, &body) {
		return
	}
	book, ok := s.bookNamed(w, r)
	if !ok {
		return
	}
	chapters := make([]domain.Chapter, 0, len(body.Chapters))
	for _, c := range body.Chapters {
		if c.Start < 0 || c.End <= c.Start {
			http.Error(w, "a chapter ends before it starts", http.StatusBadRequest)
			return
		}
		chapters = append(chapters, domain.Chapter{
			Index: len(chapters) + 1, Title: strings.TrimSpace(c.Title), Start: seconds(c.Start), End: seconds(c.End),
		})
	}
	if len(chapters) == 0 {
		http.Error(w, "no chapters", http.StatusBadRequest)
		return
	}
	if err := s.db(r.Context()).SetBookChapters(r.Context(), book.Item.ID, chapters); err != nil {
		s.fail(w, "set chapters", err)
		return
	}
	answer(w, map[string]any{"success": true, "updated": true})
}

func seconds(value float64) time.Duration {
	return time.Duration(value * float64(time.Second)).Round(time.Millisecond)
}

var (
	audibleID = regexp.MustCompile(`^[A-Z0-9]{10}$`)
	region    = regexp.MustCompile(`^[a-z]{2}$`)
)

// findChapters passes a request for an Audible edition's chapters on to
// Audnexus, which is where Audiobookshelf gets them too. The id and the
// region are all that is sent.
func (s *Server) findChapters(w http.ResponseWriter, r *http.Request) {
	asin, where := strings.ToUpper(r.URL.Query().Get("asin")), strings.ToLower(r.URL.Query().Get("region"))
	if where == "" {
		where = "us"
	}
	if !audibleID.MatchString(asin) || !region.MatchString(where) {
		http.Error(w, "bad asin or region", http.StatusBadRequest)
		return
	}
	base := s.ChapterSource
	if base == "" {
		base = "https://api.audnex.us"
	}
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet,
		base+"/books/"+asin+"/chapters?region="+url.QueryEscape(where), nil)
	if err != nil {
		s.fail(w, "look up chapters", err)
		return
	}
	res, err := client.Do(req)
	if err != nil {
		http.Error(w, "the chapter service did not answer", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	var found map[string]any
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, maxBody)).Decode(&found) != nil {
		answer(w, map[string]any{"error": "Chapters not found"})
		return
	}
	answer(w, found)
}
