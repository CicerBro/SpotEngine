package commands

import (
	"context"
	"flag"
	"fmt"
	"math"
	"strconv"
	"time"

	"go.laravel.com/console"
	"go.laravel.com/date"

	"app/retrieval"
	"app/services"
)

type Retrieve struct {
	options retrieval.RetrieveOptions
}

func (*Retrieve) Name() string        { return "spot:retrieve" }
func (*Retrieve) Description() string { return "Retrieve new spots or backfill older Usenet articles" }

func (command *Retrieve) Flags(flags *flag.FlagSet) {
	batchSizeFlag(flags, &command.options.BatchSize)
	flags.BoolVar(&command.options.ReplayModeration, "replay-moderation", false, "Replay moderation from previously scanned articles without moving checkpoints")
	flags.BoolVar(&command.options.InitialScan, "initial-scan", false, "Store overviews and defer HEAD requests to enrichment")
	flags.BoolVar(&command.options.Backfill, "backfill", false, "Resume scanning older articles")
	flags.BoolVar(&command.options.ResetBackfill, "reset-backfill", false, "Restart backfill from the initial scan boundary")
	flags.Int64Var(&command.options.Limit, "limit", 0, "Maximum article numbers to scan this run (0 uses the full available range)")
}

func (command *Retrieve) Run(ctx context.Context, c *console.Console) error {
	c.Info("Checking available article ranges...")
	display := batchDisplay{console: c, start: date.Now(ctx), unit: "articles"}
	options := command.options
	options.Connections = display.connections
	options.Progress = func(p retrieval.ScanProgress) {
		detail := fmt.Sprintf("%d left to backfill", p.BackfillRemaining)
		if options.ReplayModeration {
			detail = "Replaying moderation"
		}
		display.update(ctx, fmt.Sprintf("Articles %d-%d", p.First, p.Last), p.Processed, p.Total, detail)
	}
	if c.Verbosity >= console.Verbose {
		options.Timing = func(t retrieval.ScanTiming) {
			c.Verbosef("Setup + GROUP %s (%d checks) | XOVER %s (%d workers) | Processing %s (HEAD requests %d) | DB write %s",
				t.Setup.Round(time.Millisecond), t.GroupChecks, t.XOver.Round(time.Millisecond), t.Workers,
				t.Processing.Round(time.Millisecond), t.HeadRequests, t.Write.Round(time.Millisecond))
		}
	}
	summary, err := services.From(ctx).Retrieval.Retrieve(ctx, options)
	display.finish(ctx, "Scan", summary, err)
	printRetrievalSummary(c, "Retrieval", summary, err)
	if summary.BackfillRemaining != nil {
		c.Infof("History left to backfill: %d article numbers.", *summary.BackfillRemaining)
	}
	return err
}

func batchSizeFlag(flags *flag.FlagSet, size *int) {
	flags.Func("batch-size", "Items per committed batch (overrides the configured batch size)", func(value string) error {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 {
			return fmt.Errorf("batch size must be a positive integer")
		}
		*size = n
		return nil
	})
}

type batchDisplay struct {
	console   *console.Console
	start     time.Time
	unit      string
	limit     int
	bar       *console.Progress
	total     int64
	processed int64
	speed     string
}

func (d *batchDisplay) connections(limit int, pipelining bool) {
	if limit == d.limit {
		return
	}
	d.limit = limit
	state := "off"
	if pipelining {
		state = "on"
	}
	d.console.Infof("NNTP connection limit %d | HEAD pipelining %s", limit, state)
}

func (d *batchDisplay) update(ctx context.Context, label string, processed, total int64, detail string) {
	if d.bar == nil || d.total != total {
		if d.bar != nil {
			d.bar.Cancel("Updating the total for this run.")
		}
		d.bar = d.console.Progress(int(total), label)
		d.total = total
		d.bar.Advance(int(d.processed))
	} else if processed == d.processed {
		d.bar.Message(label)
	}

	speed, eta := batchTiming(processed, total, date.Now(ctx).Sub(d.start), d.unit)
	d.speed = speed
	hint := fmt.Sprintf("%s | ETA %s | %s", speed, eta, detail)
	if processed > d.processed {
		d.bar.Advance(int(processed - d.processed))
		d.processed = processed
		d.console.Verbosef("%s | %d/%d processed | %s", label, processed, total, hint)
	}
	d.bar.Hint(hint)
}

