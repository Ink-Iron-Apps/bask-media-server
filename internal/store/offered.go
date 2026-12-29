package store

import (
	"context"
	"fmt"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// Offered is which filters lead anywhere in one library.
type Offered struct {
	Tags   map[TagKind]bool
	Roles  map[domain.CreditRole]bool
	Studio bool
}

// FiltersOffered asks whether there is anything behind each filter, without
// listing or counting it: a menu only needs to know which entries to draw,
// and a library of films has twenty thousand names in it.
func (d *DB) FiltersOffered(ctx context.Context, sectionID int64, kind string) (Offered, error) {
	out := Offered{Tags: map[TagKind]bool{}, Roles: map[domain.CreditRole]bool{}}
	if !d.canSee(sectionID) {
		return out, nil
	}
	rated, ceiling := d.onlyRated("i.section_id")
	any := func(from, where string, first ...any) (bool, error) {
		var found bool
		args := append(first, sectionID, kind)
		err := d.sql.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM `+from+` WHERE `+where+` AND i.section_id = ? AND i.kind = ? AND i.extra = ''`+rated+`)`,
			append(args, ceiling...)...).Scan(&found)
		if err != nil {
			return false, fmt.Errorf("look behind the filters: %w", err)
		}
		return found, nil
	}
	var err error
	for _, tag := range TagKinds() {
		// From the words, in this order: a kind nobody has used ends at once.
		if out.Tags[tag], err = any(`tags t CROSS JOIN item_tags it ON it.tag_id = t.id CROSS JOIN items i ON i.id = it.item_id`,
			`t.kind = ?`, string(tag)); err != nil {
			return out, err
		}
	}
	for _, role := range domain.CreditRoles() {
		if out.Roles[role], err = any(`items i CROSS JOIN item_people ip ON ip.item_id = i.id`,
			`ip.role = ?`, string(role)); err != nil {
			return out, err
		}
	}
	out.Studio, err = any(`items i`, `i.studio <> ''`)
	return out, err
}
