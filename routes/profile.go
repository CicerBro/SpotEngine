package routes

import (
	"net/http"

	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/middleware"
	"go.laravel.com/routing"
	"go.laravel.com/web"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"app/handlers/passwordlinks"
	"app/handlers/passwordreset"
	"app/handlers/profile"
	"app/handlers/profilekey"
	"app/handlers/profilepassword"
	"app/services"
	"app/support/identity"
)

func Profile(route *routing.Router, _ *config.Config) {
	route.Middleware(passwordResetsEnabled{}, auth.RedirectIfAuthenticated{}).Group(func(route *routing.Router) {
		route.Get("/forgot-password", passwordlinks.Create).Name("password.request")
		route.Post("/forgot-password", passwordlinks.Store).
			Middleware(middleware.ThrottlePerMinute(10).WithBucket("password-link")).Name("password.email")
	})
	route.Middleware(resetLinkPrivacy{}, passwordResetsEnabled{}, auth.RedirectIfAuthenticated{}).
		Get("/reset-password/{token}", passwordreset.Edit).Name("password.reset")
	route.Middleware(privateResponse{}, passwordResetsEnabled{}, auth.RedirectIfAuthenticated{}, middleware.ThrottlePerMinute(10).WithBucket("password-reset")).
		Post("/reset-password", passwordreset.Update).Name("password.update")

	route.Middleware(auth.Authenticate{}, identity.RequireTwoFactorEnrollment{}).Group(func(route *routing.Router) {
		route.Get("/profile", profile.Edit).Name("profile")
		route.Patch("/profile", profile.Update).Name("profile.update")
		route.Middleware(auth.RequirePassword{}).Group(func(route *routing.Router) {
			route.Patch("/profile/password", profilepassword.Update).Name("profile.password.update")
		})

		route.Middleware(privateResponse{}, auth.RequirePassword{}).Group(func(route *routing.Router) {
			route.Get("/profile/api-key", profilekey.Edit).Name("profile.api-key")
			route.Get("/profile/api-key/value", profilekey.Show).Name("profile.api-key.show")
			route.Post("/profile/api-key", profilekey.Update).Name("profile.api-key.update")
		})
	})
}

type passwordResetsEnabled struct{}

func (passwordResetsEnabled) Handle(r *web.Request, next web.Next) *web.Response {
	if !services.From(r).PasswordResetsEnabled {
		return web.Abort(http.StatusNotFound)
	}
	return next(r)
}

type resetLinkPrivacy struct{}

func (resetLinkPrivacy) Handle(r *web.Request, next web.Next) *web.Response {
	trace.SpanFromContext(r).SetAttributes(attribute.String("url.path", "/reset-password/{token}"))
	return privateResponse{}.Handle(r, next)
}

type privateResponse struct{}

func (privateResponse) Handle(r *web.Request, next web.Next) *web.Response {
	return next(r).
		WithHeader("Cache-Control", "private, no-store").
		WithHeader("Referrer-Policy", "no-referrer")
}
