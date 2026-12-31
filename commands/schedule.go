package commands

import (
	"context"
	"time"

	"go.laravel.com/schedule"

	"app/services"
	"app/spots"
)

func Schedule(_ context.Context, s *schedule.Schedule) {
	s.Command("spot:retrieve").EveryFifteenMinutes().WithoutOverlappingFor(time.Hour)
	s.Command("spot:retrieve-reports --limit=100000").EveryFifteenMinutes().WithoutOverlappingFor(time.Hour)
	s.Command("spot:enrich --scheduled").EveryFiveMinutes().WithoutOverlappingFor(30 * time.Minute)
	s.Command("spot:prune-cache").Daily().WithoutOverlappingFor(2 * time.Hour)
	s.Command("spot:prune-download-history").Daily().WithoutOverlappingFor(2 * time.Hour)
	s.Call("spot:prune-reads", spots.PruneReads).Daily().WithoutOverlappingFor(2 * time.Hour)
	s.Call("spot:prune-runs", func(ctx context.Context) error {
		_, err := services.From(ctx).Retrieval.PruneRuns(ctx)
		return err
	}).Daily().WithoutOverlappingFor(2 * time.Hour)
}
