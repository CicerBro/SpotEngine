package spotdownloads

import (
	"net/http"

	"app/models"
	"app/services"

	"go.laravel.com/web"
)

func Show(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusUnauthorized)
	}
	return services.From(r).Downloads.Respond(r, r.PathValue("spot"), user.ID)
}
