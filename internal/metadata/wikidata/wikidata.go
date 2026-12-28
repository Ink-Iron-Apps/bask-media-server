// Package wikidata says which film series and which shared universes a title
// belongs to.
//
// Wikidata and not a list of our own, because a list is out of date the day
// a sequel is announced, and because it needs no key, is free for any use and
// is indexed by the TMDB ids a matched library already holds.
package wikidata

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	endpoint = "https://query.wikidata.org/sparql"

	// userAgent names the program, which the service asks of every client.
	userAgent = "BaskMediaServer/1.0 (+collections)"

	// perQuery is how many titles or groups one question names. A hundred
	// answer in under a second; the service gives up on anything slow.
	perQuery = 150

	maxResponseBytes = 8 << 20
)

// What kind of thing a group has to be. Wikidata files a film under every
// list that ever named it — "list of Pixar films", a critics' hundred best —
// with the same property it uses for a real series, so the kind decides.
var (
	seriesKinds = []string{"Q24856", "Q13593818", "Q56884562"} // film series, trilogy, animated film series
	universe    = "Q196600"                                    // media franchise
	// part marks a stretch of a bigger thing, such as one phase of the
	// Marvel films, which nobody goes looking for by itself.
	part = "Q431289"
)

// Title is a film or a series by its id at TMDB.
type Title struct {
	ID   string
	Show bool
}

// Group is a film series or a universe, with the titles asked about that are
// in it.
type Group struct {
	ID       string
	Name     string
	Universe bool
	Members  []Member
}

// Member is one title of a group. Order is its place in a series, and
// infinite where Wikidata does not say.
type Member struct {
	Title Title
	Order float64
}

// Client asks Wikidata. The zero value is ready to use.
type Client struct {
	HTTP *http.Client
	// Endpoint is swapped in tests.
	Endpoint string
}

// Groups finds every series and universe any of the titles belong to.
func (c *Client) Groups(ctx context.Context, titles []Title) ([]Group, error) {
	var films, shows []string
	for _, title := range titles {
		// They are written into the question, so only a number goes in.
		if _, err := strconv.ParseUint(title.ID, 10, 63); err != nil {
			continue
		}
		if title.Show {
			shows = append(shows, title.ID)
		} else {
			films = append(films, title.ID)
		}
	}

	members := map[string]map[Title]float64{}
	ask := func(ids []string, show bool, property, claim string) error {
		for chunk := range slices.Chunk(ids, perQuery) {
			rows, err := c.query(ctx, fmt.Sprintf(
				`SELECT ?id ?group ?order WHERE { VALUES ?id { "%s" } ?title wdt:%s ?id . %s }`,
				strings.Join(chunk, `" "`), property, claim))
			if err != nil {
				return err
			}
			for _, row := range rows {
				if len(row) != 3 {
					return errors.New("wikidata: an answer of an unexpected shape")
				}
				order, err := strconv.ParseFloat(row[2], 64)
				if err != nil {
					order = math.Inf(1)
				}
				group, title := entity(row[1]), Title{ID: row[0], Show: show}
				if members[group] == nil {
					members[group] = map[Title]float64{}
				}
				if known, ok := members[group][title]; !ok || order < known {
					members[group][title] = order
				}
			}
		}
		return nil
	}
	const (
		inSeries    = `?title p:P179 ?said . ?said ps:P179 ?group . OPTIONAL { ?said pq:P1545 ?order }`
		inFranchise = `?title wdt:P8345 ?group`
	)
	for _, question := range []struct {
		ids      []string
		show     bool
		property string
		claim    string
	}{
		{films, false, "P4947", inSeries},
		{films, false, "P4947", inFranchise},
		{shows, true, "P4983", inFranchise},
	} {
		if err := ask(question.ids, question.show, question.property, question.claim); err != nil {
			return nil, err
		}
	}
	return c.describe(ctx, members)
}

// describe names the groups and drops what is neither a series nor a
// universe.
func (c *Client) describe(ctx context.Context, members map[string]map[Title]float64) ([]Group, error) {
	var ids []string
	for id := range members {
		if len(id) > 1 && id[0] == 'Q' {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)

	var out []Group
	for chunk := range slices.Chunk(ids, perQuery) {
		rows, err := c.query(ctx, fmt.Sprintf(
			`SELECT ?group ?name (GROUP_CONCAT(DISTINCT ?kind; separator=" ") AS ?kinds) WHERE {
			   VALUES ?group { wd:%s }
			   ?group rdfs:label ?name FILTER(LANG(?name) = "en")
			   ?group wdt:P31 ?kind
			 } GROUP BY ?group ?name`, strings.Join(chunk, " wd:")))
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if len(row) != 3 {
				return nil, errors.New("wikidata: an answer of an unexpected shape")
			}
			group := Group{ID: entity(row[0]), Name: strings.TrimSpace(row[1])}
			var series bool
			var partial bool
			for _, kind := range strings.Fields(row[2]) {
				kind = entity(kind)
				series = series || slices.Contains(seriesKinds, kind)
				group.Universe = group.Universe || kind == universe
				partial = partial || kind == part
			}
			// A whole franchise is sometimes marked as a part as well, so
			// that only rules out what is nothing more than a series.
			if group.Name == "" || !group.Universe && (!series || partial) {
				continue
			}
			for title, order := range members[group.ID] {
				group.Members = append(group.Members, Member{Title: title, Order: order})
			}
			out = append(out, group)
		}
	}
	return out, nil
}

func (c *Client) query(ctx context.Context, question string) ([][]string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	at := c.Endpoint
	if at == "" {
		at = endpoint
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, at,
		strings.NewReader(url.Values{"query": {question}}.Encode()))
	if err != nil {
		return nil, fmt.Errorf("wikidata: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "text/csv")
	req.Header.Set("User-Agent", userAgent)

	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("wikidata: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("wikidata answered %s", res.Status)
	}
	rows, err := csv.NewReader(io.LimitReader(res.Body, maxResponseBytes)).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("wikidata: %w", err)
	}
	if len(rows) == 0 {
		return nil, errors.New("wikidata: an empty answer")
	}
	return rows[1:], nil
}

// entity is the id at the end of an entity's address.
func entity(address string) string {
	return address[strings.LastIndexByte(address, '/')+1:]
}
