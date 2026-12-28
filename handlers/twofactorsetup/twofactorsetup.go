package twofactorsetup

import (
	"encoding/base64"
	"net/http"

	"go.laravel.com/auth"
	"go.laravel.com/inertia"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/models"
)

type Confirmation struct {
	Code string `json:"code"`
}

func (f *Confirmation) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Code, rule.Required, rule.Digits(6)))
}

type pendingSetup struct {
	QRCode string `json:"qr_code"`
	Secret string `json:"secret"`
}

func Edit(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	setup, err := auth.PendingTwoFactorSetup(r)
	if err != nil {
		return web.Fail(err)
	}

	var pending *pendingSetup
	if setup != nil && !auth.HasTwoFactor(user) {
		svg, err := setup.QRCodeSVG()
		if err != nil {
			return web.Fail(err)
		}
		pending = &pendingSetup{
			QRCode: "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg)),
			Secret: setup.Secret(),
		}
	}

	inertia.EncryptHistory(r)
	return inertia.Render("settings/TwoFactor", inertia.Props{
		"enabled":  auth.HasTwoFactor(user),
		"required": user.MustReenrollTwoFactor,
		"pending":  pending,
	}).WithHeader("Cache-Control", "no-store")
}

func Store(r *web.Request) *web.Response {
	if err := auth.EnableTwoFactor(r); err != nil {
		return web.Fail(err)
	}
	return web.RedirectRoute("two-factor.edit")
}

func Update(r *web.Request) *web.Response {
	form, err := r.Validate[Confirmation]()
	if err != nil {
		return web.Fail(err)
	}
	if err := auth.ConfirmTwoFactor(r, form.Code); err != nil {
		return web.Fail(err)
	}
	inertia.ClearHistory(r)
	return web.RedirectRoute("two-factor.recovery-codes")
}

func Destroy(r *web.Request) *web.Response {
	if user := models.CurrentUser(r); user.MustReenrollTwoFactor && auth.HasTwoFactor(user) {
		return web.Abort(http.StatusForbidden)
	}
	if err := auth.DisableTwoFactor(r); err != nil {
		return web.Fail(err)
	}
	inertia.ClearHistory(r)
	return web.RedirectRoute("two-factor.edit")
}
