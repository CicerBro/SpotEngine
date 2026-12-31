package migrations

import (
	"context"

	"go.laravel.com/db"
)

func createSpotReportRefs(ctx context.Context) error {
	// Reports can arrive before their spot, especially during historical scans.
	statements := []string{
		`CREATE TABLE spot_report_refs (
			report_hash bytea PRIMARY KEY,
			target_message_id text NOT NULL
		)`,
		`CREATE INDEX spot_report_refs_target_idx ON spot_report_refs (target_message_id)`,
		`ALTER TABLE retrieval_runs DROP CONSTRAINT retrieval_runs_command_check,
			ADD CONSTRAINT retrieval_runs_command_check CHECK (command IN ('retrieve', 'reports', 'enrich', 'on-demand'))`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}
