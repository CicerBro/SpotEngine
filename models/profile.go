package models

import (
	"context"

	"go.laravel.com/auth"
)

func ManageProfile(_ context.Context, user *User) error {
	return auth.Allow(user.Active && !user.MustReenrollTwoFactor)
}
