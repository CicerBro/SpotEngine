package access

import (
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/handlers/provisioning"
)

type status struct {
	Active *bool `json:"active"`
}

func (f *status) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Active, rule.Required))
}

func Update(r *web.Request) *web.Response {
	form, err := r.Validate[status]()
	if err != nil {
		return web.Fail(err)
	}
	if err := actions.SetProvisionedAccess(r, r.PathValue("externalID"), *form.Active); err != nil {
		return provisioning.Failure(err)
	}
	return web.NoContent()
}
