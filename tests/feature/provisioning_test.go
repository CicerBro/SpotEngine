package feature_test

import (
	"net/url"
	"testing"

	"go.laravel.com/auth"
	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mailtest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/tests"
)

const (
	provisioningToken = "synthetic-provisioning-token-0123456789"
	accountPath       = "/internal/users/customer-42"
)

func provisioningClient(t *testing.T) *laraveltest.Client {
	t.Helper()
	return tests.New(t, laraveltest.Env(map[string]string{
		"PROVISIONING_API_TOKEN": provisioningToken,
	})).WithIP("10.2.3.4").WithToken(provisioningToken)
}

func adminProvisioningClient(t *testing.T) *laraveltest.Client {
	t.Helper()
	return tests.New(t, laraveltest.Env(map[string]string{
		"PROVISIONING_API_TOKEN":               provisioningToken,
		"PROVISIONING_ALLOW_ADMIN_CREDENTIALS": "true",
	})).WithIP("10.2.3.4").WithToken(provisioningToken)
}

func accountPayload() map[string]any {
	return map[string]any{"username": "Reader", "email": "Reader@spotengine.test"}
}

func requestsRequiringProvisionedUser(client *laraveltest.Client) []*webtest.Response {
	return []*webtest.Response{
		client.PatchJSON(accountPath, map[string]bool{"active": false}),
		client.GetJSON(accountPath + "/api-key"),
		client.PostJSON(accountPath+"/api-key", nil),
		client.PostJSON(accountPath+"/password", nil),
		client.DeleteJSON(accountPath),
	}
}

func assertProvisioningUserNotFound(response *webtest.Response) {
	response.AssertNotFound().AssertHeader("Cache-Control", "private, no-store").
		AssertExactJSON(map[string]string{
			"code":    "provisioning_user_not_found",
			"message": "Provisioning user not found.",
		})
}

func TestProvisioningDisabledByDefault(t *testing.T) {
	client := tests.New(t).WithIP("127.0.0.1").WithToken(provisioningToken)
	client.PutJSON(accountPath, accountPayload()).AssertNotFound().AssertDontSee("provisioning_user_not_found")
	for _, response := range requestsRequiringProvisionedUser(client) {
		response.AssertNotFound().AssertDontSee("provisioning_user_not_found")
	}
	client.AssertDatabaseEmpty("users")
}

func TestProvisioningRequiresPrivateNetworkAndBearerToken(t *testing.T) {
	client := provisioningClient(t)
	public := client.WithIP("203.0.113.8").WithHeader("X-Forwarded-For", "127.0.0.1")
	public.PutJSON(accountPath, accountPayload()).AssertNotFound().AssertDontSee("provisioning_user_not_found")
	for _, response := range requestsRequiringProvisionedUser(public) {
		response.AssertNotFound().AssertHeader("Cache-Control", "private, no-store").
			AssertDontSee("provisioning_user_not_found")
	}

	invalid := client.WithToken("wrong")
	invalid.PutJSON(accountPath, accountPayload()).AssertUnauthorized().AssertHeader("WWW-Authenticate", "Bearer")
	for _, response := range requestsRequiringProvisionedUser(invalid) {
		response.AssertUnauthorized().AssertHeader("WWW-Authenticate", "Bearer").
			AssertHeader("Cache-Control", "private, no-store").AssertJSONMissingPath("code")
	}
	client.WithHeader("Authorization", "").GetJSON(accountPath + "/api-key?apikey=" + provisioningToken).AssertUnauthorized()
	client.AssertDatabaseEmpty("users")
}

func TestProvisioningLookupFailureDoesNotReportMissingUser(t *testing.T) {
	client := provisioningClient(t)
	client.PutJSON(accountPath, accountPayload()).AssertCreated()
	if _, err := db.Exec(client.Context(), "SET LOCAL search_path TO pg_catalog"); err != nil {
		t.Fatal(err)
	}

	client.GetJSON(accountPath+"/api-key").AssertStatus(500).
		AssertHeader("Cache-Control", "private, no-store").
		AssertJSONMissingPath("code").AssertJSONMissingPath("api_key").
		AssertDontSee("users").AssertDontSee("SQLSTATE")
}

