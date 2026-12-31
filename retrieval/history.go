package retrieval

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"

	"app/spots"
	"app/support/settings"
	"app/support/usenet"
)

type commandRun struct {
	command  usenet.Command
	config   Config
	conn     *sql.Conn
	id       int64
	provider string
	group    string
	summary  Summary
}

type batchStats struct {
	added      int64
	enriched   int64
	rejected   int64
	deleted    int64
	rejections map[spots.Reason]int64
	deletions  map[spots.Reason]int64
	evicted    []string
}

func (stats *batchStats) add(change spots.Change) {
	if change.Added {
		stats.added++
	}
	if change.Enriched {
		stats.enriched++
	}
	if change.Rejected {
		stats.rejected++
		if stats.rejections == nil {
			stats.rejections = make(map[spots.Reason]int64)
		}
		stats.rejections[change.Reason]++
	}
	if change.Deleted {
		stats.deleted++
		if stats.deletions == nil {
			stats.deletions = make(map[spots.Reason]int64)
		}
		stats.deletions[change.Reason]++
		stats.evicted = append(stats.evicted, change.PublicID)
	}
}

func (stats batchStats) empty() bool {
	return stats.added == 0 && stats.enriched == 0 && stats.rejected == 0 && stats.deleted == 0
}

func (run *commandRun) start(ctx context.Context, command string) error {
	now := date.Now(ctx)
	return run.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE retrieval_runs SET finished_at = $1, outcome = 'interrupted'
			WHERE command = $2 AND finished_at IS NULL`, now, command); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `INSERT INTO retrieval_runs (command, provider, newsgroup, started_at)
			VALUES ($1, $2, $3, $4) RETURNING id`, command, run.provider, run.group, now).Scan(&run.id)
	})
}

func (run *commandRun) finish(ctx context.Context, outcome string) error {
	_, err := run.conn.ExecContext(ctx, `UPDATE retrieval_runs SET finished_at = $1, outcome = $2, lag = $3
		WHERE id = $4 AND finished_at IS NULL`, date.Now(ctx), outcome, run.summary.Lag, run.id)
	if err != nil {
		return fmt.Errorf("record run finish: %w", err)
	}
	return nil
}

func (run *commandRun) transaction(ctx context.Context, work func(*sql.Tx) error) error {
	tx, err := run.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := work(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (run *commandRun) record(ctx context.Context, q spots.Queryer, stats batchStats) error {
	if stats.empty() {
		return nil
	}
	rejections, deletions, err := stats.reasons()
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `UPDATE retrieval_runs SET
		added = added + $2, enriched = enriched + $3, rejected = rejected + $4, deleted = deleted + $5,
		rejection_reasons = (
			SELECT COALESCE(jsonb_object_agg(key, total), '{}') FROM (
				SELECT key, SUM(value::bigint) AS total FROM (
					SELECT key, value FROM jsonb_each_text(rejection_reasons)
					UNION ALL SELECT key, value FROM jsonb_each_text($6::jsonb)
				) AS reasons GROUP BY key
			) AS totals
		),
		deletion_reasons = (
			SELECT COALESCE(jsonb_object_agg(key, total), '{}') FROM (
				SELECT key, SUM(value::bigint) AS total FROM (
					SELECT key, value FROM jsonb_each_text(deletion_reasons)
					UNION ALL SELECT key, value FROM jsonb_each_text($7::jsonb)
				) AS reasons GROUP BY key
			) AS totals
		)
		WHERE id = $1`, run.id, stats.added, stats.enriched, stats.rejected, stats.deleted, rejections, deletions)
	return err
}

func (run *commandRun) committed(processed int64, stats batchStats) {
	run.summary.Processed += processed
	run.summary.Added += stats.added
	run.summary.Enriched += stats.enriched
	run.summary.Rejected += stats.rejected
	run.summary.Deleted += stats.deleted
}

func (stats batchStats) reasons() (string, string, error) {
	if stats.rejections == nil {
		stats.rejections = map[spots.Reason]int64{}
	}
	if stats.deletions == nil {
		stats.deletions = map[spots.Reason]int64{}
	}
	rejections, err := json.Marshal(stats.rejections)
	if err != nil {
		return "", "", err
	}
	deletions, err := json.Marshal(stats.deletions)
	return string(rejections), string(deletions), err
}

func recordOnDemand(ctx context.Context, q spots.Queryer, provider, group string, started time.Time, stats batchStats) error {
	if stats.empty() {
		return nil
	}
	rejections, deletions, err := stats.reasons()
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `INSERT INTO retrieval_runs
		(command, provider, newsgroup, started_at, finished_at, outcome, added, enriched, rejected, deleted, rejection_reasons, deletion_reasons)
		VALUES ('on-demand', $1, $2, $3, $4, 'success', $5, $6, $7, $8, $9::jsonb, $10::jsonb)`,
		provider, group, started, date.Now(ctx), stats.added, stats.enriched, stats.rejected, stats.deleted,
		rejections, deletions)
	return err
}

func (s *Service) PruneRuns(ctx context.Context) (int64, error) {
	overrides, err := settings.Load(ctx)
	if err != nil {
		return 0, err
	}
	days := settings.Or(overrides.RunDays, s.config.RunRetentionDays)
	cutoff := date.Now(ctx).UTC().AddDate(0, 0, -days)
	result, err := db.From(ctx).ExecContext(ctx, `DELETE FROM retrieval_runs WHERE finished_at < $1`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("prune retrieval runs: %w", err)
	}
	return result.RowsAffected()
}
