package profilekey

import (
	"errors"
	"net/http"

	"go.laravel.com/auth"
	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
)

func Edit(r *web.Request) *web.Response {
	if err := auth.Authorize(r, models.ManageProfile); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "reveal_api_key", true)
	return web.RedirectRoute("profile")
}

func Show(r *web.Request) *web.Response {
	if err := auth.Authorize(r, models.ManageProfile); err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]string{"apiKey": models.CurrentUser(r).APIKey})
}

func Update(r *web.Request) *web.Response {
	if err := auth.Authorize(r, models.ManageProfile); err != nil {
		return web.Fail(err)
	}
	if _, err := actions.RotateAPIKey(r, models.CurrentUser(r).ID); err != nil {
		if errors.Is(err, actions.ErrInactiveAccount) || errors.Is(err, actions.ErrEnrollmentRequired) {
			return web.Abort(http.StatusForbidden)
		}
		return web.Fail(err)
	}

	inertia.Flash(r, "status", "API key rotated. Copy the new key to update your clients.")
	return web.RedirectRoute("profile")
}
