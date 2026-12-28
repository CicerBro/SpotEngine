package passwordreset

import (
	"errors"

	"go.laravel.com/auth"
	"go.laravel.com/hash"
	"go.laravel.com/inertia"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/models"
	"app/support/identity"
)

type newPassword struct {
	Token    string `json:"token"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (f *newPassword) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Token, rule.Required, rule.Max(128)),
		rule.Field(&f.Email, rule.Required, rule.Email, rule.Max(255)),
		rule.Field(&f.Password, rule.Required, rule.Min(8), rule.Max(1024), hash.Password, rule.Confirmed),
	)
}

func Edit(r *web.Request) *web.Response {
	token := r.PathValue("token")
	email := identity.Normalize(r.URL.Query().Get("email"))
	inertia.EncryptHistory(r)

	_, err := auth.ValidateResetToken[models.User](r, email, token)
	if errors.Is(err, auth.ErrInvalidResetToken) {
		return inertia.Render("auth/ResetPassword", inertia.Props{"expired": true})
	}
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("auth/ResetPassword", inertia.Props{
		"token": token,
		"email": email,
	})
}

func Update(r *web.Request) *web.Response {
	form, err := r.Validate[newPassword]()
	if err != nil {
		return resetError(err)
	}
	if _, err := auth.ResetPassword[models.User](r, identity.Normalize(form.Email), form.Token, form.Password); err != nil {
		return resetError(err)
	}

	inertia.Flash(r, "status", "Password reset. You can now sign in.")
	return web.RedirectRoute("login")
}

func resetError(err error) *web.Response {
	var input *web.InputError
	if errors.As(err, &input) {
		input.DontFlash = append(input.DontFlash, "token")
	}

	return web.Fail(err)
}
