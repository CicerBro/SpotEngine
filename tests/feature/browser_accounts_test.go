package feature_test

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"app/actions"
	"app/database/factories"
	"app/models"
	"app/tests"
)

func TestBrowserRegistrationIsClosedByDefault(t *testing.T) {
	client := tests.New(t)
	client.Get("/register").AssertNotFound()
	client.Post("/register", nil).AssertNotFound()
	client.AssertDatabaseEmpty("users")
}

func TestBrowserRegistrationNormalizesIdentityAndIssuesCredentials(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"REGISTRATION_OPEN": "true"}))
	client.Get("/register").AssertInertia("auth/Register")

	const password = "A synthetic password"
	form := url.Values{
		"username":              {" New-Member "},
		"display_name":          {"New Member"},
		"email":                 {"New-Member@Example.test"},
		"password":              {password},
		"password_confirmation": {password},
	}
	client.Post("/register", form).AssertRedirectToRoute("spots.index")

	user, err := model.Query[models.User]().WhereEq("username", "new-member").First(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if user.Email != "new-member@example.test" || !user.Active || user.Admin {
		t.Fatal("registration did not assign the expected normalized identity and role")
	}
	if !strings.HasPrefix(user.AuthPassword(), "$argon2id$") || !hash.Check(password, user.AuthPassword()) {
		t.Fatal("registration did not store a valid Argon2id password")
	}
	if !regexp.MustCompile(`^[A-Za-z0-9]{40}$`).MatchString(user.APIKey) {
		t.Fatal("registration did not issue a 40-character alphanumeric API key")
	}

	other := client.NewBrowser().From("/register")
	other.Post("/register", form).AssertInvalid("username")
	form.Set("username", "second-member")
	other.Post("/register", form).AssertInvalid("email")
	client.AssertDatabaseCount("users", 1)
}

func TestBrowserLoginShowsConfiguredMessage(t *testing.T) {
	const message = "Reset your password on your profile page."
	client := tests.New(t, laraveltest.Env(map[string]string{
		"LOGIN_MESSAGE":           message,
		"PASSWORD_RESETS_ENABLED": "false",
	}))
	client.Get("/login").AssertInertia("auth/Login").AssertProp("loginMessage", message)
}

func TestBrowserLoginIgnoresBlankMessage(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"LOGIN_MESSAGE": "   "}))
	client.Get("/login").AssertInertia("auth/Login").AssertProp("loginMessage", "")
}

func TestBrowserLoginAcceptsNormalizedUsernameOrEmail(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User, func(user *models.User) {
		user.Username = "reader"
		user.Email = "reader@example.test"
	})

	for _, identity := range []string{" READER ", " Reader@Example.test "} {
		browser := client.NewBrowser()
		browser.Post("/login", url.Values{
			"identity": {identity}, "password": {"password"}, "remember": {"1"},
		}).AssertRedirectToRoute("spots.index").AssertAuthenticatedAs(&user).AssertCookiePresent("remember_web")
		browser.Post("/logout", nil).AssertRedirectToRoute("login").AssertGuest()
	}
	client.Refresh(&user)
	if user.LastLoginAt == nil {
		t.Fatal("authenticated logins did not update last login")
	}
}

func TestBrowserLoginThrottlesNormalizedIdentitiesPerClient(t *testing.T) {
	client := tests.New(t)
	client.Create(factories.User, func(user *models.User) { user.Username = "reader" })
	for range 5 {
		client.PostJSON("/login", map[string]any{"identity": " Reader ", "password": "wrong"}).AssertInvalid("identity")
	}
	client.PostJSON("/login", map[string]any{"identity": "READER", "password": "password"}).AssertTooManyRequests()
	client.WithIP("192.0.2.2").Post("/login", url.Values{
		"identity": {"reader"}, "password": {"password"},
	}).AssertRedirectToRoute("spots.index")
}

