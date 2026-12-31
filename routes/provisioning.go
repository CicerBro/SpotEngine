package routes

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"net/netip"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"app/handlers/provisioning"
	"app/handlers/provisioning/access"
	"app/handlers/provisioning/apikey"
	"app/handlers/provisioning/password"
	"app/support/identity"
)

func RegisterProvisioning(app *laravel.Registrar) error {
	token := strings.TrimSpace(app.Env().String("PROVISIONING_API_TOKEN"))
	if token == "" {
		return nil
	}
	if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") {
		return errors.New("PROVISIONING_API_TOKEN must contain at least 32 characters without whitespace")
	}

	app.Bare(func(route *routing.Router, _ *config.Config) {
		users := route.JSON().Prefix("/internal/users/{externalID}").
			Where("externalID", identity.ValidExternalID).
			Middleware(privateResponse{}, provisioningAuth{token: token})
		users.Put("/", provisioning.Update)
		users.Patch("/", access.Update)
		users.Delete("/", provisioning.Destroy)
		users.Get("/api-key", apikey.Show)
		users.Post("/api-key", apikey.Update)
		users.Post("/password", password.Update)
	})
	return nil
}

type provisioningAuth struct{ token string }

func (a provisioningAuth) Handle(r *web.Request, next web.Next) *web.Response {
	ip, err := netip.ParseAddr(r.IP())
	if err != nil || !(ip.IsPrivate() || ip.IsLoopback()) {
		return web.Abort(http.StatusNotFound)
	}
	if len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(r.BearerToken()), []byte(a.token)) != 1 {
		return web.JSON(map[string]string{"message": "Unauthorized"}).
			WithStatus(http.StatusUnauthorized).WithHeader("WWW-Authenticate", "Bearer")
	}
	return next(r)
}
