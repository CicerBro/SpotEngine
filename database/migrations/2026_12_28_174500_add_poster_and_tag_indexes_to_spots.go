package migrations

import (
	"context"

	"go.laravel.com/db"
)

func addPosterAndTagIndexesToSpots(ctx context.Context) error {
	for _, statement := range []string{
		`CREATE INDEX spots_poster_posted_idx ON spots (poster, spot_posted_at DESC, id DESC)`,
		`CREATE INDEX spots_tag_posted_idx ON spots (tag, spot_posted_at DESC, id DESC)`,
	} {
		if _, err := db.Exec(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}
