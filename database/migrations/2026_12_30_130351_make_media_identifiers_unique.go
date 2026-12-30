package migrations

import (
	"context"

	"go.laravel.com/db"
)

func makeMediaIdentifiersUnique(ctx context.Context) error {
	for _, statement := range []string{
		`CREATE UNIQUE INDEX movies_imdb_unique ON movies (imdb_id)`,
		`CREATE UNIQUE INDEX movies_tmdb_unique ON movies (tmdb_id)`,
		`CREATE UNIQUE INDEX tv_shows_imdb_unique ON tv_shows (imdb_id)`,
		`CREATE UNIQUE INDEX tv_shows_tmdb_unique ON tv_shows (tmdb_id)`,
		`CREATE UNIQUE INDEX tv_shows_tvdb_unique ON tv_shows (tvdb_id)`,
		`CREATE UNIQUE INDEX tv_shows_tvmaze_unique ON tv_shows (tvmaze_id)`,
		`DROP INDEX movies_imdb_idx, movies_tmdb_idx,
			tv_shows_imdb_idx, tv_shows_tmdb_idx, tv_shows_tvdb_idx, tv_shows_tvmaze_idx`,
	} {
		if _, err := db.Exec(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}
