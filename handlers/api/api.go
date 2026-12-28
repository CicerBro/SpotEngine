package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"go.laravel.com/config"
	"go.laravel.com/web"

	"app/downloads"
	"app/models"
	"app/newznab"
	"app/search"
	"app/services"
)

func Index(r *web.Request) *web.Response {
	actions := r.URL.Query()["t"]
	if len(actions) != 1 {
		return apiError(http.StatusBadRequest, 202, "No such function")
	}

	action := newznab.Action(actions[0])
	switch action {
	case newznab.Caps:
		return xmlSuccess(newznab.Capabilities(config.From(r).App.URL))
	case "register":
		return apiError(http.StatusBadRequest, 501, "Registration via API is not available")
	case newznab.Search, newznab.TVSearch, newznab.Movie, newznab.Music, newznab.Details, newznab.Get:
	default:
		return apiError(http.StatusBadRequest, 202, "No such function")
	}

	user := models.CurrentUser(r)
	if user == nil {
		return authenticationError(r)
	}

	params, err := r.Query[newznab.Parameters]()
	if err != nil {
		return apiError(http.StatusBadRequest, 201, "Incorrect parameter")
	}
	switch action {
	case newznab.Details:
		return details(r, user, params.ID)
	case newznab.Get:
		return download(r, user, params.ID)
	default:
		return findSpots(r, user, action, params)
	}
}

func findSpots(r *web.Request, user *models.User, action newznab.Action, params newznab.Parameters) *web.Response {
	options, err := params.SearchOptions(action)
	if err != nil {
		return apiError(http.StatusBadRequest, 201, err.Error())
	}
	page, err := search.Offset(r, search.Criteria{
		Text:              options.Text,
		Field:             search.Field(options.Field),
		AdditionalText:    options.AdditionalText,
		TextVariants:      options.TextVariants,
		NewznabRoot:       options.CategoryRoot,
		NewznabCategories: options.Categories,
		IdentifierGroups:  options.IdentifierGroups,
	}, options.Offset, options.Limit)
	if err != nil {
		return web.Fail(err)
	}
	return rss(r, user, page.Items, options.Offset, page.Total)
}

func details(r *web.Request, user *models.User, publicID string) *web.Response {
	spot, err := search.Detail(r, publicID)
	if errors.Is(err, sql.ErrNoRows) {
		return missingSpot()
	}
	if err != nil {
		return web.Fail(err)
	}
	return rss(r, user, []search.Item{spot.Item}, 0, 1)
}

func download(r *web.Request, user *models.User, publicID string) *web.Response {
	encoding := strings.Join(r.Header.Values("Accept-Encoding"), ",")
	delivery, err := services.From(r).Downloads.Download(r, publicID, user.ID, encoding)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return missingSpot()
	case errors.Is(err, downloads.ErrNotAcceptable):
		return apiError(http.StatusNotAcceptable, 900, "No acceptable NZB encoding")
	case errors.Is(err, downloads.ErrUnavailable):
		return apiError(http.StatusServiceUnavailable, 900, "NZB temporarily unavailable")
	case err != nil:
		return web.Fail(err)
	}
	return delivery.Response()
}

func rss(r *web.Request, user *models.User, spots []search.Item, offset int, total int64) *web.Response {
	hits := make([]newznab.Hit, 0, len(spots))
	for _, spot := range spots {
		hits = append(hits, newznab.Hit{
			ID: spot.PublicID, Title: spot.Title, Poster: spot.Poster,
			CategoryCode: spot.CategoryCode, Subcategories: spot.Subcategories,
			PostedAt: spot.PostedAt, Size: spot.Size,
		})
	}
	return xmlSuccess(newznab.RSS(config.From(r).App.URL, user.APIKey, hits, offset, total))
}

func missingSpot() *web.Response {
	return apiError(http.StatusNotFound, 300, "No such item")
}

func RenderError(r *web.Request, err error) *web.Response {
	if !r.Is("api") {
		return nil
	}
	status := web.StatusOf(err)
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return authenticationError(r).WithStatus(status)
	case http.StatusNotFound:
		return missingSpot()
	case http.StatusTooManyRequests:
		return apiError(status, 500, "API rate limit exceeded")
	case http.StatusBadRequest:
		return apiError(status, 201, "Incorrect parameter")
	default:
		if status >= http.StatusInternalServerError {
			return apiError(status, 900, "Internal server error")
		}
		return apiError(status, 900, http.StatusText(status))
	}
}

func apiError(status, code int, description string) *web.Response {
	body, err := newznab.Error(code, description)
	if err != nil {
		return web.Abort(http.StatusInternalServerError)
	}
	return xmlResponse(body, status)
}

func xmlSuccess(body []byte, err error) *web.Response {
	if err != nil {
		return web.Fail(err)
	}
	return xmlResponse(body, http.StatusOK)
}

func xmlResponse(body []byte, status int) *web.Response {
	return &web.Response{
		Status: status,
		Body:   body,
		Header: http.Header{
			"Content-Type":  {"text/xml; charset=utf-8"},
			"Cache-Control": {"no-store"},
		},
	}
}
