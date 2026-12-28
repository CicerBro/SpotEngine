package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.laravel.com/queue"

	"app/actions"
	"app/services"
)

type CleanupScope string

const (
	CleanupFiles     CleanupScope = "files"
	CleanupDownloads CleanupScope = "downloads"
	CleanupRuns      CleanupScope = "runs"
	CleanupSpots     CleanupScope = "spots"
)

// Cleanup removes expired data. Every scope can safely start again after a
// worker stops halfway.
type Cleanup struct {
	Scope CleanupScope
	// SpotsBefore only applies to CleanupSpots.
	SpotsBefore time.Time
}

func (Cleanup) JobName() string { return "cleanup" }

func (Cleanup) JobOptions() queue.Options {
	return queue.Options{
		Tries: 3, Backoff: []time.Duration{time.Minute}, Timeout: 2 * time.Hour, UniqueFor: 6 * time.Hour,
	}
}

func (j Cleanup) UniqueID() string { return string(j.Scope) }

func (j Cleanup) Handle(ctx context.Context) error {
	svc := services.From(ctx)
	var removed int64
	var err error
	switch j.Scope {
	case CleanupFiles:
		result, pruneErr := svc.Downloads.PruneCache(ctx)
		removed, err = result.NZB+result.Images, pruneErr
	case CleanupDownloads:
		removed, err = svc.Downloads.PruneHistory(ctx)
	case CleanupRuns:
		removed, err = svc.Retrieval.PruneRuns(ctx)
	case CleanupSpots:
		if j.SpotsBefore.IsZero() {
			return queue.Fail(fmt.Errorf("spot cleanup needs a cutoff"))
		}
		removed, err = actions.DeleteOldSpots(ctx, j.SpotsBefore, svc.Downloads.Evict)
	default:
		return queue.Fail(fmt.Errorf("unknown cleanup scope %q", j.Scope))
	}
	if err != nil {
		return err
	}
	slog.InfoContext(ctx, "cleanup finished", "scope", j.Scope, "removed", removed)
	return nil
}
