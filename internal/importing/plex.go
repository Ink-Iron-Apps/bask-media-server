package importing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// pageSize is how many rows are asked for at once. A Plex server answers a
// thousand in about a second and gets disproportionately slower above that.
const pageSize = 1000

// maxBody bounds one answer, so an address that is not a Plex server cannot
// fill this one's memory.
const maxBody = 64 << 20

// row is any of the things Plex lists. One type because Plex has one: every
// list is Metadata with whichever attributes apply.
type row struct {
	RatingKey        string `json:"ratingKey"`
	ParentKey        string `json:"parentRatingKey"`
	GrandparentKey   string `json:"grandparentRatingKey"`
	Type             string `json:"type"`
	Title            string `json:"title"`
	GrandparentTitle string `json:"grandparentTitle"`
	Summary          string `json:"summary"`
	Index            *int   `json:"index"`
	ParentIndex      *int   `json:"parentIndex"`

	ViewCount    int     `json:"viewCount"`
	ViewOffset   int64   `json:"viewOffset"`
	LastViewedAt int64   `json:"lastViewedAt"`
	Duration     int64   `json:"duration"`
	UserRating   float64 `json:"userRating"`

	ViewedAt  int64 `json:"viewedAt"`
	AccountID int64 `json:"accountID"`

	// What Plex knows about the thing itself, which is only complete when it
	// is asked for by key: a listing names three of a cast and no pictures.
	Year          int    `json:"year"`
	Thumb         string `json:"thumb"`
	Art           string `json:"art"`
	Studio        string `json:"studio"`
	ContentRating string `json:"contentRating"`
	Aired         string `json:"originallyAvailableAt"`
	Genre         []tag  `json:"Genre"`
	Director      []tag  `json:"Director"`
	Writer        []tag  `json:"Writer"`
	Producer      []tag  `json:"Producer"`
	Role          []tag  `json:"Role"`
	Label         []tag  `json:"Label"`
	Guid          guids  `json:"Guid"`

	// Key is the address of a picture, in a list of the ones on offer.
	Key string `json:"key"`

	// Smart is a boolean on a playlist and the string "1" on a collection.
	Smart any `json:"smart"`

	Media []media `json:"Media"`
}

type media struct {
	Part []part `json:"Part"`
}

type part struct {
	File string `json:"file"`
}

// tag is a word or a person. Role is the part an actor played.
type tag struct {
	Tag   string `json:"tag"`
	Role  string `json:"role"`
	Thumb string `json:"thumb"`
}

// guids are the names other catalogues have for a thing.
//
// Its own type because Plex sends two attributes that differ only in case:
// "guid", its own name for it, and "Guid", this list. The decoder here takes
// either for the other, so the one that is not a list is passed over.
type guids []struct {
	ID string `json:"id"`
}

func (g *guids) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || data[0] != '[' {
		return nil
	}
	type list guids
	return json.Unmarshal(data, (*list)(g))
}

func (r row) smart() bool {
	switch fmt.Sprint(r.Smart) {
	case "1", "true":
		return true
	}
	return false
}

type directory struct {
	Key   string `json:"key"`
	Type  string `json:"type"`
	Title string `json:"title"`
}

type answer struct {
	TotalSize *int        `json:"totalSize"`
	Metadata  []row       `json:"Metadata"`
	Directory []directory `json:"Directory"`
}

type client struct {
	base  string
	token string
	http  *http.Client
}

func newPlex(address, token string) (*client, error) {
	base, err := serverAddress(address, "http://192.168.1.10:32400")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("a Plex token is needed")
	}
	return &client{base: base, token: strings.TrimSpace(token), http: newHTTP()}, nil
}

func (c *client) name() string { return "Plex" }

func (c *client) sections(ctx context.Context) ([]directory, error) {
	got, err := c.get(ctx, "/library/sections", nil)
	if err != nil {
		return nil, err
	}
	return got.Directory, nil
}

func (c *client) leaves(ctx context.Context, section directory, page pageFunc) error {
	return c.each(ctx, "/library/sections/"+url.PathEscape(section.Key)+"/all",
		url.Values{"type": {leafType(section.Type)}, "excludeFields": {"summary"}}, page)
}

func (c *client) history(ctx context.Context, page pageFunc) error {
	return c.each(ctx, "/status/sessions/history/all", url.Values{"sort": {"viewedAt:asc"}}, page)
}

