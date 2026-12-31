package provisioning

import (
	"errors"
	"net/http"

	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
)

type account struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Active      *bool  `json:"active"`
}

func (f *account) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Username, rule.Required, rule.Max(255)),
		rule.Field(&f.DisplayName, rule.Max(255)),
		rule.Field(&f.Email, rule.Required, rule.Email, rule.Max(255)),
	)
}

func Update(r *web.Request) *web.Response {
	form, err := r.Validate[account]()
	if err != nil {
		return web.Fail(err)
	}
	if form.DisplayName == "" {
		form.DisplayName = form.Username
	}
	user, created, err := actions.ProvisionUser(r, actions.ProvisionedUser{
		ExternalID: r.PathValue("externalID"), Username: form.Username,
		DisplayName: form.DisplayName, Email: form.Email, Active: form.Active,
	})
	if err != nil {
		return Failure(err)
	}
	body := map[string]any{
		"external_id": user.ExternalID, "username": user.Username, "email": user.Email,
		"display_name": user.DisplayName, "active": user.Active,
	}
	if created {
		return web.Created(body)
	}
	return web.JSON(body)
}

func Destroy(r *web.Request) *web.Response {
	if err := actions.DeleteProvisionedUser(r, r.PathValue("externalID")); err != nil {
		return Failure(err)
	}
	return web.NoContent()
}

func Failure(err error) *web.Response {
	switch {
	case errors.Is(err, actions.ErrProvisioningUserNotFound):
		return web.JSON(map[string]string{
			"code":    "provisioning_user_not_found",
			"message": "Provisioning user not found.",
		}).WithStatus(http.StatusNotFound)
	case errors.Is(err, actions.ErrProvisioningAdmin):
		return web.Abort(http.StatusForbidden)
	case errors.Is(err, actions.ErrDuplicateUsername), errors.Is(err, actions.ErrDuplicateEmail),
		errors.Is(err, actions.ErrInactiveAccount), errors.Is(err, actions.ErrEnrollmentRequired):
		return web.JSON(map[string]string{"message": err.Error()}).WithStatus(http.StatusConflict)
	}
	if field, message, ok := actions.InvalidField(err); ok {
		return web.Invalid(field, message)
	}
	return web.Fail(&web.Error{Status: web.StatusOf(err), Err: err})
}
