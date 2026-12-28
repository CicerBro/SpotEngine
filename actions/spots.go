package actions

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.laravel.com/db"

	"app/spots"
)

type cleanupCandidate struct {
	ID        int64
	MessageID string
}

func DeleteOldSpots(ctx context.Context, cutoff time.Time, evict func(string) error) (int64, error) {
	maxID, err := db.SelectOne[int64](ctx, "SELECT coalesce(max(id), 0) FROM spots")
	if err != nil {
		return 0, fmt.Errorf("bound spot retention cleanup: %w", err)
	}
	var deleted int64
	for lastID := int64(0); lastID < maxID; {
		batch, err := db.Select[cleanupCandidate](ctx, `
			SELECT id, message_id FROM spots WHERE id > ? AND id <= ? AND spot_posted_at < ? ORDER BY id LIMIT 250`, lastID, maxID, cutoff)
		if err != nil {
			return deleted, fmt.Errorf("select spots for retention cleanup: %w", err)
		}
		if len(batch) == 0 {
			return deleted, nil
		}
		count, err := deleteBatch(ctx, cutoff, batch, evict)
		if err != nil {
			return deleted, fmt.Errorf("delete expired spots: %w", err)
		}
		deleted += count
		lastID = batch[len(batch)-1].ID
	}
	return deleted, nil
}

func deleteBatch(ctx context.Context, cutoff time.Time, batch []cleanupCandidate, evict func(string) error) (int64, error) {
	ids := make([]int64, 0, len(batch))
	messages := make([]string, 0, len(batch))
	for _, candidate := range batch {
		ids = append(ids, candidate.ID)
		messages = append(messages, candidate.MessageID)
	}
	var removed []string
	err := db.Transaction(ctx, func(tx context.Context) error {
		if err := spots.LockMessages(tx, db.From(tx), messages); err != nil {
			return err
		}
		var err error
		removed, err = db.Table("spots").SelectRaw("public_id::text").
			WhereIn("id", ids).WhereLt("spot_posted_at", cutoff).DeleteReturning[[]string](tx)
		return err
	})
	if err != nil {
		return 0, err
	}
	for _, id := range removed {
		// The spot is gone either way. The daily cache cleanup removes leftover files.
		if err := evict(id); err != nil {
			slog.WarnContext(ctx, "could not remove cached files of a deleted spot", "spot", id, "error", err)
		}
	}
	return int64(len(removed)), nil
}