func TestProvisioningCreatesAndSyncsByStableExternalID(t *testing.T) {
	client := provisioningClient(t)
	emails := mailtest.New(client)
	body := accountPayload()
	body["admin"] = true
	body["password"] = "untrusted password"
	body["api_key"] = "untrusted key"
	client.PutJSON(accountPath, body).AssertCreated().AssertHeaderMissing("Set-Cookie").
		AssertHeader("Cache-Control", "private, no-store").
		AssertJSON(map[string]any{"external_id": "customer-42", "username": "reader", "display_name": "Reader", "email": "reader@spotengine.test", "active": true}).
		AssertJSONCount("", 5)
	user := findCommandAccount(t, client, "reader")
	if user.Admin || user.Password != nil || len(user.APIKey) != 40 {
		t.Fatal("account creation accepted client credentials or admin access")
	}
	client.PutJSON(accountPath, body).AssertOK()
	body = map[string]any{"username": "Renamed", "email": "new@spotengine.test", "display_name": "New name"}
	client.PutJSON(accountPath, body).AssertOK().AssertJSONPath("username", "renamed")
	client.AssertDatabaseCount("users", 1)
	client.AssertDatabaseHas("users", db.Values{"id": user.ID, "api_key": user.APIKey, "username": "renamed", "email": "new@spotengine.test", "display_name": "New name"})
	client.AssertDatabaseCount("account_security_events", 2)
	emails.AssertNothingSent()
	client.DeleteJSON(accountPath).AssertNoContent()
	assertProvisioningUserNotFound(client.DeleteJSON(accountPath))
	assertProvisioningUserNotFound(client.GetJSON(accountPath + "/api-key"))
	client.AssertDatabaseEmpty("users")
}

func TestProvisioningRejectsConflictsAndUnmanagedAccounts(t *testing.T) {
	client := provisioningClient(t)
	user := identityUser(t, client, "reader", "local password")
	client.PutJSON(accountPath, accountPayload()).AssertStatus(409)
	for _, response := range requestsRequiringProvisionedUser(client) {
		assertProvisioningUserNotFound(response)
	}
	client.PutJSON(accountPath, map[string]string{"email": "invalid", "username": "hello"}).AssertInvalid("email")
	client.PutJSON(accountPath, map[string]string{"email": "person@spotengine.test", "username": "bad name"}).AssertInvalid("username")
	client.PatchJSON(accountPath, map[string]any{}).AssertInvalid("active")
	client.PatchJSON(accountPath, map[string]any{"active": nil}).AssertInvalid("active")
	client.AssertDatabaseHas("users", db.Values{"id": user.ID, "active": true, "api_key": user.APIKey, "external_id": nil})

	body := map[string]any{"username": "second", "email": "second@spotengine.test"}
	client.PutJSON(accountPath, body).AssertCreated()
	body["email"] = user.Email
	client.PutJSON(accountPath, body).AssertStatus(409)
	client.PutJSON(accountPath, accountPayload()).AssertStatus(409)
	client.AssertDatabaseHas("users", db.Values{"external_id": "customer-42", "username": "second", "email": "second@spotengine.test"})
}

func TestProvisioningCannotManagePromotedAccounts(t *testing.T) {
	client := provisioningClient(t)
	client.PutJSON(accountPath, accountPayload()).AssertCreated()
	user := findCommandAccount(t, client, "reader")
	if err := model.Update(client.Context(), &user, db.Values{"admin": true}); err != nil {
		t.Fatal(err)
	}
	client.PutJSON(accountPath, accountPayload()).AssertForbidden()
	client.PatchJSON(accountPath, map[string]bool{"active": false}).AssertForbidden()
	client.GetJSON(accountPath + "/api-key").AssertForbidden()
	client.PostJSON(accountPath+"/api-key", nil).AssertForbidden()
	client.PostJSON(accountPath+"/password", nil).AssertForbidden()
	client.DeleteJSON(accountPath).AssertForbidden()
	client.AssertDatabaseHas("users", db.Values{"id": user.ID, "admin": true, "active": true, "api_key": user.APIKey})
}

