package routes

import (
	"go.laravel.com/routing"

	"app/handlers/catalog"
	"app/handlers/spotreadstate"
)

func Catalog(route *routing.Router) {
	route.Get("/", catalog.Index).Name("spots.index")
	route.Get("/spots/{spot}", catalog.Show).Name("spots.show")
	route.Post("/spots/mark-read", spotreadstate.Store).Name("spots.mark-read")
}
