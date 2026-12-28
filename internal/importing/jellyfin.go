package importing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// jellyfinPage is smaller than Plex's page, because each row carries the
// whole description of its files.
const jellyfinPage = 500

// ticksPerMillisecond is the unit both servers count time in.
const ticksPerMillisecond = 10_000

// jellyfin reads a Jellyfin or an Emby server.
type jellyfin struct {
	base   string
	token  string
	theirs string
	http   *http.Client

	// Found on the first call.
	userID string
	emby   bool
}

// thing is anything either server lists.
type thing struct {
	ID           string `json:"Id"`
	Name         string `json:"Name"`
	Type         string `json:"Type"`
	Path         string `json:"Path"`
	LocationType string `json:"LocationType"`
	SeasonID     string `json:"SeasonId"`
	SeriesID     string `json:"SeriesId"`
	SeriesName   string `json:"SeriesName"`
	AlbumID      string `json:"AlbumId"`
	AlbumArtist  string `json:"AlbumArtist"`
	Index        *int   `json:"IndexNumber"`
	ParentIndex  *int   `json:"ParentIndexNumber"`
	RunTimeTicks int64  `json:"RunTimeTicks"`

	AlbumArtists []named `json:"AlbumArtists"`
	MediaSources []struct {
		Path string `json:"Path"`
	} `json:"MediaSources"`
	UserData struct {
		PlaybackPositionTicks int64  `json:"PlaybackPositionTicks"`
		PlayCount             int    `json:"PlayCount"`
		IsFavorite            bool   `json:"IsFavorite"`
		Played                bool   `json:"Played"`
		LastPlayedDate        string `json:"LastPlayedDate"`
	} `json:"UserData"`

	Overview          string            `json:"Overview"`
	OfficialRating    string            `json:"OfficialRating"`
	PremiereDate      string            `json:"PremiereDate"`
	Genres            []string          `json:"Genres"`
	Studios           []named           `json:"Studios"`
	ProviderIDs       map[string]string `json:"ProviderIds"`
	ImageTags         map[string]string `json:"ImageTags"`
	BackdropImageTags []string          `json:"BackdropImageTags"`
	People            []struct {
		ID              string `json:"Id"`
		Name            string `json:"Name"`
		Role            string `json:"Role"`
		Type            string `json:"Type"`
		PrimaryImageTag string `json:"PrimaryImageTag"`
	} `json:"People"`
}

// named is a studio or an artist. Emby numbers its studios and Jellyfin does
// not, so the id is whatever it is.
type named struct {
	ID   any    `json:"Id"`
	Name string `json:"Name"`
}

func newJellyfin(address, token, theirs string) (*jellyfin, error) {
	base, err := serverAddress(address, "http://192.168.1.10:8096")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("an API key is needed")
	}
	return &jellyfin{base: base, token: strings.TrimSpace(token), theirs: strings.TrimSpace(theirs), http: newHTTP()}, nil
}

func (c *jellyfin) name() string {
	if c.emby {
		return "Emby"
	}
	return "Jellyfin"
}

// sections finds out who is being asked about, and answers with one library
// for each kind of thing. The libraries over there are not needed: a file is
// matched by its path, whichever of them it was in.
func (c *jellyfin) sections(ctx context.Context) ([]directory, error) {
	var info struct {
		ID          string `json:"Id"`
		ProductName string `json:"ProductName"`
	}
	if err := c.get(ctx, "/System/Info/Public", nil, &info); err != nil {
		return nil, err
	}
	if info.ID == "" {
		return nil, errors.New("that address did not answer like a Jellyfin or Emby server")
	}
	// Emby does not say what it is, which is how to tell.
	c.emby = !strings.Contains(info.ProductName, "Jellyfin")

	var users []struct {
		ID     string `json:"Id"`
		Name   string `json:"Name"`
		Policy struct {
			IsAdministrator bool `json:"IsAdministrator"`
		} `json:"Policy"`
	}
	if err := c.get(ctx, "/Users", nil, &users); err != nil {
		return nil, err
	}
	for _, user := range users {
		if c.theirs == "" && user.Policy.IsAdministrator || c.theirs != "" && strings.EqualFold(user.Name, c.theirs) {
			c.userID = user.ID
			break
		}
	}
	switch {
	case c.userID == "" && c.theirs != "":
		return nil, fmt.Errorf("%s has no account called %q", c.name(), c.theirs)
	case c.userID == "":
		return nil, fmt.Errorf("%s did not say who its administrator is: name the account to read", c.name())
	}
	return []directory{
		{Key: "Movie,Video", Type: "movie", Title: "films"},
		{Key: "Episode", Type: "show", Title: "episodes"},
		{Key: "Audio", Type: "artist", Title: "music"},
	}, nil
}

