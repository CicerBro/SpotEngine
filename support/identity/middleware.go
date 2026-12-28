package identity

import (
	"app/models"

	"go.laravel.com/web"
)

type RequireTwoFactorEnrollment struct{}

func (RequireTwoFactorEnrollment) Handle(r *web.Request, next web.Next) *web.Response {
	if user := models.CurrentUser(r); user != nil && user.MustReenrollTwoFactor {
		return web.RedirectRoute("two-factor.edit")
	}
	return next(r)
}
