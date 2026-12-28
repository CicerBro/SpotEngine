package routes

import (
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/routing"

	"app/handlers/api"
)

func API(route *routing.Router, _ *config.Config) {
	route.Get("/", api.Index).Name("newznab").
		Middleware(auth.Via(api.UserByAPIKey).Optional(), api.Throttle{})
}
