package feature_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"
	"go.laravel.com/webtest"

	"app/models"
	"app/tests"
)

func TestProfileTimeZoneDefaultsToBrowserAndCanBeReset(t *testing.T) {
	client := tests.New(t)
	user := identityUser(t, client, "time-zone", "account password")
	profile := url.Values{"display_name": {user.DisplayName}, "time_zone": {"Europe/Amsterdam"}}
	client.Patch("/profile", profile).AssertRedirect("/login")
	attemptPasswordLogin(client, user, "account password").AssertRedirect("/")
	client.Get("/profile").AssertProp("auth.user.time_zone", nil)

	client.Patch("/profile", profile).AssertRedirect("/profile")
	client.Get("/").AssertProp("auth.user.time_zone", "Europe/Amsterdam")
	client.PatchJSON("/profile", map[string]string{
		"display_name": user.DisplayName, "time_zone": "Invalid/Zone",
	}).AssertUnprocessable().AssertInvalid("time_zone")
	client.Patch("/profile", url.Values{"display_name": {"Updated Name"}}).AssertRedirect("/profile")
	client.Get("/profile").AssertProp("auth.user.time_zone", "Europe/Amsterdam")

	profile.Set("time_zone", "")
	client.Patch("/profile", profile).AssertRedirect("/profile")
	client.Get("/profile").AssertProp("auth.user.time_zone", nil)
}

func TestProfileRequiresRecentConfirmationForSensitiveActions(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"SESSION_LIFETIME": "240"}))
	const oldPassword = "old account password"
	const newPassword = "new account password"
	user := identityUser(t, client, "profile-owner", oldPassword)
	const newEmail = "updated@spotengine.test"

	attemptPasswordLogin(client, user, oldPassword).AssertRedirect("/")
	client.Get("/profile").AssertInertia("profile/Edit").AssertDontSee(user.APIKey)
	client.Patch("/profile", url.Values{"display_name": {"Updated Name"}}).AssertRedirect("/profile")

	jsonClient := client.WithHeader("Accept", "application/json")
	jsonClient.Get("/profile/api-key/value").AssertStatus(http.StatusLocked)
	jsonClient.PatchJSON("/profile", map[string]string{"display_name": "Updated Name", "email": newEmail}).AssertStatus(http.StatusLocked)
	jsonClient.PatchJSON("/profile/email", map[string]string{"email": newEmail}).AssertStatus(http.StatusLocked)
	jsonClient.PatchJSON("/profile/password", map[string]string{"password": newPassword}).AssertStatus(http.StatusLocked)
	jsonClient.PostJSON("/profile/api-key", nil).AssertStatus(http.StatusLocked)
	client.Get("/profile/api-key").AssertRedirect("/confirm-password")

	client.Post("/confirm-password", url.Values{"password": {oldPassword}}).AssertRedirect("/profile/api-key")
	client.Get("/profile/api-key").AssertRedirect("/profile")
	client.Get("/profile").AssertInertia("profile/Edit").AssertDontSee(user.APIKey)
	jsonClient.Get("/profile/api-key/value").AssertOK().
		AssertHeader("Cache-Control", "private, no-store").
		AssertJSONPath("apiKey", user.APIKey)
	existing := identityUser(t, client, "existing", "")
	jsonClient.PatchJSON("/profile", map[string]string{"display_name": "Updated Name", "email": strings.ToUpper(existing.Email)}).AssertUnprocessable()
	jsonClient.PatchJSON("/profile/email", map[string]string{"email": strings.ToUpper(existing.Email)}).AssertUnprocessable()
	client.Patch("/profile", url.Values{
		"display_name": {"Updated Name"}, "email": {strings.ToUpper(newEmail)}, "time_zone": {"UTC"},
	}).AssertRedirect("/profile")
	client.Patch("/profile/password", url.Values{
		"current_password":      {oldPassword},
		"password":              {newPassword},
		"password_confirmation": {newPassword},
	}).AssertRedirect("/profile")

	updated := client.Find[models.User](user.ID)
	if updated.Email != newEmail || updated.DisplayName != "Updated Name" || updated.TimeZone == nil || *updated.TimeZone != "UTC" {
		t.Fatal("profile details did not save")
	}
	if !strings.HasPrefix(updated.AuthPassword(), "$argon2id$") || !hash.Check(newPassword, updated.AuthPassword()) {
		t.Fatal("profile password change did not save a valid Argon2id hash")
	}
	if updated.APIKey != user.APIKey {
		t.Fatal("profile changes rotated the API key")
	}

	client.Post("/confirm-password", url.Values{"password": {newPassword}}).AssertRedirect("/")
	client.Post("/profile/api-key", nil).AssertRedirect("/profile")
	rotated := client.Find[models.User](user.ID).APIKey
	if rotated == user.APIKey || !regexp.MustCompile(`^[a-zA-Z0-9]{40}$`).MatchString(rotated) {
		t.Fatal("API key rotation did not issue a new 40-character key")
	}
	jsonClient.Get("/profile/api-key/value").AssertOK().AssertJSONPath("apiKey", rotated)
	client.Get("/api?t=search&apikey=" + url.QueryEscape(user.APIKey)).AssertStatus(http.StatusUnauthorized)
	client.Get("/api?t=search&apikey=" + url.QueryEscape(rotated)).AssertOK()

	client.Travel(3 * time.Hour)
	jsonClient.Get("/profile/api-key/value").AssertStatus(http.StatusLocked)
}

func attemptPasswordLogin(client *laraveltest.Client, user models.User, password string) *webtest.Response {
	return client.Post("/login", url.Values{
		"identity": {user.Username},
		"password": {password},
	})
}
