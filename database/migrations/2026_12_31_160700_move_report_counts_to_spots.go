package migrations

import (
	"context"
	"errors"

	"go.laravel.com/db"
)

func moveReportCountsToSpots(ctx context.Context) error {
	// Keep the old writer from adding references between the copy and the drop.
	if _, err := db.Exec(ctx, "LOCK TABLE spot_report_refs IN SHARE MODE"); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, "ALTER TABLE spots ADD COLUMN report_count bigint NOT NULL DEFAULT 0 CHECK (report_count >= 0)"); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, `UPDATE spots SET report_count = counts.total
		FROM (SELECT target_message_id, count(*) AS total FROM spot_report_refs GROUP BY target_message_id) AS counts
		WHERE spots.message_id = counts.target_message_id`); err != nil {
		return err
	}

	mismatch, err := db.SelectOne[bool](ctx, `SELECT EXISTS (
		SELECT 1 FROM spots JOIN spot_report_refs ON target_message_id = spots.message_id
		GROUP BY spots.id HAVING spots.report_count <> count(*)
	)`)
	if err != nil {
		return err
	}
	if mismatch {
		return errors.New("report counts do not match the existing report references")
	}
	_, err = db.Exec(ctx, "DROP TABLE spot_report_refs")
	return err
}
