package profilepassword

import (
	"go.laravel.com/auth"
	"go.laravel.com/hash"
	"go.laravel.com/inertia"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/models"
)

type newPassword struct {
	CurrentPassword string `json:"current_password"`
	Password        string `json:"password"`
}

func (f *newPassword) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.CurrentPassword, rule.Required, rule.Max(1024), auth.CurrentPassword),
		rule.Field(&f.Password, rule.Required, rule.Min(8), rule.Max(1024), hash.Password, rule.Confirmed),
	)
}

func Update(r *web.Request) *web.Response {
	if err := auth.Authorize(r, models.ManageProfile); err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[newPassword]()
	if err != nil {
		return web.Fail(err)
	}
	if err := auth.UpdatePassword(r, form.Password); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "status", "Password updated.")
	return web.RedirectRoute("profile")
}
