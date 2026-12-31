package migrations

import (
	"context"

	"go.laravel.com/db"
)

func tuneSpotsAutovacuum(ctx context.Context) error {
	_, err := db.Exec(ctx, `ALTER TABLE spots SET (
		autovacuum_vacuum_scale_factor = 0.02,
		autovacuum_analyze_scale_factor = 0.01
	)`)
	return err
}
