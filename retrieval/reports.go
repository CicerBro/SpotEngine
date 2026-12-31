package retrieval

import (
	"context"
	"database/sql"

	"app/spotnet"
	"app/spots"
)

type reportTargets []string

func parseReports(parts []overviewPart) (reportTargets, error) {
	var targets reportTargets
	seen := make(map[string]bool)
	for _, part := range parts {
		err := part.each(func(_ int64, fields [][]byte) error {
			id, target, ok := spotnet.ParseReport(string(fields[1]), string(fields[4]))
			if ok && !seen[id] {
				seen[id] = true
				targets = append(targets, target)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return targets, nil
}

func (targets reportTargets) increment(ctx context.Context, tx *sql.Tx, stats *batchStats) error {
	if len(targets) == 0 {
		return nil
	}
	if err := spots.LockMessages(ctx, tx, targets); err != nil {
		return err
	}
	return tx.QueryRowContext(ctx, `WITH updated AS (
		UPDATE spots SET report_count = spots.report_count + counts.total
		FROM (SELECT target, count(*) AS total FROM unnest($1::text[]) AS refs(target) GROUP BY target) AS counts
		WHERE spots.message_id = counts.target
		RETURNING counts.total
	) SELECT coalesce(sum(total), 0)::bigint FROM updated`, []string(targets)).Scan(&stats.added)
}
