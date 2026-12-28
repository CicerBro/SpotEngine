package commands

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"time"

	"go.laravel.com/console"
	"go.laravel.com/db"

	"app/services"
	"app/spots"
)

type ImportLists struct {
	blacklistURL string
	whitelistURL string
}

func (*ImportLists) Name() string { return "spot:import-lists" }

func (*ImportLists) Description() string {
	return "Import Spotweb poster-key allowlists and blocklists"
}

func (cmd *ImportLists) Flags(flags *flag.FlagSet) {
	flags.StringVar(&cmd.blacklistURL, "blacklist-url", "", "Override the Spotweb blacklist XML URL")
	flags.StringVar(&cmd.whitelistURL, "whitelist-url", "", "Override the Spotweb whitelist XML URL")
}

func (cmd *ImportLists) Run(ctx context.Context, c *console.Console) error {
	config := services.From(ctx)
	blacklistURL, whitelistURL := cmd.blacklistURL, cmd.whitelistURL
	if blacklistURL == "" {
		blacklistURL = config.BlacklistURL
	}
	if whitelistURL == "" {
		whitelistURL = config.WhitelistURL
	}

	type fetchedList struct {
		kind   spots.ListKind
		source string
		list   spots.PosterList
	}
	lists := []fetchedList{{kind: spots.Blacklist, source: blacklistURL}, {kind: spots.Whitelist, source: whitelistURL}}
	var ready []fetchedList
	var failures error
	client := &http.Client{Timeout: 30 * time.Second}
	for _, source := range lists {
		list, err := spots.FetchList(ctx, client, source.source)
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("import %s: %w", source.kind, err))
			continue
		}
		source.list = list
		ready = append(ready, source)
	}
	if len(ready) == 0 {
		return failures
	}

	counts := make([]spots.ImportCounts, len(ready))
	err := db.Transaction(ctx, func(ctx context.Context) error {
		for i, source := range ready {
			result, err := spots.ImportList(ctx, db.From(ctx), source.kind, source.list)
			if err != nil {
				return fmt.Errorf("import %s: %w", source.kind, err)
			}
			counts[i] = result
		}
		return nil
	})
	if err != nil {
		return errors.Join(failures, err)
	}

	for i, source := range ready {
		result := counts[i]
		c.Successf("%s processed %d keys, imported %d and skipped %d.", source.kind, result.Total, result.Imported, result.Skipped)
	}
	if ready[0].kind == spots.Blacklist {
		removed, err := removeListedSpots(ctx, config.Downloads.Evict)
		c.Successf("Removed %d blocked spots.", removed)
		return errors.Join(failures, err)
	}
	return failures
}

func removeListedSpots(ctx context.Context, evict func(string) error) (int, error) {
	const batchSize = 500
	var afterID int64
	var removed int
	var failures error
	for {
		batch, err := db.TransactionValue(ctx, func(ctx context.Context) (spots.ListRemovalBatch, error) {
			return spots.RemoveListedSpots(ctx, db.From(ctx), afterID, batchSize)
		})
		if err != nil {
			return removed, errors.Join(failures, fmt.Errorf("remove blocked spots: %w", err))
		}
		if batch.LastID == 0 {
			return removed, failures
		}
		removed += len(batch.PublicIDs)
		afterID = batch.LastID
		err = db.AfterCommit(ctx, func(context.Context) error {
			var failures error
			for _, publicID := range batch.PublicIDs {
				failures = errors.Join(failures, evict(publicID))
			}
			return failures
		})
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("evict blocked spot cache files: %w", err))
		}
	}
}
