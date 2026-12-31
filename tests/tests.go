package tests

import (
	"testing"

	"go.laravel.com/laraveltest"

	"app/bootstrap"
)

func New(t testing.TB, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	with = append([]laraveltest.Option{laraveltest.RefreshDatabase}, with...)
	return laraveltest.New(t, bootstrap.Options(), testOptions(with)...)
}

func testOptions(with []laraveltest.Option) []laraveltest.Option {
	return append([]laraveltest.Option{
		laraveltest.Env(map[string]string{
			"NNTP_HOST":              "",
			"NNTP_FALLBACK_HOST":     "",
			"NNTP_USERNAME":          "",
			"NNTP_PASSWORD":          "",
			"SPOTNET_MODERATOR_KEYS": "none",
			"SPOTNET_VERIFY_LEGACY_POSTER_SIGNATURES": "false",
			"REGISTRATION_OPEN":                       "false",
			"PASSWORD_RESETS_ENABLED":                 "true",
			"PROVISIONING_API_TOKEN":                  "",
			"PROVISIONING_ALLOW_ADMIN_CREDENTIALS":    "false",
			"SPOTWEB_DB_DSN":                          "",
			"MAILTRAP_API_KEY":                        "",
			"MAILTRAP_SANDBOX_ID":                     "",
			"APP_ENV":                                 "testing",
			"APP_DEBUG":                               "true",
			"HASH_DRIVER":                             "argon2id",
			"BROADCAST_CONNECTION":                    "discard",
			"CACHE_STORE":                             "memory",
			"FEATURE_STORE":                           "memory",
			"INERTIA_SSR":                             "false",
			"MAIL_MAILER":                             "log",
			"OTEL_SDK_DISABLED":                       "true",
			"QUEUE_CONNECTION":                        "sync",
			"SEARCH_ENGINE":                           "database",
			"SESSION_DRIVER":                          "memory",
			"SMS_SENDER":                              "log",
			"WORKFLOW_STORE":                          "memory",
		}),
	}, with...)
}
