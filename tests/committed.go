package tests

import (
	"context"
	"net/url"
	"slices"
	"testing"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/str"

	"app/bootstrap"
)

// Committed runs migrations in a disposable database for commands that own
// their PostgreSQL session and commit outside RefreshDatabase's transaction.
func Committed(t testing.TB, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	return CommittedBefore(t, "", with...)
}

// CommittedBefore leaves the named migration pending so a test can seed the old schema.
func CommittedBefore(t testing.TB, before string, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	base := New(t)
	ctx := base.Context()
	addr, err := url.Parse(config.From(ctx).Database.URL)
	if err != nil {
		t.Fatal("invalid PostgreSQL test URL")
	}

	pool := db.From(ctx).Pool()
	name := "spot_test_" + str.Random(16)
	if _, err := pool.ExecContext(ctx, `CREATE DATABASE "`+name+`"`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := pool.ExecContext(ctx, `DROP DATABASE "`+name+`" WITH (FORCE)`); err != nil {
			t.Error(err)
		}
	})

	addr.Path = "/" + name
	with = append(with, laraveltest.Env(map[string]string{
		"DATABASE_URL": addr.String(), "DB_WRITE_URL": "", "DB_READ_HOSTS": "",
		"APP_BASE_PATH": t.TempDir(),
	}))
	options := bootstrap.Options()
	client := laraveltest.New(t, options, testOptions(with)...)
	migrator := db.Migrator{DB: db.From(client.Context()), Migrations: options.Migrations}
	if before != "" {
		index := slices.IndexFunc(options.Migrations, func(m db.Migration) bool { return m.Name == before })
		if index < 0 {
			t.Fatalf("unknown migration %q", before)
		}
		migrator.Migrations = options.Migrations[:index]
	}
	if _, err := migrator.Migrate(client.Context()); err != nil {
		t.Fatal(err)
	}
	return client
}
