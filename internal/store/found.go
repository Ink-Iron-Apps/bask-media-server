package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// Collections the server made by itself, from what an outside source says
// belongs together.
//
// They are ordinary collections with a note beside them of where they came
// from. The note outlives the collection: one somebody deleted must not come
// back the next night, and one somebody rearranged is theirs from then on.

// FoundCollection is that note.
type FoundCollection struct {
	Source string
	// CollectionID is zero once the collection has been deleted.
	CollectionID int64
	// Kept means somebody has edited it, so the server leaves it alone.
	Kept bool
}

// FoundCollections lists every collection the server ever made for itself.
func (d *DB) FoundCollections(ctx context.Context) ([]FoundCollection, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT source, collection_id, kept FROM found_collections ORDER BY source`)
	if err != nil {
		return nil, fmt.Errorf("list found collections: %w", err)
	}
	defer rows.Close()
	var out []FoundCollection
	for rows.Next() {
		var one FoundCollection
		var id sql.NullInt64
		if err := rows.Scan(&one.Source, &id, &one.Kept); err != nil {
			return nil, fmt.Errorf("list found collections: %w", err)
		}
		one.CollectionID = id.Int64
		out = append(out, one)
	}
	return out, rows.Err()
}

// NoteFoundCollection records that the server made a collection, and from
// what.
func (d *DB) NoteFoundCollection(ctx context.Context, source string, collectionID int64) error {
	_, err := d.sql.ExecContext(ctx,
		`INSERT INTO found_collections (source, collection_id) VALUES (?, ?)
		 ON CONFLICT(source) DO UPDATE SET collection_id = excluded.collection_id, kept = 0`,
		source, collectionID)
	if err != nil {
		return fmt.Errorf("note found collection: %w", err)
	}
	return nil
}

// ForgetFoundCollection drops the note, so the collection may be made again.
func (d *DB) ForgetFoundCollection(ctx context.Context, source string) error {
	if _, err := d.sql.ExecContext(ctx, `DELETE FROM found_collections WHERE source = ?`, source); err != nil {
		return fmt.Errorf("forget found collection: %w", err)
	}
	return nil
}

// KeepCollection makes a collection the server found somebody's own, because
// they have changed it. Nothing happens to one that was always theirs.
func (d *DB) KeepCollection(ctx context.Context, id int64) error {
	if _, err := d.sql.ExecContext(ctx,
		`UPDATE found_collections SET kept = 1 WHERE collection_id = ?`, id); err != nil {
		return fmt.Errorf("keep collection: %w", err)
	}
	return nil
}

// HandPicked is what is in every collection that is filled by hand or by the
// server, in order, whichever libraries it comes from.
func (d *DB) HandPicked(ctx context.Context) (map[int64][]int64, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT ci.collection_id, ci.item_id FROM collection_items ci
		   JOIN collections c ON c.id = ci.collection_id
		  WHERE c.rules = '' ORDER BY ci.collection_id, ci.position, ci.item_id`)
	if err != nil {
		return nil, fmt.Errorf("read collections: %w", err)
	}
	defer rows.Close()
	out := map[int64][]int64{}
	for rows.Next() {
		var collection, item int64
		if err := rows.Scan(&collection, &item); err != nil {
			return nil, fmt.Errorf("read collections: %w", err)
		}
		out[collection] = append(out[collection], item)
	}
	return out, rows.Err()
}

// Identified is a film or a series a provider has been matched to.
type Identified struct {
	ID         int64
	Kind       domain.Kind
	ProviderID string
	Year       int
	SortTitle  string
}

// IdentifiedTitles lists the films and series whose provider id is known.
func (d *DB) IdentifiedTitles(ctx context.Context) ([]Identified, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT id, kind, provider_id, year, sort_title FROM items
		  WHERE kind IN (?, ?) AND provider_id <> '' ORDER BY id`,
		string(domain.KindMovie), string(domain.KindShow))
	if err != nil {
		return nil, fmt.Errorf("list identified titles: %w", err)
	}
	defer rows.Close()
	var out []Identified
	for rows.Next() {
		var one Identified
		if err := rows.Scan(&one.ID, &one.Kind, &one.ProviderID, &one.Year, &one.SortTitle); err != nil {
			return nil, fmt.Errorf("list identified titles: %w", err)
		}
		out = append(out, one)
	}
	return out, rows.Err()
}
