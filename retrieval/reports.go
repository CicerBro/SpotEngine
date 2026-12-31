package retrieval

import (
	"context"
	"database/sql"

	"app/spotnet"
	"app/spots"
)

type reportRefs struct {
	ids, targets []string
}

func parseReports(parts []overviewPart) (reportRefs, error) {
	var refs reportRefs
	for _, part := range parts {
		err := part.each(func(_ int64, fields [][]byte) error {
			id, target, ok := spotnet.ParseReport(string(fields[1]), string(fields[4]))
			if ok {
				refs.ids = append(refs.ids, id)
				refs.targets = append(refs.targets, target)
			}
			return nil
		})
		if err != nil {
			return reportRefs{}, err
		}
	}
	return refs, nil
}

func (refs reportRefs) insert(ctx context.Context, tx *sql.Tx, stats *batchStats) error {
	if len(refs.ids) == 0 {
		return nil
	}
	if err := spots.LockMessages(ctx, tx, refs.targets); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO spot_report_refs (report_hash, target_message_id)
		SELECT sha256(convert_to(id, 'UTF8')), target FROM unnest($1::text[], $2::text[]) AS refs(id, target)
		ON CONFLICT (report_hash) DO NOTHING`, refs.ids, refs.targets)
	if err != nil {
		return err
	}
	stats.added, err = result.RowsAffected()
	return err
}
