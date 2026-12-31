package sessions

import (
	"go.laravel.com/auth"
	"go.laravel.com/inertia"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/models"
	"app/services"
	"app/support/identity"
)

type Login struct {
	Identity string `json:"identity"`
	Password string `json:"password"`
	Remember bool   `json:"remember"`
}

func (f *Login) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Identity, rule.Required, rule.Max(255)),
		rule.Field(&f.Password, rule.Required, rule.Max(1024)),
	)
}

func Create(r *web.Request) *web.Response {
	return inertia.Render("auth/Login", inertia.Props{"loginMessage": services.From(r).LoginMessage})
}

func Store(r *web.Request) *web.Response {
	form, err := r.Validate[Login]()
	if err != nil {
		return web.Fail(err)
	}

	if err := auth.Attempt(r, identity.Normalize(form.Identity), form.Password, form.Remember); err != nil {
		// The framework redirects a pending login to two-factor.challenge.
		return web.Fail(err)
	}
	if user := models.CurrentUser(r); user != nil && user.MustReenrollTwoFactor {
		return web.RedirectRoute("two-factor.edit")
	}
	return auth.RedirectIntendedRoute("spots.index")
}

func Destroy(r *web.Request) *web.Response {
	if err := auth.Logout(r); err != nil {
		return web.Fail(err)
	}
	inertia.ClearHistory(r)
	return web.RedirectRoute("login")
}
