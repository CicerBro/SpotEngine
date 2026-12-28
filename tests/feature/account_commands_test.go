package feature_test

import (
	"regexp"
	"strings"
	"testing"

	"go.laravel.com/auth"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"app/actions"
	"app/models"
	"app/tests"
)

func TestFirstAdministratorCommand(t *testing.T) {
	client := tests.New(t)
	const password = "test account password"
	answers := []laraveltest.CommandOption{
		laraveltest.Answer("Username", "First-Admin"),
		laraveltest.Answer("Display name", "First Administrator"),
		laraveltest.Answer("Email address", "Admin@Example.test"),
		laraveltest.Answer("Password", password),
	}
	client.Command("spot:admin:create", append(answers, laraveltest.Answer("Confirm password", "different"))...).
		AssertFailed().AssertErrorOutputContains("password confirmation does not match")
	client.AssertDatabaseEmpty("users")

	client.Command("spot:admin:create", append(answers, laraveltest.Answer("Confirm password", password))...).
		AssertSuccessful().AssertErrorOutputContains("Created administrator").
		AssertErrorOutputMissing(password).AssertOutputMissing(password)
	created := findCommandAccount(t, client, "first-admin")
	if !created.Admin || !created.Active || created.Email != "admin@example.test" || created.DisplayName != "First Administrator" {
		t.Fatal("created account has incorrect administrator status or identity")
	}
	if !strings.HasPrefix(created.AuthPassword(), "$argon2id$") || !hash.Check(password, created.AuthPassword()) {
		t.Fatal("the framework cannot verify the administrator's Argon2id password")
	}
	if !regexp.MustCompile(`^[A-Za-z0-9]{40}$`).MatchString(created.APIKey) {
		t.Fatal("the administrator has no valid API key")
	}
	client.Command("spot:admin:create").AssertFailed().AssertErrorOutputContains("requires an empty users table")
	client.AssertDatabaseCount("users", 1)
}

func TestPromoteAdministratorCommand(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	local, err := actions.CreateUser(ctx, actions.NewUser{Username: "reader", DisplayName: "Reader", Email: "reader@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	client.Command("spot:admin:promote unknown").AssertFailed().AssertErrorOutputContains("no SpotEngine account matches")
	client.Command("spot:admin:promote reader").AssertFailed().AssertErrorOutputContains("set a password first")
	client.Command("spot:admin:create").AssertFailed().AssertErrorOutputContains("requires an empty users table")

	password, err := hash.Make(ctx, "test account password")
	if err != nil {
		t.Fatal(err)
	}
	enrolledCommandAccount(t, client, &local, password)
	securityState, err := db.SelectOne[struct{ TwoFactor string }](ctx, "SELECT two_factor FROM users WHERE id = ?", local.ID)
	if err != nil {
		t.Fatal(err)
	}
	const prompt = `Promote "reader" ("reader@example.test") to administrator?`
	client.Command("spot:admin:promote --no-interaction reader").AssertSuccessful()
	client.Command("spot:admin:promote reader", laraveltest.Answer(prompt, "no")).AssertSuccessful()
	client.AssertDatabaseHas("users", db.Values{"id": local.ID, "admin": false})
	client.AssertDatabaseEmpty("account_security_events")

	client.Command("spot:admin:promote READER", laraveltest.Answer(prompt, "yes")).AssertSuccessful()
	promoted := findCommandAccount(t, client, "reader")
	if promoted.ID != local.ID || !promoted.Admin || promoted.APIKey != local.APIKey || promoted.AuthPassword() != password {
		t.Fatal("promotion changed more than administrator privileges")
	}
	client.AssertDatabaseHas("users", db.Values{"id": local.ID, "two_factor": securityState.TwoFactor})
	client.Command("spot:admin:promote reader").AssertSuccessful().AssertErrorOutputContains("already an administrator")
	client.AssertDatabaseCount("users", 1).
		AssertDatabaseCount("account_security_events", 1).
		AssertDatabaseHas("account_security_events", db.Values{"target_id": local.ID, "actor_id": nil, "action": "admin_promoted", "outcome": "succeeded"})
}

func TestOperatorResetTwoFactorCommand(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	const password = "test account password"
	admin, err := actions.CreateUser(ctx, actions.NewUser{Username: "operator", DisplayName: "Operator", Email: "operator@example.test", Password: password, Admin: true})
	if err != nil {
		t.Fatal(err)
	}
	_, err = actions.CreateUser(ctx, actions.NewUser{Username: "member", DisplayName: "Member", Email: "member@example.test", Password: password})
	if err != nil {
		t.Fatal(err)
	}
	enrolledCommandAccount(t, client, &admin, admin.AuthPassword())
	client.Command("spot:user:reset-2fa").AssertExitCode(2)
	client.Command("spot:user:reset-2fa member").AssertFailed().AssertErrorOutputContains("requires an administrator target")
	const prompt = `Have you independently verified the identity of "operator" ("operator@example.test") and want to reset their 2FA?`
	client.Command("spot:user:reset-2fa operator", laraveltest.Answer(prompt, "no")).AssertSuccessful()
	stillEnrolled := findCommandAccount(t, client, "operator")
	if !auth.HasTwoFactor(&stillEnrolled) {
		t.Fatal("declining confirmation cleared the enrolled authenticator")
	}
	client.AssertDatabaseEmpty("account_security_events")

	const reason = "Lost authenticator and recovery codes"
	client.Command("spot:user:reset-2fa operator", laraveltest.Answer(prompt, "yes"),
		laraveltest.Answer("Recovery reason (omit credentials and identity documents)", reason)).AssertSuccessful()
	recovered := findCommandAccount(t, client, "operator")
	if recovered.TwoFactor != nil || !recovered.MustReenrollTwoFactor || recovered.APIKey != admin.APIKey || recovered.AuthPassword() != admin.AuthPassword() {
		t.Fatal("recovery changed account credentials or failed to require enrollment")
	}
	client.AssertDatabaseHas("account_security_events", db.Values{
		"target_id": admin.ID, "actor_id": nil, "action": "two_factor_reset", "reason": reason, "outcome": "succeeded",
	})
}

func findCommandAccount(t *testing.T, client *laraveltest.Client, username string) models.User {
	t.Helper()
	account, err := model.Query[models.User]().WhereEq("username", username).First(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	return account
}

func enrolledCommandAccount(t *testing.T, client *laraveltest.Client, account *models.User, password string) {
	t.Helper()
	ctx := client.Context()
	credentials, err := auth.GenerateTwoFactorCredentials(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := model.Update(ctx, account, db.Values{"password": password, "two_factor": crypt.NewEncrypted(credentials)}); err != nil {
		t.Fatal(err)
	}
}
