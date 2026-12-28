package listeners

import (
	"context"

	"go.laravel.com/auth"
	"go.laravel.com/date"
	"go.laravel.com/db"

	"app/models"
)

func RecordLastLogin(ctx context.Context, e auth.LoggedIn[models.User]) error {
	now := date.Now(ctx).UTC()
	_, err := db.Table("users").WhereEq("id", e.User.ID).
		WhereRaw("(last_login_at IS NULL OR last_login_at < ?)", now).
		Update(ctx, db.Values{"last_login_at": now})
	return err
}
