// Package trakt reads one list off Trakt, which is where people keep the
// story order of a universe: no database of facts holds it, because it is an
// opinion somebody took the trouble to write down.
//
// Lists only, by a link somebody chose, with an application key of their own.
// Nothing about the library is sent.
package trakt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	endpoint  = "https://api.trakt.tv"
	userAgent = "BaskMediaServer/1.0"

	// perPage is the largest page the service commonly gives, and maxPages
	// how many are read of a list before it is called too long.
	perPage  = 250
	maxPages = 40

	maxResponseBytes = 16 << 20
)

var (
	// ErrNoKey means nobody has saved an application key.
	ErrNoKey = errors.New("save a Trakt client ID first")
	// ErrNotAList means a link does not lead to one.
	ErrNotAList = errors.New("that is not a link to a Trakt list: it should look like https://trakt.tv/users/somebody/lists/a-list")
	// ErrNoList means there is nothing there, or it is private.
	ErrNoList = errors.New("Trakt has no such list, or it is private")
	// ErrRefused means the key was not taken.
	ErrRefused = errors.New("Trakt refused the client ID")
)

// Entry is one line of a list: a film, a whole series, a season or an
// episode.
type Entry struct {
	Show bool
	// ID is the film's or the series' id at TMDB.
	ID string
	// Season and Episode are nil for "all of it".
	Season  *int
	Episode *int
	// Name is how to say which one is missing.
	Name string
}

// Client reads lists.
type Client struct {
	// Key resolves the application key when it is needed, because it can be
	// saved while the server runs.
	Key  func(ctx context.Context) (string, error)
	HTTP *http.Client
	// Endpoint is swapped in tests.
	Endpoint string
}

var slug = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// Path is the part of a link that names the list, which is also what it is
// remembered by.
func Path(link string) (string, error) {
	link = strings.TrimSpace(link)
	if !strings.Contains(link, "://") {
		link = "https://" + link
	}
	at, err := url.Parse(link)
	if err != nil {
		return "", ErrNotAList
	}
	host := strings.ToLower(at.Hostname())
	if host != "trakt.tv" && !strings.HasSuffix(host, ".trakt.tv") {
		return "", ErrNotAList
	}
	parts := strings.Split(strings.Trim(at.Path, "/"), "/")
	for _, part := range parts {
		if !slug.MatchString(part) || strings.Trim(part, ".") == "" {
			return "", ErrNotAList
		}
	}
	switch {
	case len(parts) >= 4 && parts[0] == "users" && parts[2] == "lists":
		return "/users/" + parts[1] + "/lists/" + parts[3], nil
	case len(parts) >= 3 && parts[0] == "lists" && parts[1] == "official":
		return "/lists/" + parts[2], nil
	case len(parts) >= 2 && parts[0] == "lists":
		return "/lists/" + parts[1], nil
	}
	return "", ErrNotAList
}

// List reads a list's name and what is on it, in the order its owner gave it.
func (c *Client) List(ctx context.Context, path string) (string, []Entry, error) {
	key, err := c.Key(ctx)
	if err != nil {
		return "", nil, err
	}
	if key == "" {
		return "", nil, ErrNoKey
	}

	var about struct {
		Name string `json:"name"`
	}
	if _, err := c.get(ctx, key, path, &about); err != nil {
		return "", nil, err
	}

	type ids struct {
		TMDB int64 `json:"tmdb"`
	}
	type line struct {
		Rank  int    `json:"rank"`
		Type  string `json:"type"`
		Movie *struct {
			Title string `json:"title"`
			Year  int    `json:"year"`
			IDs   ids    `json:"ids"`
		} `json:"movie"`
		Show *struct {
			Title string `json:"title"`
			IDs   ids    `json:"ids"`
		} `json:"show"`
		Season *struct {
			Number int `json:"number"`
		} `json:"season"`
		Episode *struct {
			Season int `json:"season"`
			Number int `json:"number"`
		} `json:"episode"`
	}
	var lines []line
	for page := 1; ; page++ {
		if page > maxPages {
			return "", nil, fmt.Errorf("that list is longer than %d entries", perPage*maxPages)
		}
		var some []line
		pages, err := c.get(ctx, key, fmt.Sprintf("%s/items/movie,show,season,episode?page=%d&limit=%d", path, page, perPage), &some)
		if err != nil {
			return "", nil, err
		}
		lines = append(lines, some...)
		if len(some) == 0 || page >= pages {
			break
		}
	}
	// By rank rather than as they came: the service may sort by whatever the
	// owner last looked at the list by.
	slices.SortStableFunc(lines, func(a, b line) int { return a.Rank - b.Rank })

	out := make([]Entry, 0, len(lines))
	for _, one := range lines {
		switch {
		case one.Type == "movie" && one.Movie != nil:
			name := one.Movie.Title
			if one.Movie.Year > 0 {
				name += fmt.Sprintf(" (%d)", one.Movie.Year)
			}
			out = append(out, Entry{ID: number(one.Movie.IDs.TMDB), Name: name})
		case one.Type == "show" && one.Show != nil:
			out = append(out, Entry{Show: true, ID: number(one.Show.IDs.TMDB), Name: one.Show.Title})
		case one.Type == "season" && one.Show != nil && one.Season != nil:
			out = append(out, Entry{Show: true, ID: number(one.Show.IDs.TMDB), Season: &one.Season.Number,
				Name: fmt.Sprintf("%s season %d", one.Show.Title, one.Season.Number)})
		case one.Type == "episode" && one.Show != nil && one.Episode != nil:
			out = append(out, Entry{Show: true, ID: number(one.Show.IDs.TMDB), Season: &one.Episode.Season, Episode: &one.Episode.Number,
				Name: fmt.Sprintf("%s S%02dE%02d", one.Show.Title, one.Episode.Season, one.Episode.Number)})
		}
	}
	return strings.TrimSpace(about.Name), out, nil
}

// number is an id as the library writes it, and empty where there is none.
func number(id int64) string {
	if id <= 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}

// get reads one answer and says how many pages there are of it.
func (c *Client) get(ctx context.Context, key, path string, into any) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	at := c.Endpoint
	if at == "" {
		at = endpoint
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at+path, nil)
	if err != nil {
		return 0, fmt.Errorf("trakt: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("trakt-api-version", "2")
	req.Header.Set("trakt-api-key", key)

	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("trakt: %w", err)
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return 0, ErrRefused
	case http.StatusNotFound:
		return 0, ErrNoList
	case http.StatusTooManyRequests:
		return 0, errors.New("Trakt is asking for a pause: try again in a few minutes")
	default:
		return 0, fmt.Errorf("Trakt answered %s", res.Status)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxResponseBytes)).Decode(into); err != nil {
		return 0, fmt.Errorf("Trakt answered with something unexpected: %w", err)
	}
	pages, _ := strconv.Atoi(res.Header.Get("X-Pagination-Page-Count"))
	return pages, nil
}
