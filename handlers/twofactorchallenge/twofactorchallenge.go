package twofactorchallenge

import (
	"errors"

	"go.laravel.com/auth"
	"go.laravel.com/inertia"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/models"
)

type Challenge struct {
	Code string `json:"code"`
}

func (f *Challenge) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Code, rule.Required, rule.Max(64)))
}

func Create(r *web.Request) *web.Response {
	user, err := auth.ChallengedUser[models.User](r)
	if err != nil {
		return web.Fail(err)
	}
	if user == nil {
		return web.RedirectRoute("login")
	}
	return inertia.Render("auth/TwoFactorChallenge").WithHeader("Cache-Control", "no-store")
}

func Store(r *web.Request) *web.Response {
	form, err := r.Validate[Challenge]()
	if err != nil {
		return web.Fail(err)
	}
	if err := auth.CompleteTwoFactorChallenge(r, form.Code); errors.Is(err, auth.ErrUnauthenticated) {
		return web.RedirectRoute("login")
	} else if err != nil {
		return web.Fail(err)
	}
	return auth.RedirectIntendedRoute("spots.index")
}
