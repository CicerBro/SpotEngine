package profile

import (
	"context"
	"net/http"
	"strings"
	"unicode"

	"go.laravel.com/auth"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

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
	name := strings.TrimSpace(form.DisplayName)
	if name == "" || strings.ContainsFunc(name, unicode.IsControl) {
		return web.Invalid("display_name", "Enter a valid display name.")
	}

	user := models.CurrentUser(r)
	rawEmail := strings.TrimSpace(form.Email)
	email := identity.Normalize(rawEmail)
	if rawEmail != "" && email != user.Email {
		return auth.RequirePassword{}.Handle(r, func(r *web.Request) *web.Response {
			if !identity.ValidEmail(email) {
				return web.Invalid("email", "Enter a valid email address.")
			}
			affected, err := db.TransactionValue(r, func(ctx context.Context) (int64, error) {
				return db.Table("users").
					WhereEq("id", user.ID).
					WhereEq("active", true).
					WhereEq("must_reenroll_two_factor", false).
					Update(ctx, db.Values{
						"display_name": name,
						"time_zone":    form.TimeZone,
						"email":        email,
						"updated_at":   date.Now(ctx),
					})
			})
			if db.IsUniqueViolation(err) {
				return web.Invalid("email", "That email address is already in use.")
			}
			if err != nil {
				return web.Fail(err)
			}
			if affected == 0 {
				return web.Abort(http.StatusForbidden)
			}

			inertia.Flash(r, "status", "Profile updated.")
			return web.RedirectRoute("profile")
		})
	}

	affected, err := db.Table("users").
		WhereEq("id", user.ID).
		WhereEq("active", true).
		WhereEq("must_reenroll_two_factor", false).
		Update(r, db.Values{"display_name": name, "time_zone": form.TimeZone, "updated_at": date.Now(r)})
	if err != nil {
		return web.Fail(err)
	}
	if affected == 0 {
		return web.Abort(http.StatusForbidden)
	}

	inertia.Flash(r, "status", "Profile updated.")
	return web.RedirectRoute("profile")
}