func TestBrowserChallengeKeepsGuestAndExpires(t *testing.T) {
	client := tests.New(t)
	user, credentials := browserTwoFactorUser(t, client)
	login := url.Values{"identity": {user.Email}, "password": {"password"}, "remember": {"1"}}
	client.Post("/login", login).AssertRedirectToRoute("two-factor.challenge").AssertGuest().AssertCookieMissing("remember_web")
	client.Get("/two-factor-challenge").AssertInertia("auth/TwoFactorChallenge").AssertHeader("Cache-Control", "no-store")
	client.Refresh(&user)
	if user.LastLoginAt != nil {
		t.Fatal("an incomplete challenge recorded a login")
	}

	client.Travel(11 * time.Minute)
	client.Post("/two-factor-challenge", url.Values{"code": {credentials.RecoveryCodes()[0]}}).AssertRedirectToRoute("login").AssertGuest()
	client.Post("/login", login).AssertRedirectToRoute("two-factor.challenge").AssertGuest()
	for range 5 {
		client.PostJSON("/two-factor-challenge", map[string]string{"code": "wrong"}).AssertInvalid("code")
	}
	client.PostJSON("/two-factor-challenge", map[string]string{"code": credentials.RecoveryCodes()[0]}).AssertTooManyRequests()
	client.Travel(2 * time.Minute)
	client.Post("/two-factor-challenge", url.Values{"code": {credentials.RecoveryCodes()[0]}}).
		AssertRedirectToRoute("spots.index").AssertAuthenticatedAs(&user).AssertCookiePresent("remember_web")
	client.Refresh(&user)
	if user.LastLoginAt == nil {
		t.Fatal("a completed challenge did not record a login")
	}
	client.Post("/logout", nil).AssertRedirectToRoute("login").AssertGuest()
	client.Post("/login", login).AssertRedirectToRoute("two-factor.challenge")
	client.From("/two-factor-challenge").Post("/two-factor-challenge", url.Values{"code": {credentials.RecoveryCodes()[0]}}).
		AssertInvalid("code").AssertGuest()
}

func TestBrowserTwoFactorSetupRequiresRecentConfirmation(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"SESSION_LIFETIME": "300"})).WithoutRedirects()
	user := client.Create(factories.User)
	client.Post("/login", url.Values{"identity": {user.Email}, "password": {"password"}}).AssertRedirectToRoute("spots.index")
	client.Get("/settings/two-factor").AssertRedirectToRoute("password.confirm")
	client.Post("/confirm-password", url.Values{"password": {"password"}}).AssertRedirectToRoute("two-factor.edit")
	client.Post("/settings/two-factor", nil).AssertRedirectToRoute("two-factor.edit")
	client.Get("/settings/two-factor").AssertInertia("settings/TwoFactor").AssertHeader("Cache-Control", "no-store")
	client.Delete("/settings/two-factor").AssertRedirectToRoute("two-factor.edit")
	client.Get("/settings/two-factor").AssertInertia("settings/TwoFactor").AssertProp("pending", nil)

	setup := client.Post("/settings/two-factor", nil).AssertRedirectToRoute("two-factor.edit")
	complete := client.Post("/settings/two-factor/confirm", url.Values{"code": {setup.TwoFactorCode()}})
	complete.AssertRedirectToRoute("two-factor.recovery-codes")
	client.Refresh(&user)
	if !auth.HasTwoFactor(&user) {
		t.Fatal("a valid setup code did not enable two-factor authentication")
	}
	before := user.TwoFactorCredentials().RecoveryCodes()
	client.Get("/settings/two-factor/recovery-codes").AssertInertia("settings/TwoFactorRecoveryCodes").AssertProp("codes", before)
	client.Post("/settings/two-factor/recovery-codes", nil).AssertRedirectToRoute("two-factor.recovery-codes")
	client.Refresh(&user)
	if user.TwoFactorCredentials().RecoveryCodes()[0] == before[0] {
		t.Fatal("recovery-code regeneration retained a previous code")
	}

	client.Travel(4 * time.Hour)
	client.Delete("/settings/two-factor").AssertRedirectToRoute("password.confirm")
	client.Post("/confirm-password", url.Values{"password": {"password"}}).AssertRedirectToRoute("spots.index")
	client.Delete("/settings/two-factor").AssertRedirectToRoute("two-factor.edit")
	client.Refresh(&user)
	if auth.HasTwoFactor(&user) {
		t.Fatal("disabling two-factor authentication retained the authenticator")
	}
}

