package feature_test

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/str"

	"app/actions"
	"app/services"
	"app/tests"
)

func TestSpotwebImportPreservesKeysAndSkipsBuiltInAndDeletedAccounts(t *testing.T) {
	client := tests.New(t)
	const originalKey = "AbCdEf0123456789AbCdEf0123456789"
	otherKey := strings.ToLower(originalKey)
	longFirst := strings.Repeat("Ö", 128)
	longLast := strings.Repeat("é", 128)
	spotwebFixture(t, client, []spotwebFixtureUser{
		{1, "anonymous", "Built-in", "Anonymous", "", nil, false},
		{2, "admin", "Built-in", "Administrator", "", nil, false},
		{3001, "deleted", "Deleted", "User", "", nil, true},
		{3002, " Human-Admin ", " Human ", " Administrator ", " Human@Example.test ", originalKey, false},
		{3003, "Reader", longFirst, longLast, "reader@example.test", otherKey, false},
	})
	client.Command("spotweb:import-users --dry-run").AssertSuccessful().
		AssertOutputContains("Eligible Spotweb accounts: 2. Built-in skipped: 2. Deleted skipped: 1.").
		AssertErrorOutputContains("Dry run complete (2 eligible to import).").
		AssertOutputMissing(originalKey).AssertErrorOutputMissing(originalKey)
	client.AssertDatabaseEmpty("users")

	client.Command("spotweb:import-users").AssertSuccessful().
		AssertErrorOutputContains("Finished importing Spotweb accounts (2 imported).").
		AssertOutputMissing(originalKey).AssertErrorOutputMissing(originalKey)
	client.AssertDatabaseCount("users", 2)
	formerAdmin := findCommandAccount(t, client, "human-admin")
	reader := findCommandAccount(t, client, "reader")
	if formerAdmin.ID == 3002 || reader.ID == 3003 || formerAdmin.Admin || reader.Admin || !formerAdmin.Active || !reader.Active {
		t.Fatal("imported accounts did not get fresh active identities without administrator privileges")
	}
	if formerAdmin.Email != "human@example.test" || formerAdmin.DisplayName != "Human Administrator" || formerAdmin.APIKey != originalKey || reader.APIKey != otherKey {
		t.Fatal("identity fields or exact API keys changed during import")
	}
	if reader.DisplayName != longFirst+" "+longLast {
		t.Fatal("a full-length Spotweb name was shortened")
	}
	client.AssertDatabaseHas("users", db.Values{
		"id": formerAdmin.ID, "password": nil, "remember_token": nil, "two_factor": nil, "read_watermark": nil, "last_login_at": nil,
		"must_reenroll_two_factor": false,
	})
	client.Get("/api?t=search&apikey=" + url.QueryEscape(originalKey)).AssertStatus(http.StatusOK)
	client.Get("/api?t=search&apikey=" + url.QueryEscape(strings.ToUpper(originalKey))).AssertStatus(http.StatusUnauthorized)

	rotated, err := actions.RotateAPIKey(client.Context(), formerAdmin.ID)
	if err != nil {
		t.Fatal(err)
	}
	client.Command("spotweb:import-users").AssertFailed().AssertOutputContains("Existing SpotEngine accounts: 2.").
		AssertOutputMissing(rotated).AssertErrorOutputMissing(rotated)
	client.AssertDatabaseCount("users", 2).AssertDatabaseHas("users", db.Values{"id": formerAdmin.ID, "api_key": rotated})
}

func TestSpotwebImportReportsConflictsWithoutCopyingAnyAccounts(t *testing.T) {
	client := tests.New(t)
	const duplicateKey = "fixture-duplicate-key"
	spotwebFixture(t, client, []spotwebFixtureUser{
		{3101, "Existing", "Source", "One", "existing@example.test", duplicateKey, false},
		{3102, " EXISTING ", "Source", "Two", "EXISTING@example.test", duplicateKey, false},
		{3103, "broken", "Source", "Three", "not an email", nil, false},
		{3104, "valid", "Source", "Four", "valid@example.test", "fixture-valid-key", false},
	})
	local, err := actions.CreateUser(client.Context(), actions.NewUser{Username: "existing", DisplayName: "Local User", Email: "existing@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"spotweb:import-users --dry-run", "spotweb:import-users"} {
		client.Command(command).AssertFailed().
			AssertOutputContains("Existing SpotEngine accounts: 1.").
			AssertOutputContains("Spotweb row 3102 has a conflict with its username (duplicates Spotweb row 3101)").
			AssertOutputContains("Spotweb row 3102 has a conflict with its email (duplicates Spotweb row 3101)").
			AssertOutputContains("Spotweb row 3102 has a conflict with its API key (duplicates Spotweb row 3101)").
			AssertOutputContains("Spotweb row 3103 has a conflict with its email (missing or invalid)").
			AssertOutputContains("Spotweb row 3103 has a conflict with its API key (missing or invalid)").
			AssertOutputContains("Spotweb row 3101 has a conflict with its username (already used by a SpotEngine account)").
			AssertOutputMissing(duplicateKey).AssertErrorOutputMissing(duplicateKey)
		client.AssertDatabaseCount("users", 1).AssertDatabaseHas("users", db.Values{"id": local.ID, "api_key": local.APIKey})
	}
}

type spotwebFixtureUser struct {
	id       int64
	username string
	first    string
	last     string
	email    string
	key      any
	deleted  bool
}

func spotwebFixture(t *testing.T, client *laraveltest.Client, users []spotwebFixtureUser) {
	t.Helper()
	ctx := client.Context()
	sourceURL, err := url.Parse(config.From(ctx).Database.URL)
	if err != nil {
		t.Fatal("invalid test database URL")
	}
	const schemaPrefix = "spotweb_fixture_"
	schema := schemaPrefix + strings.ToLower(str.Random(16))
	schemaSQL := pgx.Identifier{schema}.Sanitize()
	tableSQL := pgx.Identifier{schema, "users"}.Sanitize()
	fixtureDB, err := sql.Open("pgx", sourceURL.String())
	if err != nil {
		t.Fatal("could not open the fixture database connection")
	}
	t.Cleanup(func() { _ = fixtureDB.Close() })
	if _, err := fixtureDB.ExecContext(ctx, "CREATE SCHEMA "+schemaSQL); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := fixtureDB.ExecContext(context.WithoutCancel(t.Context()), "DROP SCHEMA "+schemaSQL+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	if _, err := fixtureDB.ExecContext(ctx, "CREATE TABLE "+tableSQL+` (
		id bigint PRIMARY KEY, username text, firstname text, lastname text, mail text, apikey text, deleted boolean NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	for _, user := range users {
		if _, err := fixtureDB.ExecContext(ctx, "INSERT INTO "+tableSQL+" VALUES ($1, $2, $3, $4, $5, $6, $7)",
			user.id, user.username, user.first, user.last, user.email, user.key, user.deleted); err != nil {
			t.Fatal(err)
		}
	}
	query := sourceURL.Query()
	query.Set("search_path", schema)
	sourceURL.RawQuery = query.Encode()
	services.From(ctx).SpotwebDSN = sourceURL.String()
}
