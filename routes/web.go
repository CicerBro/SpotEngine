package routes

import (
	"net/http"

	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"app/handlers/spotdownloads"
	"app/handlers/spotimages"
	"app/support/identity"
)

func Web(route *routing.Router, cfg *config.Config) {
	Accounts(route)
	Profile(route, cfg)
	route.Middleware(auth.Authenticate{}, identity.RequireTwoFactorEnrollment{}).Group(func(route *routing.Router) {
		Catalog(route)
		route.Get("/spots/{spot}/nzb", spotdownloads.Show).Name("spots.nzb")
		route.Get("/spots/{spot}/image", spotimages.Show).Name("spots.image")
		Admin(route)
	})

	route.Fallback(func(*web.Request) *web.Response {
		return web.Abort(http.StatusNotFound)
	})
}
