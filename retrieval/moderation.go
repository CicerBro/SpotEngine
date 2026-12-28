package retrieval

import (
	"context"

	"go.laravel.com/date"
	"go.laravel.com/db"

	"app/spots"
)

func (s *Service) RecheckGlobalModeration(ctx context.Context) (Summary, error) {
	var summary Summary
	var after string
	for {
		targets, err := db.Select[string](ctx, `SELECT DISTINCT target_message_id FROM spot_moderations
			WHERE trusted_global AND disposition='late' AND target_message_id > ?
			ORDER BY target_message_id LIMIT 500`, after)
		if err != nil || len(targets) == 0 {
			return summary, err
		}

		started := date.Now(ctx)
		var stats batchStats
		var processed int64
		err = db.Transaction(ctx, func(ctx context.Context) error {
			q := db.From(ctx)
			count, changes, err := spots.RecheckLateGlobals(ctx, q, targets)
			if err != nil {
				return err
			}
			processed = count
			for _, change := range changes {
				stats.add(change)
			}
			if err := recordOnDemand(ctx, q, "local", "moderation", started, stats); err != nil {
				return err
			}
			return db.AfterCommit(ctx, func(context.Context) error {
				s.evict(stats)
				return nil
			})
		})
		if err != nil {
			return summary, err
		}
		summary.Processed += processed
		summary.Deleted += stats.deleted
		after = targets[len(targets)-1]
	}
}