func (c *jellyfin) leaves(ctx context.Context, section directory, page pageFunc) error {
	return c.each(ctx, url.Values{"IncludeItemTypes": {section.Key}, "Fields": {"Path,MediaSources"}}, page)
}

// history is the last time each thing was watched, which is all that either
// server keeps.
func (c *jellyfin) history(ctx context.Context, page pageFunc) error {
	return c.each(ctx, url.Values{
		"IncludeItemTypes": {"Movie,Video,Episode,Audio"}, "Filters": {"IsPlayed"},
		"SortBy": {"DatePlayed"}, "SortOrder": {"Ascending"},
	}, page)
}

func (c *jellyfin) playlists(ctx context.Context) ([]row, error) {
	return c.all(ctx, url.Values{"IncludeItemTypes": {"Playlist"}})
}

func (c *jellyfin) playlistItems(ctx context.Context, key string) ([]row, error) {
	var got struct{ Items []thing }
	err := c.get(ctx, "/Playlists/"+url.PathEscape(key)+"/Items", url.Values{"UserId": {c.userID}}, &got)
	return rowsOf(got.Items), err
}

// collections are shared by every library, so they are given once.
func (c *jellyfin) collections(ctx context.Context, section directory) ([]row, error) {
	if section.Type != "movie" {
		return nil, nil
	}
	return c.all(ctx, url.Values{"IncludeItemTypes": {"BoxSet"}, "Fields": {"Overview"}})
}

func (c *jellyfin) collectionItems(ctx context.Context, key string) ([]row, error) {
	var rows []row
	err := c.pages(ctx, url.Values{"ParentId": {key}}, func(got []row, _, _ int) error {
		rows = append(rows, got...)
		return nil
	})
	return rows, err
}

func (c *jellyfin) details(ctx context.Context, keys []string) ([]row, error) {
	var got struct{ Items []thing }
	err := c.items(ctx, url.Values{
		"Ids":    {strings.Join(keys, ",")},
		"Fields": {"Overview,Genres,Studios,People,ProviderIds,PremiereDate,OfficialRating"},
	}, &got)
	return rowsOf(got.Items), err
}

// cleanPoster has nothing to offer: neither server records that a poster was
// drawn on.
func (c *jellyfin) cleanPoster(context.Context, row) string { return "" }

func (c *jellyfin) picture(from string, width, height int) string {
	return c.base + from + "?" + url.Values{
		"maxWidth": {strconv.Itoa(width)}, "maxHeight": {strconv.Itoa(height)},
		"quality": {"90"}, "format": {"Jpg"},
	}.Encode()
}

func (c *jellyfin) do(ctx context.Context, target, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	// In headers and never in the address. Both, because newer Jellyfin
	// servers can refuse the second and older ones only know that one.
	req.Header.Set("Authorization", `MediaBrowser Client="Bask Media Server", Device="Import", DeviceId="bms-import", Version="1", Token="`+
		url.QueryEscape(c.token)+`"`)
	req.Header.Set("X-Emby-Token", c.token)
	req.Header.Set("Accept", accept)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ask %s: %w", c.name(), err)
	}
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		res.Body.Close()
		return nil, fmt.Errorf("%s did not accept that API key", c.name())
	}
	return res, nil
}

func (c *jellyfin) get(ctx context.Context, path string, query url.Values, into any) error {
	target := c.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	res, err := c.do(ctx, target, "application/json")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s with %d", c.name(), path, res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxBody)).Decode(into); err != nil {
		return fmt.Errorf("that address did not answer %s like a Jellyfin or Emby server", path)
	}
	return nil
}

// items asks for things as the chosen account sees them. Emby only says how
// far somebody is into something under that account's own address.
func (c *jellyfin) items(ctx context.Context, query url.Values, into any) error {
	if c.emby {
		return c.get(ctx, "/Users/"+url.PathEscape(c.userID)+"/Items", query, into)
	}
	query.Set("UserId", c.userID)
	return c.get(ctx, "/Items", query, into)
}

// each walks everything of a kind, wherever it is kept.
func (c *jellyfin) each(ctx context.Context, query url.Values, page pageFunc) error {
	query.Set("Recursive", "true")
	return c.pages(ctx, query, page)
}

