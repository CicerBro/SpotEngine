package spotimages

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	"app/downloads"
	"app/services"

	"go.laravel.com/web"
)

const placeholder = `<svg xmlns="http://www.w3.org/2000/svg" width="200" height="280" viewBox="0 0 200 280"><rect width="200" height="280" fill="#1f2937"/><text x="100" y="140" text-anchor="middle" fill="#d1d5db" font-family="sans-serif" font-size="14">No image available</text></svg>`

func Show(r *web.Request) *web.Response {
	app := services.From(r)
	image, err := app.Downloads.Image(r, r.PathValue("spot"))
	cacheControl := "private, no-store"
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return web.Abort(http.StatusNotFound)
	case errors.Is(err, downloads.ErrUnavailable):
		image = downloads.Image{Data: []byte(placeholder), ContentType: "image/svg+xml"}
	case err != nil:
		return web.Fail(err)
	case app.ImageBrowserCacheTTL > 0:
		cacheControl = fmt.Sprintf("private, max-age=%d, must-revalidate", app.ImageBrowserCacheTTL/time.Second)
	}
	return &web.Response{
		Status: http.StatusOK,
		Header: http.Header{
			"Content-Type":           []string{image.ContentType},
			"Cache-Control":          []string{cacheControl},
			"X-Content-Type-Options": []string{"nosniff"},
		},
		Body: image.Data,
	}
}
