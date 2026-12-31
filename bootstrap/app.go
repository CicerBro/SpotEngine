package bootstrap

import (
	"errors"
	"net/url"
	"slices"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/postgres"
	"go.laravel.com/hash"
	"go.laravel.com/inertia"
	"go.laravel.com/middleware"
	"go.laravel.com/web"

	"app/commands"
	"app/database/migrations"
	"app/database/schema"
	"app/database/seeders"
	"app/handlers/api"
	"app/jobs"
	"app/listeners"
	"app/mails"
	"app/models"
	"app/resources"
	"app/routes"
	"app/services"
	"app/spotnet"
	"app/support/identity"
	"app/support/security"
)

func Options() laravel.Options {
	var proxies []string
	var signatureError error
	return laravel.Options{
		Configure: func(cfg *config.Config, env *config.Env) {
			proxies = env.List("TRUSTED_PROXIES")
			signatureError = services.CheckSignatureSupport(env, spotnet.LegacyVerificationAvailable())
		},
		Register: func(app *laravel.Registrar) error {
			if signatureError != nil {
				return signatureError
			}
			cfg := app.Config()
			if cfg.Hashing.Driver != hash.Argon2id {
				return errors.New("SpotEngine requires HASH_DRIVER=argon2id")
			}
			if slices.Contains(proxies, "*") {
				return errors.New("TRUSTED_PROXIES must specify the reverse proxy address")
			}
			if cfg.App.Env == config.Production {
				cfg.Session.Secure = config.SecureAlways
				if cfg.App.Debug {
					return errors.New("disable APP_DEBUG in production")
				}
			}
			if err := routes.RegisterProvisioning(app); err != nil {
				return err
			}
			return mails.Register(app, services.PasswordResetsEnabled(app.Env()))
		},
		Routes: laravel.Routes{
			Web:    routes.Web,
			API:    routes.API,
			Bare:   routes.Health,
			Health: "/up",
		},
		Users: []laravel.UserProvider{laravel.Users[models.User](identity.UserProvider{})},
		Middleware: func(m *laravel.Middleware, cfg *config.Config) {
			m.Global.Append(security.ContentSecurityPolicy{})
			m.TrustedProxies = proxies
			m.TrustedHeaders = []string{"X-Forwarded-For", "X-Forwarded-Proto"}
			if cfg.App.Env == config.Production {
				if site, err := url.Parse(cfg.App.URL); err == nil {
					m.Replace(middleware.TrustHosts{Hosts: []string{site.Hostname()}})
				}
			}
			m.Web.Append(auth.Session[models.User]{Username: "identity"})
			m.Web.Append(inertia.Middleware{
				Share:          share,
				EncryptHistory: true,
				ErrorPage:      "errors/status",
			})
		},
		Errors:     web.Errors{Render: api.RenderError},
		LogHandler: redactLogs,
		Views:      resources.Views,
		Drivers:    []db.Driver{postgres.Driver},
		Migrations: migrations.All,
		Schema:     schema.Dumps,
		Seeders:    seeders.All,
		Commands:   commands.All,
		Schedule:   commands.Schedule,
		Listeners:  listeners.All,
		Jobs:       jobs.All,
		Services:   laravel.BuildServices(services.New),
	}
}

func share(r *web.Request) (inertia.Props, error) {
	var user any
	u := models.CurrentUser(r)
	if u != nil {
		user = inertia.Props{
			"id": u.ID, "name": u.DisplayName, "username": u.Username,
			"email": u.Email, "is_admin": u.Admin, "time_zone": u.TimeZone,
		}
	}
	return inertia.Props{
		"name":                  config.From(r).App.Name,
		"status":                r.Session().Get("status"),
		"registrationOpen":      services.From(r).RegistrationOpen,
		"passwordResetsEnabled": services.From(r).PasswordResetsEnabled,
		"auth": inertia.Props{
			"user":                           user,
			"requires_two_factor_enrollment": u != nil && u.MustReenrollTwoFactor,
		},
	}, nil
}