func (c *client) playlists(ctx context.Context) ([]row, error) { return c.all(ctx, "/playlists") }

func (c *client) playlistItems(ctx context.Context, key string) ([]row, error) {
	return c.all(ctx, "/playlists/"+url.PathEscape(key)+"/items")
}

func (c *client) collections(ctx context.Context, section directory) ([]row, error) {
	return c.all(ctx, "/library/sections/"+url.PathEscape(section.Key)+"/collections")
}

func (c *client) collectionItems(ctx context.Context, key string) ([]row, error) {
	return c.all(ctx, "/library/collections/"+url.PathEscape(key)+"/children")
}

func (c *client) details(ctx context.Context, keys []string) ([]row, error) {
	got, err := c.get(ctx, "/library/metadata/"+strings.Join(keys, ","), nil)
	if err != nil {
		return nil, err
	}
	return got.Metadata, nil
}

// badgeLabel is what Kometa puts on a thing whose poster it has drawn on.
const badgeLabel = "Overlay"

// cleanPoster is the one Kometa drew onto. Kometa's own is always an upload,
// so the first that is not one is Plex's first choice of the real ones.
func (c *client) cleanPoster(ctx context.Context, r row) string {
	if !slices.ContainsFunc(r.Label, func(t tag) bool { return strings.EqualFold(t.Tag, badgeLabel) }) {
		return ""
	}
	offered, err := c.get(ctx, "/library/metadata/"+url.PathEscape(r.RatingKey)+"/posters", nil)
	if err != nil {
		return ""
	}
	for _, poster := range offered.Metadata {
		if poster.Key != "" && !strings.HasPrefix(poster.RatingKey, "upload:") {
			return poster.Key
		}
	}
	return ""
}

func (c *client) get(ctx context.Context, path string, query url.Values) (*answer, error) {
	target := c.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	res, err := c.do(ctx, target, "application/json")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Plex answered %s with %d", path, res.StatusCode)
	}
	var body struct {
		MediaContainer *answer `json:"MediaContainer"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxBody)).Decode(&body); err != nil || body.MediaContainer == nil {
		return nil, fmt.Errorf("that address did not answer %s like a Plex server", path)
	}
	return body.MediaContainer, nil
}

func (c *client) do(ctx context.Context, target, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	// In a header and never in the address, which ends up in logs and errors.
	req.Header.Set("X-Plex-Token", c.token)
	req.Header.Set("Accept", accept)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ask Plex: %w", err)
	}
	if res.StatusCode == http.StatusUnauthorized {
		res.Body.Close()
		return nil, errors.New("Plex did not accept that token")
	}
	return res, nil
}

// picture is the address of an image as a JPEG that fills this box.
//
// Always converted, even for one already the right size. Plex keeps WebP
// files and calls them JPEG, and this server cannot read one. It also means a
// photograph of an actor, which Plex keeps on its own website, is asked of the
// household's server like everything else.
func (c *client) picture(from string, width, height int) string {
	return c.base + "/photo/:/transcode?" + url.Values{
		"url": {from}, "width": {strconv.Itoa(width)}, "height": {strconv.Itoa(height)},
		"minSize": {"1"}, "upscale": {"0"}, "format": {"jpeg"},
	}.Encode()
}

// each walks a list a page at a time.
func (c *client) each(ctx context.Context, path string, query url.Values, page pageFunc) error {
	paged := url.Values{}
	for key, values := range query {
		paged[key] = values
	}
	paged.Set("X-Plex-Container-Size", strconv.Itoa(pageSize))
	for start := 0; ; {
		paged.Set("X-Plex-Container-Start", strconv.Itoa(start))
		got, err := c.get(ctx, path, paged)
		if err != nil {
			return err
		}
		start += len(got.Metadata)
		total := start
		if got.TotalSize != nil {
			total = *got.TotalSize
		}
		if err := page(got.Metadata, start, total); err != nil {
			return err
		}
		if len(got.Metadata) == 0 || start >= total {
			return nil
		}
	}
}

// all is a whole list at once, for the ones that are short.
func (c *client) all(ctx context.Context, path string) ([]row, error) {
	var out []row
	err := c.each(ctx, path, nil, func(rows []row, _, _ int) error {
		out = append(out, rows...)
		return nil
	})
	return out, err
}
