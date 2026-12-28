package migrations

import (
	"context"

	"go.laravel.com/db"
)

func CreateDownloadFailuresTable(ctx context.Context) error {
	_, err := db.Exec(ctx, `
		CREATE TABLE download_failures (
			day date PRIMARY KEY,
			attempts bigint NOT NULL CHECK (attempts > 0)
		)
	`)
	return err
}
