package store

import (
	"context"
	"fmt"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// Suggested is a smart collection the library could fill today, offered so
// nobody has to work out which actors they own a shelf of.
type Suggested struct {
	Title string       `json:"title"`
	About string       `json:"about"`
	Held  int          `json:"held"`
	Rules domain.Smart `json:"rules"`
}

const (
	// suggestAtLeast is how many titles make a shelf rather than a
	// coincidence.
	suggestAtLeast = 5
	// suggestEach bounds how many of each sort are offered.
	suggestEach = 12
	// suggestBilled is how far down a cast counts. Somebody in one scene of
	// nine films is not who anybody thinks of as being in them.
	suggestBilled = 5
)

// SuggestedCollections offers what is new, and the actors, directors and
// studios the library holds most of. What already has a collection by that
// name is left out.
func (d *DB) SuggestedCollections(ctx context.Context) ([]Suggested, error) {
	existing, err := d.EveryCollection(ctx)
	if err != nil {
		return nil, err
	}
	taken := map[string]bool{}
	for _, collection := range existing {
		taken[collection.SortTitle] = true
	}

	var out []Suggested
	films := domain.SmartRule{Field: domain.SmartKind, Op: domain.SmartIs, Value: string(domain.KindMovie)}
	for _, one := range []Suggested{
		{Title: "New releases", About: "films that came out in the last year", Rules: domain.Smart{
			Rules: []domain.SmartRule{films, {Field: domain.SmartReleased, Op: domain.SmartWithin, Value: "365"}},
			Sort:  domain.SmartByReleased, Desc: true, Limit: 50,
		}},
		{Title: "Recently added", About: "whatever arrived in the last month", Rules: domain.Smart{
			Rules: []domain.SmartRule{{Field: domain.SmartAdded, Op: domain.SmartWithin, Value: "30"}},
			Sort:  domain.SmartByAdded, Desc: true, Limit: 50,
		}},
	} {
		if taken[SortTitle(one.Title)] {
			continue
		}
		if _, one.Held, err = d.SmartPreview(ctx, one.Rules, Page{Size: 1}); err != nil {
			return nil, err
		}
		if one.Held > 0 {
			out = append(out, one)
		}
	}

	const credited = `SELECT p.name, COUNT(DISTINCT ip.item_id) AS held
		  FROM item_people ip JOIN people p ON p.id = ip.person_id JOIN items i ON i.id = ip.item_id
		 WHERE ip.role = ? AND ip.position < ? AND i.kind IN ('movie', 'show') AND i.extra = ''
		 GROUP BY p.id HAVING held >= ? ORDER BY held DESC, p.name LIMIT ?`
	for _, ask := range []struct {
		about string
		field domain.SmartField
		query string
		args  []any
	}{
		{"actor", domain.SmartActor, credited, []any{string(domain.CreditActor), suggestBilled}},
		{"director", domain.SmartDirector, credited, []any{string(domain.CreditDirector), suggestBilled}},
		{"studio", domain.SmartStudio, `SELECT studio, COUNT(*) AS held FROM items
			 WHERE studio <> '' AND kind IN ('movie', 'show') AND extra = ''
			 GROUP BY studio HAVING held >= ? ORDER BY held DESC, studio LIMIT ?`, nil},
	} {
		names, err := d.suggestedNames(ctx, ask.query, append(ask.args, suggestAtLeast, suggestEach)...)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			if taken[SortTitle(name)] {
				continue
			}
			one := Suggested{Title: name, About: ask.about, Rules: domain.Smart{
				Rules: []domain.SmartRule{{Field: ask.field, Op: domain.SmartIs, Value: name}},
				Sort:  domain.SmartByYear,
			}}
			// Counted by the rule itself, which looks past the top of the
			// bill, so the number offered is the number it will hold.
			if _, one.Held, err = d.SmartPreview(ctx, one.Rules, Page{Size: 1}); err != nil {
				return nil, err
			}
			out = append(out, one)
		}
	}
	return out, nil
}

func (d *DB) suggestedNames(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := d.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("suggest collections: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		var held int
		if err := rows.Scan(&name, &held); err != nil {
			return nil, fmt.Errorf("suggest collections: %w", err)
		}
		out = append(out, name)
	}
	return out, rows.Err()
}