func (d *batchDisplay) finish(ctx context.Context, operation string, summary retrieval.Summary, err error) {
	if d.bar == nil {
		return
	}
	switch {
	case ctx.Err() != nil || summary.Deferred:
		d.bar.Cancel(operation + " paused.")
	case err != nil:
		d.bar.Fail(operation + " failed.")
	default:
		d.bar.Finish(operation + " complete at " + d.speed + ".")
	}
}

func batchTiming(processed, total int64, elapsed time.Duration, unit string) (string, string) {
	if processed == 0 || elapsed <= 0 {
		return "-- " + unit + "/s", "pending"
	}
	rate := float64(processed) / elapsed.Seconds()
	seconds := math.Ceil(float64(total-processed) / rate)
	return fmt.Sprintf("%.1f %s/s", rate, unit), (time.Duration(seconds) * time.Second).String()
}

type Enrich struct {
	options retrieval.EnrichOptions
}

func (*Enrich) Name() string        { return "spot:enrich" }
func (*Enrich) Description() string { return "Enrich pending spots and retry due failures" }

func (command *Enrich) Flags(flags *flag.FlagSet) {
	batchSizeFlag(flags, &command.options.BatchSize)
	flags.BoolVar(&command.options.ModerationOnly, "moderation-only", false, "Only enrich eligible spots awaiting moderation")
	flags.BoolVar(&command.options.RetryFailed, "retry-failed", false, "Include spots that exhausted their automatic retries")
	flags.IntVar(&command.options.Limit, "limit", 0, "Maximum spots to attempt (0 drains the eligible queue)")
	flags.BoolVar(&command.options.Scheduled, "scheduled", false, "Use the configured scheduled enrichment limit unless --limit is set")
}

func (command *Enrich) Run(ctx context.Context, c *console.Console) error {
	c.Info("Checking spots eligible for enrichment...")
	display := batchDisplay{console: c, start: date.Now(ctx), unit: "spots"}
	options := command.options
	options.Connections = display.connections
	var remaining int64
	options.Progress = func(p retrieval.EnrichProgress) {
		remaining = max(0, p.Eligible-p.Processed)
		display.update(ctx, fmt.Sprintf("Spots %d-%d", p.First, p.Last), p.Processed, p.Total,
			fmt.Sprintf("%d enriched | ~%d left in queue", p.Enriched, remaining))
	}
	if c.Verbosity >= console.Verbose {
		options.Timing = func(t retrieval.EnrichTiming) {
			c.Verbosef("Select %s | HEAD %s | Processing + fallback %s | DB write %s",
				t.Selection.Round(time.Millisecond), t.Heads.Round(time.Millisecond),
				t.Processing.Round(time.Millisecond), t.Write.Round(time.Millisecond))
		}
	}
	summary, err := services.From(ctx).Retrieval.Enrich(ctx, options)
	display.finish(ctx, "Enrichment", summary, err)
	printRetrievalSummary(c, "Enrichment", summary, err)
	if display.bar != nil {
		c.Infof("Estimated eligible spots left in queue: %d.", remaining)
	} else if err == nil && !summary.Skipped && !summary.Deferred {
		c.Info("No eligible spots. No NNTP connections used.")
	}
	return err
}

func printRetrievalSummary(c *console.Console, operation string, summary retrieval.Summary, err error) {
	switch {
	case summary.Skipped:
		c.Infof("%s is already running.", operation)
	case summary.Deferred:
		c.Warnf("%s deferred while provider capacity is unavailable.", operation)
	case err == nil || summary.Processed > 0:
		c.Infof("%s committed %d items processed, %d added, %d enriched, %d rejected and %d deleted.",
			operation, summary.Processed, summary.Added, summary.Enriched, summary.Rejected, summary.Deleted)
		if summary.Lag != nil {
			c.Infof("Forward retrieval lag is %d articles.", *summary.Lag)
		}
	}
}
