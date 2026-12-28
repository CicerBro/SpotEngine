package commands

import (
	"context"
	"errors"
	"flag"

	"app/downloads"
	"app/services"
	"app/support/usenet"

	"go.laravel.com/console"
)

type Precache struct {
	options downloads.PrecacheOptions
}

func (*Precache) Name() string        { return "spot:precache" }
func (*Precache) Description() string { return "Warm the NZB and image caches" }

func (p *Precache) Flags(flags *flag.FlagSet) {
	flags.StringVar(&p.options.Type, "type", "both", "Media to warm (nzb, images or both)")
	flags.IntVar(&p.options.BatchSize, "batch", 100, "Spots to consider in one batch")
	flags.IntVar(&p.options.Limit, "limit", 0, "Maximum spots to consider per media type (0 for unlimited)")
}

func (p *Precache) Run(ctx context.Context, c *console.Console) error {
	result, err := services.From(ctx).Downloads.Precache(ctx, p.options)
	if errors.Is(err, usenet.ErrBusy) {
		c.Info("Skipped precaching because another run holds the command lock.")
		return nil
	}
	if p.options.Type != "images" {
		c.Infof("NZBs cached %d, skipped %d, failed %d.", result.NZB.Cached, result.NZB.Skipped, result.NZB.Failed)
	}
	if p.options.Type != "nzb" {
		c.Infof("Images cached %d, skipped %d, failed %d.", result.Images.Cached, result.Images.Skipped, result.Images.Failed)
	}
	return err
}

type PruneCache struct{}

func (*PruneCache) Name() string { return "spot:prune-cache" }
func (*PruneCache) Description() string {
	return "Remove expired, orphaned and damaged media cache entries"
}

func (*PruneCache) Run(ctx context.Context, c *console.Console) error {
	result, err := services.From(ctx).Downloads.PruneCache(ctx)
	if err == nil {
		c.Successf("Removed %d NZBs and %d images.", result.NZB, result.Images)
	}
	return err
}

type PruneDownloadHistory struct{}

func (*PruneDownloadHistory) Name() string        { return "spot:prune-download-history" }
func (*PruneDownloadHistory) Description() string { return "Remove expired download history" }

func (*PruneDownloadHistory) Run(ctx context.Context, c *console.Console) error {
	count, err := services.From(ctx).Downloads.PruneHistory(ctx)
	if err == nil {
		c.Successf("Removed %d download history entries.", count)
	}
	return err
}
