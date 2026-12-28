package commands

import (
	"context"

	"go.laravel.com/console"

	"app/services"
)

type RecheckGlobalModeration struct{}

func (*RecheckGlobalModeration) Name() string { return "spot:recheck-global-moderation" }

func (*RecheckGlobalModeration) Description() string {
	return "Reevaluate stored late global removal commands without contacting Usenet"
}

func (*RecheckGlobalModeration) Run(ctx context.Context, c *console.Console) error {
	summary, err := services.From(ctx).Retrieval.RecheckGlobalModeration(ctx)
	if err != nil {
		return err
	}
	c.Successf("Global commands rechecked (%d) | Spots removed (%d)", summary.Processed, summary.Deleted)
	return nil
}
