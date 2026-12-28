package routes

import (
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"app/handlers/admin"
	"app/handlers/adminapikey"
	"app/handlers/admincleanup"
	"app/handlers/adminmoderation"
	"app/handlers/adminrecovery"
	"app/handlers/adminsettings"
	"app/handlers/adminusers"
	"app/models"
)

func Admin(route *routing.Router) {
	protected := route.Prefix("/admin").Middleware(requireAdmin{})
	protected.Get("/", admin.Show).Name("admin.index")
	protected.Get("/users", adminusers.Index).Name("admin.users")
	protected.Post("/users", adminusers.Store).Name("admin.users.store")
	protected.Post("/users/{user}/api-key", adminapikey.Update).Middleware(privateResponse{}).Name("admin.users.api-key.update")
	protected.Delete("/users/{user}", adminusers.Destroy).Name("admin.users.destroy")
	protected.Get("/moderation", adminmoderation.Index).Name("admin.moderation")
	protected.Get("/cleanup", admincleanup.Show).Name("admin.cleanup")
	protected.Post("/cleanup", admincleanup.Store).Name("admin.cleanup.store")
	protected.Get("/settings", adminsettings.Edit).Name("admin.settings")
	protected.Patch("/settings", adminsettings.Update).Name("admin.settings.update")

	recovery := protected.Middleware(auth.RequirePassword{Within: 15 * time.Minute})
	recovery.Get("/users/{user}/two-factor-recovery", adminrecovery.Create).Name("admin.users.recovery")
	recovery.Post("/users/{user}/two-factor-recovery", adminrecovery.Store).Name("admin.users.recovery.store")
}

type requireAdmin struct{}

func (requireAdmin) Handle(r *web.Request, next web.Next) *web.Response {
	if err := auth.Authorize(r, models.AdminAccess()); err != nil {
		return web.Fail(err)
	}
	return next(r)
}
