package migrations

import (
	"context"

	"go.laravel.com/db"
)

func addTVAndMovieCountIndexesToSpots(ctx context.Context) error {
	for _, statement := range []string{
		`CREATE INDEX spots_tv_count_idx ON spots (category_code) WHERE subcategories @> '["01z01"]'::jsonb`,
		`CREATE INDEX spots_movie_count_idx ON spots (category_code) WHERE subcategories @> '["01z00"]'::jsonb`,
	} {
		if _, err := db.Exec(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}
