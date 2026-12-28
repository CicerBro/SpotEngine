package spotreadstate

import (
	"net/url"

	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"app/models"
	"app/spots"
)

func Store(r *web.Request) *web.Response {
	if _, err := spots.MarkAllRead(r, models.CurrentUser(r).ID); err != nil {
		return web.Fail(err)
	}

	previous := r.URL.Query()
	query := url.Values{}
	for _, name := range []string{"cat", "subcat", "subcat[]", "q", "search_in", "per_page", "poster", "tag"} {
		if values := previous[name]; len(values) > 0 {
			query[name] = values
		}
	}
	inertia.Flash(r, "success", "All spots marked as read.")
	return web.RedirectRoute("spots.index").WithQuery(query)
}
