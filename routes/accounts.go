package routes

import (
	"go.laravel.com/auth"
	"go.laravel.com/middleware"
	"go.laravel.com/routing"

	"app/handlers/passwordconfirmation"
	"app/handlers/recoverycodes"
	"app/handlers/registrations"
	"app/handlers/sessions"
	"app/handlers/twofactorchallenge"
	"app/handlers/twofactorsetup"
	"app/support/identity"
)

func Accounts(route *routing.Router) {
	route.Middleware(auth.RedirectIfAuthenticated{}).Group(func(route *routing.Router) {
		route.Get("/login", sessions.Create).Name("login")
		route.Post("/login", sessions.Store).Name("login.store")
		route.Get("/two-factor-challenge", twofactorchallenge.Create).Name("two-factor.challenge")
		route.Post("/two-factor-challenge", twofactorchallenge.Store).Name("two-factor.challenge.store")
	})

	route.Middleware(registrations.Open{}, auth.RedirectIfAuthenticated{}).Group(func(route *routing.Router) {
		route.Get("/register", registrations.Create).Name("register")
		route.Post("/register", registrations.Store).Name("register.store").
			Middleware(middleware.ThrottlePerMinute(10).WithBucket("registration"))
	})

	route.Middleware(auth.Authenticate{}).Group(func(route *routing.Router) {
		route.Post("/logout", sessions.Destroy).Name("logout")
		route.Get("/confirm-password", passwordconfirmation.Create).Name("password.confirm")
		route.Post("/confirm-password", passwordconfirmation.Store).Name("password.confirm.store").
			Middleware(middleware.ThrottlePerMinute(5).WithBucket("password-confirmation"))

		route.Prefix("/settings/two-factor").Middleware(auth.RequirePassword{}).Group(func(route *routing.Router) {
			route.Get("/", twofactorsetup.Edit).Name("two-factor.edit")
			route.Post("/", twofactorsetup.Store).Name("two-factor.store")
			route.Post("/confirm", twofactorsetup.Update).Name("two-factor.confirm")
			route.Delete("/", twofactorsetup.Destroy).Name("two-factor.destroy")

			route.Get("/recovery-codes", recoverycodes.Show).Name("two-factor.recovery-codes").
				Middleware(identity.RequireTwoFactorEnrollment{})
			route.Post("/recovery-codes", recoverycodes.Store).Name("two-factor.recovery-codes.store").
				Middleware(identity.RequireTwoFactorEnrollment{})
		})
	})
}
