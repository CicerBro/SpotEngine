package feature_test

import (
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/hash"

	"app/bootstrap"
	"app/routes"
	"app/tests"
)

func TestReadyWithMigratedPostgresAndRelease(t *testing.T) {
	client := tests.New(t)
	client.GetJSON("/ready").AssertOK().AssertJSON(map[string]any{"ready": true, "release": routes.Release})
}

func TestPasswordDriver(t *testing.T) {
	client := tests.New(t)
	digest, err := hash.Make(client.Context(), "a test password")
	if err != nil || !strings.HasPrefix(digest, "$argon2id$") || !hash.Check("a test password", digest) {
		t.Fatalf("Argon2id round trip failed: %v", err)
	}
}

func TestRejectsOtherPasswordDrivers(t *testing.T) {
	options := bootstrap.Options()
	options.Env = config.NewEnv(map[string]string{"APP_ENV": "testing", "HASH_DRIVER": "bcrypt"})
	app, err := laravel.New(options)
	if app != nil {
		defer app.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "HASH_DRIVER=argon2id") {
		t.Fatalf("expected rejection of bcrypt, got %v", err)
	}
}

func TestBoundJSONBFacetAlternatives(t *testing.T) {
	ctx := tests.New(t).Context()
	_, err := db.Exec(ctx, `INSERT INTO spots (message_id, title, category_code, spot_posted_at, subcategories)
        VALUES ('facet@example.test', 'Example', '01', now(), '["01a01","01z00"]')`)
	if err != nil {
		t.Fatal(err)
	}
	for value, want := range map[string]bool{"01a01": true, "01a00": false, "x') OR TRUE --": false} {
		found, err := db.Table("spots").WhereEq("message_id", "facet@example.test").
			WhereRaw("subcategories ??| ARRAY[?, ?]::text[]", "01a02", value).Exists(ctx)
		if err != nil || found != want {
			t.Fatalf("value %q: found %v, want %v, err %v", value, found, want, err)
		}
	}
}
