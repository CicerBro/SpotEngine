package passwordlinks

import (
	"errors"
	"net/http"
	"strings"

	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/inertia"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/models"
	"app/support/identity"
)

type resetAddress struct {
	Email string `json:"email"`
}

func (f *resetAddress) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Email, rule.Required, rule.Email, rule.Max(255)))
}

func Create(_ *web.Request) *web.Response {
	return inertia.Render("auth/ForgotPassword")
}

func Store(r *web.Request) *web.Response {
	app := config.From(r).App
	if app.Env != config.Local && app.Env != config.Testing && !strings.EqualFold(r.Root(), strings.TrimSuffix(app.URL, "/")) {
		return web.Abort(http.StatusBadRequest)
	}

	form, err := r.Validate[resetAddress]()
	if err != nil {
		return web.Fail(err)
	}
	if err := auth.SendResetLink[models.User](r, identity.Normalize(form.Email)); err != nil {
		r.Report(errors.New("could not queue password reset email"))
	}

	inertia.Flash(r, "status", "If the email address is on file, a password reset link will be sent.")
	return web.RedirectRoute("password.request")
}
