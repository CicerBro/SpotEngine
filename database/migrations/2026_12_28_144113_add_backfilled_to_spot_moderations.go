package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func addBackfilledToSpotModerations(ctx context.Context) error {
	return schema.Alter(ctx, "spot_moderations", func(table *schema.Blueprint) {
		table.Boolean("backfilled").Default(false)
	})
}