func TestProvisioningAdministratorLinkRequiresConfirmation(t *testing.T) {
	client := adminProvisioningClient(t)
	user := identityUser(t, client, "reader", "local password")
	enrolledCommandAccount(t, client, &user, user.AuthPassword())
	client.Command("spot:admin:promote reader", laraveltest.Answer(
		`Promote "reader" ("reader@spotengine.test") to administrator?`, "yes",
	)).AssertSuccessful()

	const command = "spot:user:link reader customer-42"
	const prompt = `Allow provisioning ID "customer-42" to read and rotate the API key and reset the password for administrator "reader" ("reader@spotengine.test")?`
	client.Command(command + " --no-interaction").AssertSuccessful()
	client.Command(command, laraveltest.Answer(prompt, "no")).AssertSuccessful()
	client.PutJSON(accountPath, accountPayload()).AssertStatus(409)
	for _, response := range requestsRequiringProvisionedUser(client) {
		assertProvisioningUserNotFound(response)
	}
	client.AssertDatabaseCount("account_security_events", 1)

	client.Command(command, laraveltest.Answer(prompt, "yes")).AssertSuccessful().
		AssertOutputMissing(user.APIKey).AssertErrorOutputMissing(user.APIKey)
	client.Command("spot:user:link reader different").AssertFailed().AssertErrorOutputContains("already has an external ID")
	assertProvisioningUserNotFound(client.GetJSON("/internal/users/Customer-42/api-key"))
	client.GetJSON(accountPath + "/api-key").AssertOK().AssertExactJSON(map[string]string{"api_key": user.APIKey})
	client.AssertDatabaseCount("users", 1)
	client.AssertDatabaseHas("users", db.Values{
		"id": user.ID, "external_id": "customer-42", "admin": true, "active": true,
		"username": user.Username, "email": user.Email, "display_name": user.DisplayName,
		"password": user.AuthPassword(), "api_key": user.APIKey,
	})
	client.Refresh(&user)
	if !auth.HasTwoFactor(&user) {
		t.Fatal("administrator link cleared two-factor authentication")
	}
	client.AssertDatabaseHas("account_security_events", db.Values{"target_id": user.ID, "action": "admin_promoted"})
	client.AssertDatabaseHas("account_security_events", db.Values{"target_id": user.ID, "action": "account_linked", "outcome": "succeeded"})
}

