package password

import (
	"go.laravel.com/web"

	"app/actions"
	"app/handlers/provisioning"
)

func Update(r *web.Request) *web.Response {
	password, err := actions.GenerateProvisionedPassword(r, r.PathValue("externalID"))
	if err != nil {
		return provisioning.Failure(err)
	}
	return web.JSON(map[string]string{"password": password})
}
