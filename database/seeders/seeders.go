package seeders

import (
	"context"
	"errors"

	laravel "go.laravel.com"
	"go.laravel.com/config"

	"app/actions"
)

var All = []laravel.Seeder{
	{Name: "database", Run: database, WithoutEvents: true},
}

func database(ctx context.Context) error {
	switch config.From(ctx).App.Env {
	case "local", "testing":
	default:
		return errors.New("the development account seeder requires a local or testing environment")
	}

	_, err := actions.CreateUser(ctx, actions.NewUser{
		Username:    "demo",
		DisplayName: "Demo User",
		Email:       "demo@example.test",
		Password:    "demo-password",
	})
	return err
}