func (c *jellyfin) all(ctx context.Context, query url.Values) ([]row, error) {
	var out []row
	err := c.each(ctx, query, func(rows []row, _, _ int) error {
		out = append(out, rows...)
		return nil
	})
	return out, err
}

func (c *jellyfin) pages(ctx context.Context, query url.Values, page pageFunc) error {
	query.Set("Limit", strconv.Itoa(jellyfinPage))
	for start := 0; ; {
		query.Set("StartIndex", strconv.Itoa(start))
		var got struct {
			Items            []thing
			TotalRecordCount int
		}
		if err := c.items(ctx, query, &got); err != nil {
			return err
		}
		start += len(got.Items)
		if err := page(rowsOf(got.Items), start, max(start, got.TotalRecordCount)); err != nil {
			return err
		}
		if len(got.Items) == 0 || start >= got.TotalRecordCount {
			return nil
		}
	}
}

func rowsOf(things []thing) []row {
	rows := make([]row, 0, len(things))
	for _, t := range things {
		if t.LocationType == "Virtual" {
			// An episode that is known about and not owned.
			continue
		}
		rows = append(rows, t.row())
	}
	return rows
}

func (t thing) row() row {
	r := row{
		RatingKey: t.ID, Type: strings.ToLower(t.Type), Title: t.Name, Summary: t.Overview,
		ParentKey: t.SeasonID, GrandparentKey: t.SeriesID, GrandparentTitle: t.SeriesName,
		Index: t.Index, ParentIndex: t.ParentIndex, Duration: t.RunTimeTicks / ticksPerMillisecond,
		ViewOffset: t.UserData.PlaybackPositionTicks / ticksPerMillisecond,
		AccountID:  ownerAccount, LastViewedAt: unixOf(t.UserData.LastPlayedDate),
		ContentRating: t.OfficialRating,
	}
	r.ViewedAt = r.LastViewedAt
	switch t.Type {
	case "Audio":
		r.Type = "track"
		r.ParentKey, r.GrandparentTitle = t.AlbumID, t.AlbumArtist
		if len(t.AlbumArtists) > 0 {
			r.GrandparentKey, _ = t.AlbumArtists[0].ID.(string)
		}
	case "Video":
		r.Type = "movie"
	}
	if t.UserData.Played {
		// They count a play from its start, so the count alone would call
		// something watched that was given up on.
		r.ViewCount = max(1, t.UserData.PlayCount)
	}
	if t.UserData.IsFavorite {
		r.UserRating = favouriteRating
	}

	paths := []string{t.Path}
	for _, source := range t.MediaSources {
		paths = append(paths, source.Path)
	}
	for _, path := range paths {
		if path != "" {
			r.Media = append(r.Media, media{Part: []part{{File: path}}})
		}
	}

	if t.ImageTags["Primary"] != "" {
		r.Thumb = "/Items/" + url.PathEscape(t.ID) + "/Images/Primary"
	}
	if len(t.BackdropImageTags) > 0 {
		r.Art = "/Items/" + url.PathEscape(t.ID) + "/Images/Backdrop/0"
	}
	if at := unixOf(t.PremiereDate); at != 0 {
		r.Aired = time.Unix(at, 0).UTC().Format(time.DateOnly)
	}
	if len(t.Studios) > 0 {
		r.Studio = t.Studios[0].Name
	}
	for _, genre := range t.Genres {
		r.Genre = append(r.Genre, tag{Tag: genre})
	}
	for provider, id := range t.ProviderIDs {
		if strings.EqualFold(provider, "tmdb") && id != "" {
			r.Guid = guids{{ID: "tmdb://" + id}}
		}
	}
	for _, person := range t.People {
		one := tag{Tag: person.Name, Role: person.Role}
		if person.PrimaryImageTag != "" {
			one.Thumb = "/Items/" + url.PathEscape(person.ID) + "/Images/Primary"
		}
		switch person.Type {
		case "Actor", "GuestStar":
			r.Role = append(r.Role, one)
		case "Director":
			r.Director = append(r.Director, one)
		case "Writer":
			r.Writer = append(r.Writer, one)
		case "Producer":
			r.Producer = append(r.Producer, one)
		}
	}
	return r
}

// unixOf reads a date as either server writes one, and is zero for none.
func unixOf(date string) int64 {
	at, err := time.Parse(time.RFC3339, date)
	if err != nil || at.Unix() < 0 && at.Year() < 1800 {
		return 0
	}
	return at.Unix()
}
