package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func addTimeZoneToUsers(ctx context.Context) error {
	return schema.Alter(ctx, "users", func(table *schema.Blueprint) {
		table.String("time_zone").Nullable()
	})
}
