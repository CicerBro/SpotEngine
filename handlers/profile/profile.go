package profile

import (
	"errors"
	"net/http"

	"go.laravel.com/auth"
	"go.laravel.com/inertia"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
	"app/support/identity"
)

type details struct {
	DisplayName string                        `json:"display_name"`
	Email       string                        `json:"email"`
	TimeZone    validation.Sometimes[*string] `json:"time_zone"`
}

func (f *details) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.DisplayName, rule.Required, rule.Max(257)),
		rule.Field(&f.Email, rule.Max(255)),
		rule.Field(&f.TimeZone, rule.Max(255), rule.Timezone),
	)
}

func Edit(r *web.Request) *web.Response {
	if err := auth.Authorize(r, models.ManageProfile); err != nil {
		return web.Fail(err)
	}
	user := models.CurrentUser(r)

	return inertia.Render("profile/Edit", inertia.Props{
		"username":         user.Username,
		"displayName":      user.DisplayName,
		"email":            user.Email,
		"twoFactorEnabled": auth.HasTwoFactor(user),
	})
}

func Update(r *web.Request) *web.Response {
	if err := auth.Authorize(r, models.ManageProfile); err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[details]()
	if err != nil {
		return web.Fail(err)
	}
	user := models.CurrentUser(r)
	changes := actions.ProfileChanges{DisplayName: form.DisplayName, TimeZone: form.TimeZone}
	if email := identity.Normalize(form.Email); email != "" && email != user.Email {
		changes.Email = email
		return auth.RequirePassword{}.Handle(r, func(r *web.Request) *web.Response { return save(r, user.ID, changes) })
	}
	return save(r, user.ID, changes)
}

func save(r *web.Request, userID int64, changes actions.ProfileChanges) *web.Response {
	err := actions.UpdateProfile(r, userID, changes)
	if field, message, ok := actions.InvalidField(err); ok {
		return web.Invalid(field, message)
	}
	if errors.Is(err, actions.ErrInactiveAccount) {
		return web.Abort(http.StatusForbidden)
	}
	if err != nil {
		return web.Fail(err)
	}
	inertia.Flash(r, "status", "Profile updated.")
	return web.RedirectRoute("profile")
}
