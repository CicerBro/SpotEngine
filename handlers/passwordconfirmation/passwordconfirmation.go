package passwordconfirmation

import (
	"go.laravel.com/auth"
	"go.laravel.com/inertia"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/models"
)

type Confirmation struct {
	Password string `json:"password"`
}

func (f *Confirmation) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Password, rule.Required, rule.Max(1024)))
}

func Create(*web.Request) *web.Response {
	return inertia.Render("auth/ConfirmPassword").WithHeader("Cache-Control", "no-store")
}

func Store(r *web.Request) *web.Response {
	form, err := r.Validate[Confirmation]()
	if err != nil {
		return web.Fail(err)
	}
	if err := auth.ConfirmPassword(r, form.Password); err != nil {
		return web.Fail(err)
	}
	if user := models.CurrentUser(r); user != nil && user.MustReenrollTwoFactor {
		return auth.RedirectIntendedRoute("two-factor.edit")
	}
	return auth.RedirectIntendedRoute("spots.index")
}
