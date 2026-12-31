package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func addExternalIDToUsers(ctx context.Context) error {
	return schema.Alter(ctx, "users", func(table *schema.Blueprint) {
		table.String("external_id").Nullable().Unique()
	})
}
