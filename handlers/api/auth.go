package api

import (
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"go.laravel.com/auth"
	"go.laravel.com/db"
	"go.laravel.com/middleware"
	"go.laravel.com/web"

	"app/models"
	"app/services"
)

func UserByAPIKey(r *web.Request) (*models.User, error) {
	key, _ := queryKey(r)
	if key == "" {
		return nil, auth.ErrUserNotFound
	}
	user, err := db.Table("users").Select("id", "api_key").
		WhereEq("api_key", key).WhereEq("active", true).First[models.User](r)
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func queryKey(r *web.Request) (key string, supplied bool) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return "", true
	}

	keys := query["apikey"]
	for name := range query {
		if strings.HasPrefix(name, "apikey[") {
			return "", true
		}
	}
	if len(keys) != 1 {
		return "", len(keys) != 0
	}

	key = keys[0]
	if strings.TrimSpace(key) == "" {
		return "", false
	}
	if !utf8.ValidString(key) || strings.ContainsRune(key, 0) {
		return "", true
	}
	return key, true
}

func authenticationError(r *web.Request) *web.Response {
	_, supplied := queryKey(r)
	if supplied {
		return apiError(http.StatusUnauthorized, 100, "Incorrect API key")
	}
	return apiError(http.StatusUnauthorized, 100, "API key is required")
}

type Throttle struct{}

func (Throttle) Handle(r *web.Request, next web.Next) *web.Response {
	limit := services.From(r).NewznabRateLimit
	return middleware.ThrottlePerMinute(limit).WithBucket("newznab").Handle(r, next)
}
