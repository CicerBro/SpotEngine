package routes

import (
	"context"
	"net/http"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

// Release is embedded by the binary build, independently of the runtime environment.
var Release = "development"

func Health(route *routing.Router, _ *config.Config) {
	route.Get("/ready", readiness)
}

func readiness(r *web.Request) *web.Response {
	ctx, cancel := context.WithTimeout(r, 2*time.Second)
	defer cancel()
	var ready bool
	err := db.From(ctx).QueryRowContext(ctx, `
        SELECT current_setting('server_version_num')::int >= 190000
          AND to_regclass('spots') IS NOT NULL AND to_regclass('users') IS NOT NULL
          AND to_regclass('jobs') IS NOT NULL AND to_regclass('retrieval_runs') IS NOT NULL
          AND to_regclass('download_failures') IS NOT NULL
          AND to_regclass('movies') IS NOT NULL AND to_regclass('tv_shows') IS NOT NULL
          AND to_regclass('tv_show_aliases') IS NOT NULL
          AND to_regclass('app_settings') IS NOT NULL AND to_regclass('app_setting_changes') IS NOT NULL`).Scan(&ready)
	status := http.StatusOK
	if err != nil || !ready {
		status = http.StatusServiceUnavailable
	}

	return web.JSON(map[string]any{"ready": status == http.StatusOK, "release": Release}).
		WithStatus(status).WithHeader("Cache-Control", "no-store")
}
