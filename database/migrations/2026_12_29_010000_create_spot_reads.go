package migrations

import (
	"context"

	"go.laravel.com/db"
)

func createSpotReads(ctx context.Context) error {
	_, err := db.Exec(ctx, `CREATE TABLE spot_reads (
		user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		spot_id bigint NOT NULL REFERENCES spots(id) ON DELETE CASCADE,
		spot_posted_at timestamptz NOT NULL,
		PRIMARY KEY(user_id, spot_id)
	)`)
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, "CREATE INDEX spot_reads_expiry_idx ON spot_reads (spot_posted_at)")
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, "CREATE INDEX spot_reads_spot_idx ON spot_reads (spot_id)")
	return err
}
