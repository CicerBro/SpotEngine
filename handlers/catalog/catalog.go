package catalog

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"go.laravel.com/date"
	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"app/bbcode"
	"app/models"
	"app/retrieval"
	"app/search"
	"app/services"
	"app/spots"
	"app/support/weburl"
)

// The page shows a larger number as "9,999+".
const unreadLimit = 10_000

func Index(r *web.Request) *web.Response {
	filters, err := browseFilters(r)
	if err != nil {
		return web.Fail(err)
	}
	unread := unreadBy(r)
	criteria := search.Criteria{
		Text: filters.Text, CategoryCode: filters.CategoryCode,
		Subcategories: filters.Subcategories, Poster: filters.Poster, Tag: filters.Tag,
	}
	if filters.Unread {
		criteria.Unread = &unread
	}

	return inertia.Render("Spots/Index", inertia.Props{
		"filters": filters,
		"spots": inertia.Scroll(func(ctx context.Context) (any, error) {
			page, err := search.Cursor(ctx, criteria, unread, r.Page(filters.PerPage))
			if err != nil {
				return nil, err
			}

			return page.WithPath("/").Appends(filters.query()).Map(func(item search.Item) spotRow {
				return makeSpotRow(item)
			}), nil
		}).MatchOn("data.id"),
		"categories": inertia.Lazy(func(context.Context) ([]sidebarRoot, error) {
			return sidebar(), nil
		}).Once(),
		"unread_count": inertia.Lazy(func(ctx context.Context) (int64, error) {
			return search.Count(ctx, search.Criteria{Unread: &unread}, unreadLimit)
		}),
	})
}

func unreadBy(r *web.Request) search.Unread {
	user := models.CurrentUser(r)
	now := date.Now(r)
	after := now.Add(-spots.ReadWindow)
	if user.ReadWatermark != nil && user.ReadWatermark.After(after) {
		after = *user.ReadWatermark
	}
	return search.Unread{UserID: user.ID, After: after, Now: now}
}

func Show(r *web.Request) *web.Response {
	publicID := r.PathValue("spot")
	item, err := search.Detail(r, publicID)
	if errors.Is(err, sql.ErrNoRows) {
		return web.Abort(http.StatusNotFound)
	}
	if err != nil {
		return web.Fail(err)
	}

	if item.EnrichmentState != string(spots.Enriched) {
		_, enrichErr := services.From(r).Retrieval.EnrichOnDemand(r, publicID)
		if errors.Is(enrichErr, sql.ErrNoRows) {
			return web.Abort(http.StatusNotFound)
		}
		if enrichErr != nil && !errors.Is(enrichErr, retrieval.ErrEnrichmentUnavailable) {
			return web.Fail(enrichErr)
		}
		item, err = search.Detail(r, publicID)
		if err != nil {
			return web.Fail(err)
		}
	}

	var website *string
	if link := weburl.Clean(item.Website); link != "" {
		website = &link
	}
	if r.Method == http.MethodGet && r.Header.Get("Purpose") != "prefetch" && r.Header.Get("Sec-Purpose") != "prefetch" {
		if err := spots.MarkRead(r, models.CurrentUser(r).ID, publicID); err != nil {
			return web.Fail(err)
		}
	}
	row := makeSpotRow(item.Item)
	return inertia.Render("Spots/Show", inertia.Props{
		"spot": spotDetail{
			spotRow: row, Description: bbcode.Parse(item.Description), Website: website,
			ImageURL: row.PreviewURL, PosterKeyID: item.PosterKeyID, Verified: item.Verified,
			SubcategoryLabels: subcategoryLabels(item), EnrichmentState: item.EnrichmentState,
		},
	})
}
