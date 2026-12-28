package spotdownloads

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"app/downloads"
	"app/models"
	"app/services"

	"go.laravel.com/web"
)

func Show(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusUnauthorized)
	}
	delivery, err := services.From(r).Downloads.Download(r, r.PathValue("spot"), user.ID, strings.Join(r.Header.Values("Accept-Encoding"), ","))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return web.Abort(http.StatusNotFound)
	case errors.Is(err, downloads.ErrNotAcceptable):
		return web.Abort(http.StatusNotAcceptable).WithHeader("Vary", "Accept-Encoding")
	case errors.Is(err, downloads.ErrUnavailable):
		return web.Abort(http.StatusServiceUnavailable)
	case err != nil:
		return web.Fail(err)
	default:
		return delivery.Response()
	}
}
