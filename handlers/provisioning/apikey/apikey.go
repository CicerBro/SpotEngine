package apikey

import (
	"go.laravel.com/web"

	"app/actions"
	"app/handlers/provisioning"
)

func Show(r *web.Request) *web.Response {
	return keyResponse(r, false)
}

func Update(r *web.Request) *web.Response {
	return keyResponse(r, true)
}

func keyResponse(r *web.Request, rotate bool) *web.Response {
	key, err := actions.ProvisionedAPIKey(r, r.PathValue("externalID"), rotate)
	if err != nil {
		return provisioning.Failure(err)
	}
	return web.JSON(map[string]string{"api_key": key})
}
