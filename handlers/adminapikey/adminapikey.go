package adminapikey

import (
	"errors"
	"net/http"
	"strconv"

	"go.laravel.com/auth"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
)

func Update(r *web.Request) *web.Response {
	id, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
	if err != nil || id < 1 {
		return web.Abort(http.StatusNotFound)
	}
	if err := auth.Authorize(r, models.AdminRotateAPIKey(id)); err != nil {
		return web.Fail(err)
	}
	key, err := actions.RotateAPIKey(r, id)
	if err != nil {
		if errors.Is(err, actions.ErrInactiveAccount) || errors.Is(err, actions.ErrEnrollmentRequired) {
			return web.Abort(http.StatusNotFound)
		}
		return web.Fail(err)
	}
	return web.JSON(map[string]string{"apiKey": key})
}
