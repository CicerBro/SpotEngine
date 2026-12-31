package feature_test

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/mailtest"
	"go.laravel.com/model"

	"app/actions"
	"app/models"
	"app/tests"
)

func TestDisabledPasswordResetsBlockRequestsAndExistingLinks(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"PASSWORD_RESETS_ENABLED": "false"}))
	emails := mailtest.New(client)
	user := identityUser(t, client, "owner", "existing password")

	client.Get("/login").AssertInertia("auth/Login").AssertProp("passwordResetsEnabled", false)
	client.Get("/forgot-password").AssertNotFound()
	client.Post("/forgot-password", url.Values{"email": {user.Email}}).AssertNotFound()
	client.Get("/reset-password/old-token?email="+url.QueryEscape(user.Email)).AssertNotFound().
		AssertHeader("Referrer-Policy", "no-referrer")
	client.Post("/reset-password", nil).AssertNotFound()
	if len(emails.Queued[auth.ResetPasswordEmail]()) != 0 {
		t.Fatal("disabled password resets queued an email")
	}

	client.Post("/login", url.Values{"identity": {user.Email}, "password": {"existing password"}}).
		AssertRedirectToRoute("spots.index")
}

func TestDisabledPasswordResetsDiscardPendingMailtrapDelivery(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"PASSWORD_RESETS_ENABLED": "false",
		"MAIL_MAILER":             "mailtrap",
	}))
	http := httpclienttest.New(client).PreventStrayRequests()
	user := identityUser(t, client, "owner", "")
	if err := mail.Use("mailtrap").To(user).Send(client.Context(), auth.ResetPasswordEmail{
		URL: "https://spotengine.test/reset-password/old-token",
	}); err != nil {
		t.Fatal(err)
	}
	http.AssertNothingSent()
}

func TestImportedAccountSetsItsFirstPasswordByEmail(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	const originalKey = "ImportedCaseSensitiveKey0123456789"
	spotwebFixture(t, client, []spotwebFixtureUser{
		{id: 3001, username: "imported", first: "Imported", last: "Reader", email: "imported@spotengine.test", key: originalKey},
	})
	client.Command("spotweb:import-users").AssertSuccessful()
	user := findCommandAccount(t, client, "imported")
	api := "/api?t=search&apikey=" + url.QueryEscape(originalKey)
	client.Get(api).AssertOK()

	client.Get("/login").AssertInertia("auth/Login").AssertProp("passwordResetsEnabled", true)
	client.Get("/forgot-password").AssertInertia("auth/ForgotPassword")
	const status = "If the email address is on file, a password reset link will be sent."
	client.Post("/forgot-password", url.Values{"email": {"unknown@spotengine.test"}}).
		AssertRedirect("/forgot-password").AssertFlash("status", status)
	if len(emails.Queued[auth.ResetPasswordEmail]()) != 0 {
		t.Fatal("an unknown account received email")
	}

	client.Post("/forgot-password", url.Values{"email": {strings.ToUpper(user.Email)}}).
		AssertRedirect("/forgot-password").AssertFlash("status", status)
	client.Post("/forgot-password", url.Values{"email": {user.Email}}).AssertRedirect("/forgot-password")
	link := queuedResetLink(t, emails, user.Email, 1)

	client.Get(link.RequestURI()).AssertInertia("auth/ResetPassword").
		AssertProp("email", user.Email).
		AssertHeader("Cache-Control", "private, no-store").
		AssertHeader("Referrer-Policy", "no-referrer")
	const password = "a new account password"
	client.Post("/reset-password", passwordResetForm(link, password)).AssertRedirect("/login")
	client.Get("/profile").AssertRedirect("/login")
	client.Refresh(&user)
	if !strings.HasPrefix(user.AuthPassword(), "$argon2id$") || !hash.Check(password, user.AuthPassword()) {
		t.Fatal("first password was not stored as a valid Argon2id hash")
	}
	if user.APIKey != originalKey {
		t.Fatal("first password setup changed the API key")
	}
	client.Get(api).AssertOK()

	client.PostJSON("/reset-password", map[string]string{
		"token":                 strings.TrimPrefix(link.Path, "/reset-password/"),
		"email":                 user.Email,
		"password":              "different test password",
		"password_confirmation": "different test password",
	}).AssertUnprocessable()
	client.Get(link.RequestURI()).AssertInertia("auth/ResetPassword").AssertProp("expired", true).AssertPropMissing("token")
}