func TestBrowserAssistedRecoveryRevokesLoginAndRestrictsAccountUntilReenrollment(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"SESSION_DRIVER": "database"})).WithoutRedirects()
	user, credentials := browserTwoFactorUser(t, client)
	admin := client.Create(factories.User, func(user *models.User) { user.Admin = true })
	login := url.Values{"identity": {user.Email}, "password": {"password"}, "remember": {"1"}}
	client.Post("/login", login).AssertRedirectToRoute("two-factor.challenge")
	oldLogin := client.Post("/two-factor-challenge", url.Values{"code": {credentials.RecoveryCodes()[0]}}).
		AssertRedirectToRoute("spots.index").AssertCookiePresent("remember_web")

	if err := actions.ResetTwoFactor(client.Context(), actions.TwoFactorReset{
		TargetID: user.ID, ActorID: &admin.ID, Reason: "Verified owner lost their authenticator and recovery codes",
	}); err != nil {
		t.Fatal(err)
	}
	client.AssertDatabaseHas("account_security_events", db.Values{
		"target_id": user.ID, "actor_id": admin.ID, "action": "two_factor_reset", "outcome": "succeeded",
	})
	client.AssertDatabaseMissing("sessions", db.Values{"user_id": user.ID})
	client.AssertDatabaseHas("users", db.Values{"id": user.ID, "api_key": user.APIKey, "must_reenroll_two_factor": true, "two_factor": nil})
	client.NewBrowser().WithCookie("remember_web", oldLogin.Cookie("remember_web").Value).
		Get("/").AssertRedirectToRoute("login").AssertGuest()
	client.Get("/").AssertRedirectToRoute("login").AssertGuest()

	client.Post("/login", login).AssertRedirectToRoute("two-factor.edit")
	client.Get("/profile").AssertRedirectToRoute("two-factor.edit")
	client.Post("/profile/api-key", nil).AssertRedirectToRoute("two-factor.edit")
	client.Post("/logout", nil).AssertRedirectToRoute("login").AssertGuest()

	client.Post("/login", login).AssertRedirectToRoute("two-factor.edit")
	client.Get("/settings/two-factor").AssertRedirectToRoute("password.confirm")
	client.Post("/confirm-password", url.Values{"password": {"password"}}).AssertRedirectToRoute("two-factor.edit")
	setup := client.Post("/settings/two-factor", nil).AssertRedirectToRoute("two-factor.edit")
	client.Post("/settings/two-factor/confirm", url.Values{"code": {setup.TwoFactorCode()}}).
		AssertRedirectToRoute("two-factor.recovery-codes")
	client.AssertDatabaseHas("users", db.Values{"id": user.ID, "api_key": user.APIKey, "must_reenroll_two_factor": false})
	client.Get("/profile").AssertOK()
	client.Post("/logout", nil).AssertRedirectToRoute("login")
	client.Post("/login", login).AssertRedirectToRoute("two-factor.challenge")
	client.PostJSON("/two-factor-challenge", map[string]string{"code": credentials.RecoveryCodes()[1]}).AssertInvalid("code").AssertGuest()
}

func browserTwoFactorUser(t *testing.T, client *laraveltest.Client) (models.User, auth.TwoFactorCredentials) {
	t.Helper()
	credentials, err := auth.GenerateTwoFactorCredentials(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	user := client.Create(factories.User, func(user *models.User) {
		user.TwoFactor = new(crypt.NewEncrypted(credentials))
	})
	return user, credentials
}
