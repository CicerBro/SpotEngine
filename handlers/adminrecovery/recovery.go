package adminrecovery

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"go.laravel.com/auth"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
)

type targetUser struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

type recoveryForm struct {
	Verified bool   `json:"verified"`
	Reason   string `json:"reason"`
}

func (f *recoveryForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Reason, rule.Required, rule.Max(500)))
}

func Create(r *web.Request) *web.Response {
	id, err := authorizedTarget(r)
	if err != nil {
		return web.Fail(err)
	}
	target, err := db.SelectOne[targetUser](r, `
		SELECT id, username, display_name FROM users WHERE id = ? AND active AND password IS NOT NULL AND password <> ''`, id)
	if err != nil {
		return web.Fail(err)
	}
	return inertia.Render("admin/recovery", inertia.Props{"user": target})
}

func Store(r *web.Request) *web.Response {
	id, err := authorizedTarget(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[recoveryForm]()
	if err != nil {
		return web.Fail(err)
	}
	if !form.Verified {
		return web.Invalid("verified", "Confirm that you independently verified the account owner’s identity.")
	}
	actor := models.CurrentUser(r).ID
	err = actions.ResetTwoFactor(r, actions.TwoFactorReset{
		TargetID: id,
		ActorID:  &actor,
		Reason:   strings.TrimSpace(form.Reason),
	})
	if err != nil {
		switch {
		case errors.Is(err, actions.ErrRecoveryActorNotAdmin):
			return web.Abort(http.StatusForbidden)
		case errors.Is(err, actions.ErrInactiveAccount), errors.Is(err, actions.ErrPasswordSetupRequired):
			return web.Abort(http.StatusNotFound)
		case errors.Is(err, actions.ErrInvalidRecovery):
			return web.Invalid("reason", "Enter a reason for resetting two-factor authentication.")
		default:
			return web.Fail(err)
		}
	}
	inertia.Flash(r, "admin_notice", "Two-factor authentication reset. The user must enroll again at their next login.")
	return web.RedirectRoute("admin.users")
}

func authorizedTarget(r *web.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
	if err != nil || id < 1 {
		return 0, &web.Error{Status: http.StatusNotFound}
	}
	return id, auth.Authorize(r, models.AdminRecoverTwoFactor(id))
}
