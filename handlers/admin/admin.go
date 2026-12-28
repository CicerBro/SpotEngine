package admin

import (
	"go.laravel.com/inertia"
	"go.laravel.com/web"
)

func Show(r *web.Request) *web.Response {
	dashboard, err := operations(r)
	if err != nil {
		return web.Fail(err)
	}
	return inertia.Render("admin/dashboard", inertia.Props{"dashboard": dashboard})
}
