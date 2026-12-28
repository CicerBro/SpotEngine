package profileemail

import (
	"context"
	"net/http"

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

type emailAddress struct {
	Email string `json:"email"`
}

func (f *emailAddress) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Email, rule.Required, rule.Email, rule.Max(255)))
}

func Update(r *web.Request) *web.Response {
	if err := auth.Authorize(r, models.ManageProfile); err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[emailAddress]()
	if err != nil {
		return web.Fail(err)
	}

	userID := models.CurrentUser(r).ID
	email := identity.Normalize(form.Email)
	if !identity.ValidEmail(email) {
		return web.Invalid("email", "Enter a valid email address.")
	}
	affected, err := db.TransactionValue(r, func(ctx context.Context) (int64, error) {
		return db.Table("users").
			WhereEq("id", userID).
			WhereEq("active", true).
			WhereEq("must_reenroll_two_factor", false).
			Update(ctx, db.Values{"email": email, "updated_at": date.Now(ctx)})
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

	inertia.Flash(r, "status", "Email address updated.")
	return web.RedirectRoute("profile")
}
