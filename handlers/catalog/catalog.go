package catalog

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"app/bbcode"
	"app/models"
	"app/retrieval"
	"app/search"
	"app/services"
	"app/spots"
)

func Index(r *web.Request) *web.Response {
	filters, err := browseFilters(r)
	if err != nil {
		return web.Fail(err)
	}
	watermark := models.CurrentUser(r).ReadWatermark
	criteria := search.Criteria{
		Text: filters.Text, Field: filters.Field, CategoryCode: filters.CategoryCode,
		Subcategories: filters.Subcategories, UnreadOnly: filters.Unread, Watermark: watermark,
		Poster: filters.Poster, Tag: filters.Tag,
	}

	return inertia.Render("Spots/Index", inertia.Props{
		"filters": filters,
		"spots": inertia.Scroll(func(ctx context.Context) (any, error) {
			page, err := search.Cursor(ctx, criteria, r.Page(filters.PerPage))
			if err != nil {
				return nil, err
			}

			return page.WithPath("/").Appends(filters.query()).Map(func(item search.Item) spotRow {
				return makeSpotRow(item, watermark)
			}), nil
		}).MatchOn("data.id"),
		"categories": inertia.Lazy(func(context.Context) ([]sidebarRoot, error) {
			return sidebar(), nil
		}).Once(),
		"unread_count": inertia.Lazy(func(ctx context.Context) (int64, error) {
			return search.Count(ctx, search.Criteria{UnreadOnly: true, Watermark: watermark})
		}),
	})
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

	row := makeSpotRow(item.Item, models.CurrentUser(r).ReadWatermark)
	return inertia.Render("Spots/Show", inertia.Props{
		"spot": spotDetail{
			spotRow: row, Description: bbcode.Parse(item.Description), Website: websiteURL(item.Website),
			ImageURL: row.PreviewURL, PosterKeyID: item.PosterKeyID, Verified: item.Verified,
			SubcategoryLabels: subcategoryLabels(item), EnrichmentState: item.EnrichmentState,
		},
	})
}
