package migrations

import (
	"context"

	"go.laravel.com/db"
)

// The build cannot run concurrently: the migration lock keeps a snapshot open
// that PostgreSQL would wait for. Dropping the old indexes last keeps the
// catalog readable until then.
func replaceTextSearchIndexes(ctx context.Context) error {
	for _, statement := range []string{
		`CREATE INDEX spots_title_words_gin ON spots
			USING gin (to_tsvector('simple', translate(title, '.-+/~<', '      ')))`,
		// The planner has no statistics for a new expression until the next analyze.
		`ANALYZE spots`,
		`DROP INDEX spots_title_gin`,
		`DROP INDEX spots_description_gin`,
		`DROP INDEX spots_combined_gin`,
	} {
		if _, err := db.Exec(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}
