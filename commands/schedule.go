package commands

import (
	"context"

	"go.laravel.com/schedule"

	"app/services"
)

func Schedule(_ context.Context, s *schedule.Schedule) {
	s.Command("spot:retrieve").EveryFifteenMinutes()
	s.Command("spot:enrich --scheduled").EveryFiveMinutes()
	s.Command("spot:prune-cache").Daily()
	s.Command("spot:prune-download-history").Daily()
	s.Call("spot:prune-runs", func(ctx context.Context) error {
		_, err := services.From(ctx).Retrieval.PruneRuns(ctx)
		return err
	}).Daily()
}