func TestPasswordResetInvalidatesOldSessionAndRetainsTwoFactor(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	const oldPassword = "old test password"
	const newPassword = "new test password"
	user := identityUser(t, client, "owner", oldPassword)
	ctx := client.Context()
	credentials, err := auth.GenerateTwoFactorCredentials(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := model.Update(ctx, &user, db.Values{"two_factor": credentials}); err != nil {
		t.Fatal(err)
	}

	signedIn := client.NewBrowser()
	attemptPasswordLogin(signedIn, user, oldPassword).AssertRedirect("/two-factor-challenge")
	signedIn.Post("/two-factor-challenge", url.Values{"code": {credentials.CurrentCode(ctx)}}).AssertRedirect("/")
	signedIn.Get("/profile").AssertOK()

	client.Post("/forgot-password", url.Values{"email": {user.Email}}).AssertRedirect("/forgot-password")
	link := queuedResetLink(t, emails, user.Email, 1)
	client.Post("/reset-password", passwordResetForm(link, newPassword)).AssertRedirect("/login")
	signedIn.Get("/profile").AssertRedirect("/login")

	setup := client.NewBrowser()
	attemptPasswordLogin(setup, user, newPassword).AssertRedirect("/two-factor-challenge")
	setup.Get("/profile").AssertRedirect("/login")
	client.Travel(time.Minute)
	setup.Post("/two-factor-challenge", url.Values{"code": {credentials.CurrentCode(setup.Context())}}).
		AssertRedirect("/profile")
	setup.Get("/profile").AssertOK()
}

func TestPasswordResetLinkExpires(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	user := identityUser(t, client, "expired", "")

	client.Post("/forgot-password", url.Values{"email": {user.Email}}).AssertRedirect("/forgot-password")
	link := queuedResetLink(t, emails, user.Email, 1)
	client.Travel(61 * time.Minute)
	client.Get(link.RequestURI()).AssertInertia("auth/ResetPassword").AssertProp("expired", true)
	client.PostJSON("/reset-password", map[string]string{
		"token":                 strings.TrimPrefix(link.Path, "/reset-password/"),
		"email":                 user.Email,
		"password":              "replacement password",
		"password_confirmation": "replacement password",
	}).AssertUnprocessable()
	client.Refresh(&user)
	if user.Password != nil {
		t.Fatal("an expired link changed the password")
	}
}

func identityUser(t *testing.T, client *laraveltest.Client, name, password string) models.User {
	t.Helper()
	user, err := actions.CreateUser(client.Context(), actions.NewUser{
		Username:    name,
		DisplayName: name,
		Email:       name + "@spotengine.test",
		Password:    password,
	})
	if err != nil {
		t.Fatal(err)
	}
	return user
}

func queuedResetLink(t *testing.T, emails *mailtest.Fake, address string, count int) *url.URL {
	t.Helper()
	queued := emails.Queued[auth.ResetPasswordEmail]()
	if len(queued) != count {
		t.Fatalf("queued %d reset emails, expected %d", len(queued), count)
	}
	last := queued[len(queued)-1]
	if len(last.To) != 1 || last.To[0].Email != address {
		t.Fatal("reset email had an unexpected recipient")
	}
	link, err := url.Parse(last.Mailable.URL)
	if err != nil || link.Host == "" || !strings.HasPrefix(link.Path, "/reset-password/") || link.Query().Get("email") != address {
		t.Fatal("reset email had an invalid link")
	}
	return link
}

func passwordResetForm(link *url.URL, newPassword string) url.Values {
	return url.Values{
		"token":                 {strings.TrimPrefix(link.Path, "/reset-password/")},
		"email":                 {link.Query().Get("email")},
		"password":              {newPassword},
		"password_confirmation": {newPassword},
	}
}