func TestProvisioningAdministratorCredentialsOnly(t *testing.T) {
	client := adminProvisioningClient(t)
	ctx := client.Context()
	const original = "local password"
	user := identityUser(t, client, "owner", original)
	credentials, err := auth.GenerateTwoFactorCredentials(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := model.Update(ctx, &user, db.Values{"admin": true, "external_id": "customer-42", "two_factor": credentials}); err != nil {
		t.Fatal(err)
	}
	browser := client.NewBrowser()
	attemptPasswordLogin(browser, user, original).AssertRedirect("/two-factor-challenge")
	browser.Post("/two-factor-challenge", url.Values{"code": {credentials.CurrentCode(ctx)}}).AssertRedirect("/")

	body := accountPayload()
	body["admin"], body["active"] = false, false
	client.PutJSON(accountPath, body).AssertForbidden()
	client.PatchJSON(accountPath, map[string]bool{"active": false}).AssertForbidden()
	client.DeleteJSON(accountPath).AssertForbidden()
	client.WithIP("203.0.113.8").GetJSON(accountPath + "/api-key").AssertNotFound().AssertDontSee("provisioning_user_not_found")
	client.WithToken("wrong").PostJSON(accountPath+"/api-key", nil).AssertUnauthorized()
	client.WithHeader("Authorization", "").PostJSON(accountPath+"/password", nil).AssertUnauthorized()
	client.AssertDatabaseEmpty("account_security_events")

	client.GetJSON(accountPath+"/api-key").AssertOK().AssertHeader("Cache-Control", "private, no-store").
		AssertExactJSON(map[string]string{"api_key": user.APIKey})
	key := client.PostJSON(accountPath+"/api-key", nil).AssertOK().AssertJSONCount("", 1).
		AssertHeader("Cache-Control", "private, no-store").JSON[map[string]string]()["api_key"]
	if len(key) != 40 || key == user.APIKey {
		t.Fatal("administrator key was not rotated")
	}
	browser.Get("/profile").AssertOK()
	password := client.PostJSON(accountPath+"/password", nil).AssertOK().AssertJSONCount("", 1).
		AssertHeader("Cache-Control", "private, no-store").JSON[map[string]string]()["password"]
	browser.Get("/profile").AssertRedirect("/login")
	client.Refresh(&user)
	if user.APIKey != key || len(password) < 20 || !hash.Check(password, user.AuthPassword()) || hash.Check(original, user.AuthPassword()) {
		t.Fatal("administrator credentials were not replaced")
	}
	attemptPasswordLogin(client.NewBrowser(), user, password).AssertRedirect("/two-factor-challenge")
	client.AssertDatabaseHas("users", db.Values{
		"id": user.ID, "admin": true, "active": true, "external_id": "customer-42",
		"username": "owner", "display_name": "owner", "email": "owner@spotengine.test",
	})
	client.AssertDatabaseCount("account_security_events", 3)
	for _, action := range []string{"api_key_read", "api_key_rotated", "password_generated"} {
		client.AssertDatabaseHas("account_security_events", db.Values{
			"target_id": user.ID, "operator": "provisioning", "action": action,
			"reason": "Provisioning API", "outcome": "succeeded",
		})
	}
}

func TestProvisioningAdminOptInPreservesMemberAccessAndCredentialRestrictions(t *testing.T) {
	client := adminProvisioningClient(t)
	body := accountPayload()
	body["admin"] = true
	client.PutJSON(accountPath, body).AssertCreated()
	user := findCommandAccount(t, client, "reader")
	if user.Admin {
		t.Fatal("provisioning created an administrator")
	}
	client.PatchJSON(accountPath, map[string]bool{"active": false}).AssertNoContent()
	client.PatchJSON(accountPath, map[string]bool{"active": true}).AssertNoContent()
	client.GetJSON(accountPath+"/api-key").AssertOK().AssertJSONPath("api_key", user.APIKey)
	client.PostJSON(accountPath+"/password", nil).AssertOK()

	if err := model.Update(client.Context(), &user, db.Values{"admin": true, "must_reenroll_two_factor": true}); err != nil {
		t.Fatal(err)
	}
	client.GetJSON(accountPath + "/api-key").AssertStatus(409)
	client.PostJSON(accountPath+"/api-key", nil).AssertStatus(409)
	client.PostJSON(accountPath+"/password", nil).AssertOK()
	client.AssertDatabaseHas("users", db.Values{"id": user.ID, "must_reenroll_two_factor": true, "api_key": user.APIKey})
	if err := model.Update(client.Context(), &user, db.Values{"active": false, "must_reenroll_two_factor": false}); err != nil {
		t.Fatal(err)
	}
	client.GetJSON(accountPath + "/api-key").AssertStatus(409)
	client.PostJSON(accountPath+"/api-key", nil).AssertStatus(409)
	client.PostJSON(accountPath+"/password", nil).AssertStatus(409)
	client.PatchJSON(accountPath, map[string]bool{"active": true}).AssertForbidden()
}

func TestProvisioningAccessAndKeyRotation(t *testing.T) {
	client := provisioningClient(t)
	client.PutJSON(accountPath, accountPayload()).AssertCreated()
	user := findCommandAccount(t, client, "reader")
	client.GetJSON(accountPath+"/api-key").AssertOK().AssertJSONCount("", 1).AssertJSONPath("api_key", user.APIKey).
		AssertHeader("Cache-Control", "private, no-store")
	old := "/api?t=search&apikey=" + user.APIKey
	client.Get(old).AssertOK()
	key := client.PostJSON(accountPath+"/api-key", nil).AssertOK().AssertJSONCount("", 1).
		AssertHeader("Cache-Control", "private, no-store").JSON[map[string]string]()["api_key"]
	if len(key) != 40 || key == user.APIKey {
		t.Fatal("expected a fresh key")
	}
	client.Get(old).AssertUnauthorized()
	api := "/api?t=search&apikey=" + key
	client.Get(api).AssertOK()

	client.PatchJSON(accountPath, map[string]bool{"active": false}).AssertNoContent()
	client.PutJSON(accountPath, accountPayload()).AssertOK().AssertJSONPath("active", false)
	client.Get(api).AssertUnauthorized()
	client.GetJSON(accountPath + "/api-key").AssertStatus(409)
	client.PostJSON(accountPath+"/api-key", nil).AssertStatus(409)
	client.PostJSON(accountPath+"/password", nil).AssertStatus(409)
	client.PatchJSON(accountPath, map[string]bool{"active": true}).AssertNoContent()
	client.Get(api).AssertOK()
	client.AssertDatabaseHas("account_security_events", db.Values{"target_id": user.ID, "operator": "provisioning", "action": "api_key_rotated"})
}

func TestProvisioningPasswordAndSuspensionRevokeAccess(t *testing.T) {
	client := provisioningClient(t)
	emails := mailtest.New(client)
	client.PutJSON(accountPath, accountPayload()).AssertCreated()
	user := findCommandAccount(t, client, "reader")
	newPassword := func() string {
		t.Helper()
		return client.PostJSON(accountPath+"/password", nil).AssertOK().AssertJSONCount("", 1).
			AssertHeader("Cache-Control", "private, no-store").JSON[map[string]string]()["password"]
	}
	password := newPassword()
	client.Refresh(&user)
	if len(password) < 20 || !hash.Check(password, user.AuthPassword()) {
		t.Fatal("invalid generated password")
	}
	browser := client.NewBrowser()
	attemptPasswordLogin(browser, user, password).AssertRedirect("/")
	browser.Get("/profile").AssertOK()
	client.Post("/forgot-password", url.Values{"email": {user.Email}}).AssertRedirect("/forgot-password")
	link := queuedResetLink(t, emails, user.Email, 1)
	replacement := newPassword()
	browser.Get("/profile").AssertRedirect("/login")
	client.Get(link.RequestURI()).AssertInertia("auth/ResetPassword").AssertProp("expired", true)
	client.Refresh(&user)
	if replacement == password || !hash.Check(replacement, user.AuthPassword()) {
		t.Fatal("password was not replaced")
	}
	browser = client.NewBrowser()
	attemptPasswordLogin(browser, user, replacement).AssertRedirect("/")
	client.PatchJSON(accountPath, map[string]bool{"active": false}).AssertNoContent()
	client.PatchJSON(accountPath, map[string]bool{"active": true}).AssertNoContent()
	browser.Get("/profile").AssertRedirect("/login")
	credentials, err := auth.GenerateTwoFactorCredentials(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := model.Update(client.Context(), &user, db.Values{"two_factor": credentials}); err != nil {
		t.Fatal(err)
	}
	attemptPasswordLogin(client.NewBrowser(), user, newPassword()).AssertRedirect("/two-factor-challenge")
}

func TestProvisioningExplicitLinkPreservesImportedCredentials(t *testing.T) {
	client := provisioningClient(t)
	reader := identityUser(t, client, "reader", "")
	other := identityUser(t, client, "other", "")
	const command = "spot:user:link reader customer-42"
	const prompt = `Allow provisioning ID "customer-42" to manage "reader" ("reader@spotengine.test")?`

	client.Command(command, laraveltest.Answer(prompt, "no")).AssertSuccessful()
	assertProvisioningUserNotFound(client.GetJSON(accountPath + "/api-key"))
	client.Command(command, laraveltest.Answer(prompt, "yes")).AssertSuccessful()
	client.PutJSON(accountPath, accountPayload()).AssertOK()
	client.GetJSON(accountPath+"/api-key").AssertOK().AssertJSONPath("api_key", reader.APIKey)
	client.Command("spot:user:link reader different").AssertFailed()
	client.Command("spot:user:link other customer-42", laraveltest.Answer(
		`Allow provisioning ID "customer-42" to manage "other" ("other@spotengine.test")?`, "yes",
	)).AssertFailed().AssertErrorOutputContains("already linked")
	client.Command("spot:user:link other bad/id").AssertFailed()
	if err := model.Update(client.Context(), &other, db.Values{"admin": true}); err != nil {
		t.Fatal(err)
	}
	client.Command("spot:user:link other unique-id").AssertFailed()
	client.AssertDatabaseHas("users", db.Values{"id": other.ID, "external_id": nil})
}

func TestProvisioningDisabledPasswordResetsAreIndependent(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"PROVISIONING_API_TOKEN":  provisioningToken,
		"PASSWORD_RESETS_ENABLED": "false",
	})).WithIP("::1").WithToken(provisioningToken)
	client.Get("/forgot-password").AssertNotFound()
	body := accountPayload()
	body["active"] = false
	client.PutJSON(accountPath, body).AssertCreated().AssertJSONPath("active", false)
	client.PostJSON(accountPath+"/password", nil).AssertStatus(409)
	body["active"] = true
	client.PutJSON(accountPath, body).AssertOK().AssertJSONPath("active", true)
	client.PostJSON(accountPath+"/password", nil).AssertOK()
	client.Get("/forgot-password").AssertNotFound()
}

func TestProvisioningConcurrentFirstDelivery(t *testing.T) {
	client := tests.Committed(t, laraveltest.Env(map[string]string{"PROVISIONING_API_TOKEN": provisioningToken}))
	start := make(chan struct{})
	statuses := make(chan int, 2)
	for range 2 {
		caller := client.NewBrowser().WithIP("127.0.0.1").WithToken(provisioningToken)
		go func() {
			<-start
			statuses <- caller.PutJSON(accountPath, accountPayload()).Status
		}()
	}
	close(start)
	first, second := <-statuses, <-statuses
	if min(first, second) != 200 || max(first, second) != 201 {
		t.Fatalf("concurrent PUT responses were %d and %d", first, second)
	}
	client.AssertDatabaseCount("users", 1)
	client.AssertDatabaseCount("account_security_events", 1)
}
