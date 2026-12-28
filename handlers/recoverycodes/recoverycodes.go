package recoverycodes

import (
	"go.laravel.com/auth"
	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"app/models"
)

func Show(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if !auth.HasTwoFactor(user) {
		return web.RedirectRoute("two-factor.edit")
	}
	inertia.EncryptHistory(r)
	return inertia.Render("settings/TwoFactorRecoveryCodes", inertia.Props{
		"codes": user.TwoFactorCredentials().RecoveryCodes(),
	}).WithHeader("Cache-Control", "no-store")
}

func Store(r *web.Request) *web.Response {
	if !auth.HasTwoFactor(models.CurrentUser(r)) {
		return web.RedirectRoute("two-factor.edit")
	}
	if err := auth.RegenerateRecoveryCodes(r); err != nil {
		return web.Fail(err)
	}
	inertia.ClearHistory(r)
	return web.RedirectRoute("two-factor.recovery-codes")
}
