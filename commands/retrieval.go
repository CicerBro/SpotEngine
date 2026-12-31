package commands

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"time"

	"go.laravel.com/console"
	"go.laravel.com/date"

	"app/nntp"
	"app/retrieval"
	"app/services"
)

type Retrieve struct {
	options retrieval.RetrieveOptions
}

func (*Retrieve) Name() string        { return "spot:retrieve" }
func (*Retrieve) Description() string { return "Retrieve new spots or backfill older Usenet articles" }

func (command *Retrieve) Flags(flags *flag.FlagSet) {
	scanFlags(flags, &command.options)
	flags.BoolVar(&command.options.ResetBackfill, "reset-backfill", false, "Restart backfill from the initial scan boundary")
	flags.BoolVar(&command.options.ReplayModeration, "replay-moderation", false, "Replay moderation from previously scanned articles without moving checkpoints")
	flags.BoolVar(&command.options.InitialScan, "initial-scan", false, "Store overviews and defer HEAD requests to enrichment")
}

func (command *Retrieve) Run(ctx context.Context, c *console.Console) error {
	return runRetrieval(ctx, c, command.options)
}

type RetrieveReports struct {
	options retrieval.RetrieveOptions
}

func (*RetrieveReports) Name() string { return "spot:retrieve-reports" }
func (*RetrieveReports) Description() string {
	return "Retrieve new reports and backfill available report history"
}

func (command *RetrieveReports) Flags(flags *flag.FlagSet) {
	scanFlags(flags, &command.options)
}

func (command *RetrieveReports) Run(ctx context.Context, c *console.Console) error {
	options := command.options
	options.Reports = true
	return runRetrieval(ctx, c, options)
}

func scanFlags(flags *flag.FlagSet, options *retrieval.RetrieveOptions) {
	batchSizeFlag(flags, &options.BatchSize)
	flags.BoolVar(&options.Backfill, "backfill", false, "Only scan older articles")
	flags.Int64Var(&options.Limit, "limit", 0, "Maximum article numbers to scan this run (0 uses the full available range)")
}

func runRetrieval(ctx context.Context, c *console.Console, options retrieval.RetrieveOptions) error {
	c.Info("Checking available article ranges...")
	display := newBatchDisplay(c, "articles", date.Now(ctx))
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
			stage := display.stageTimes(t.Setup, t.XOver, t.Processing, t.Write)
			c.Verbosef("Setup + GROUP %s (%d checks) | XOVER %s (%d workers) | Processing %s (HEAD requests %d) | DB write %s",
				stage[0], t.GroupChecks, stage[1], t.Workers, stage[2], t.HeadRequests, stage[3])
		}
	}
	summary, err := services.From(ctx).Retrieval.Retrieve(ctx, options)
	display.finish(ctx, "Scan", summary, err)
	operation := "Retrieval"
	if options.Reports {
		operation = "Report retrieval"
	}
	printRetrievalSummary(c, operation, summary, err)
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
	paint     func(console.Tone, string) string
	start     time.Time
	unit      string
	limit     int
	depth     int
	bar       *console.Progress
	total     int64
	processed int64
	speed     string
}

func newBatchDisplay(c *console.Console, unit string, start time.Time) *batchDisplay {
	// Paint detects stdout, but progress and verbose messages both go to stderr.
	status := console.New(nil, c.Stderr(), c.Stderr())
	return &batchDisplay{console: c, paint: status.Paint, start: start, unit: unit}
}

func (d *batchDisplay) stageTimes(times ...time.Duration) []string {
	longest := slices.Max(times)
	values := make([]string, len(times))
	for i, elapsed := range times {
		tone := console.Muted
		if elapsed == longest && elapsed > 0 {
			tone = console.Accent
		}
		values[i] = d.paint(tone, elapsed.Round(time.Millisecond).String())
	}
	return values
}

func (d *batchDisplay) warningCount(count int) string {
	if count == 0 {
		return d.paint(console.Muted, "0")
	}
	return d.paint(console.Warning, strconv.Itoa(count))
}

func (d *batchDisplay) connections(limit, pipelineDepth int) {
	if limit == d.limit && pipelineDepth == d.depth {
		return
	}
	d.limit, d.depth = limit, pipelineDepth
	state := "off"
	if pipelineDepth > 0 {
		state = fmt.Sprintf("on (depth %d)", pipelineDepth)
	}
	d.console.Infof("NNTP connection limit %s | HEAD pipelining %s",
		d.paint(console.Accent, strconv.Itoa(limit)), d.paint(console.Info, state))
}

func (d *batchDisplay) headStatus(p retrieval.HeadProgress) string {
	tone := console.Success
	if p.Open < p.Limit {
		tone = console.Warning
	}
	return fmt.Sprintf("HEAD %s in %s | NNTP connections: %s, %s opening, limit %d",
		d.paint(console.Accent, fmt.Sprintf("%d/%d", p.Completed, p.Total)),
		d.paint(console.Muted, p.Elapsed.Round(time.Second).String()),
		d.paint(tone, fmt.Sprintf("%d open", p.Open)), d.warningCount(p.Opening), p.Limit)
}

func (d *batchDisplay) update(ctx context.Context, label string, processed, total int64, detail string) {
	label = d.paint(console.Accent, label)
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
	if processed > 0 {
		speed = d.paint(console.Success, speed)
		eta = d.paint(console.Info, eta)
	}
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
		d.bar.Cancel(d.paint(console.Warning, operation+" paused."))
	case err != nil:
		d.bar.Fail(d.paint(console.Error, operation+" failed."))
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

func (*Enrich) Name() string         { return "spot:enrich" }
func (*Enrich) Description() string  { return "Enrich pending spots and retry due failures" }
func (*Enrich) Signals() []os.Signal { return console.ShutdownSignals() }

const enrichDrainTimeout = 15 * time.Second

func watchEnrichSignals(ctx context.Context, c *console.Console, stop chan<- struct{}, abort context.CancelFunc) {
	select {
	case <-ctx.Done():
		return
	case <-c.Signals:
		close(stop)
		c.Warn("Finishing in-flight HEAD requests and sending QUIT. Press Ctrl+C again to force a stop.")
	}
	timer := time.NewTimer(enrichDrainTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-c.Signals:
		c.Warn("Forcing shutdown. Closing remaining connections.")
	case <-timer.C:
		c.Warnf("Shutdown timed out after %s. Closing remaining connections.", enrichDrainTimeout)
	}
	abort()
}

func (command *Enrich) Flags(flags *flag.FlagSet) {
	batchSizeFlag(flags, &command.options.BatchSize)
	flags.BoolVar(&command.options.ModerationOnly, "moderation-only", false, "Only enrich eligible spots awaiting moderation")
	flags.BoolVar(&command.options.RetryFailed, "retry-failed", false, "Include spots that exhausted their automatic retries")
	flags.IntVar(&command.options.Limit, "limit", 0, "Maximum spots to attempt (0 drains the eligible queue)")
	flags.BoolVar(&command.options.Scheduled, "scheduled", false, "Use the configured scheduled enrichment limit unless --limit is set")
}

func (command *Enrich) Run(ctx context.Context, c *console.Console) error {
	c.Info("Checking spots eligible for enrichment...")
	display := newBatchDisplay(c, "spots", date.Now(ctx))
	options := command.options
	options.Connections = display.connections
	var remaining int64
	options.Progress = func(p retrieval.EnrichProgress) {
		if p.Processed == 0 {
			c.Infof("Eligible: %d | Planned: %d | Fetching HEADs for spots %s", p.Eligible, p.Total,
				display.paint(console.Accent, fmt.Sprintf("%d-%d", p.First, p.Last)))
		}
		if p.LoginTimeouts+p.SetupTimeouts+p.QuotaRefusals > 0 {
			c.Warnf("NNTP login timeouts: %s | Other setup timeouts: %s | Provider quota refusals: %s | %s",
				display.warningCount(p.LoginTimeouts), display.warningCount(p.SetupTimeouts), display.warningCount(p.QuotaRefusals),
				display.paint(console.Success, "Batch committed."))
		}
		remaining = max(0, p.Eligible-p.Processed)
		display.update(ctx, fmt.Sprintf("Spots %d-%d", p.First, p.Last), p.Processed, p.Total,
			fmt.Sprintf("%s | ~%d left in queue", display.paint(console.Success, fmt.Sprintf("%d enriched", p.Enriched)), remaining))
	}
	if c.Verbosity >= console.Verbose {
		options.Timing = func(t retrieval.EnrichTiming) {
			stage := display.stageTimes(t.Selection, t.Heads, t.Processing, t.Write)
			detail := fmt.Sprintf("%s, %d open", display.paint(console.Success, fmt.Sprintf("%.1f/s", t.HeadRate)), t.Open)
			if t.AutoDepth > 0 {
				detail += ", " + display.paint(console.Info, fmt.Sprintf("auto depth %d", t.AutoDepth))
				if !t.Stable {
					detail += display.paint(console.Muted, ", pool changed, sample skipped")
				}
			}
			c.Verbosef("Select %s | HEAD %s (%s) | Processing + fallback %s | DB write %s",
				stage[0], stage[1], detail, stage[2], stage[3])
			if t.SelectedDepth > 0 {
				c.Verbosef("Selected HEAD depth %s at %s (median).", display.paint(console.Info, strconv.Itoa(t.SelectedDepth)),
					display.paint(console.Success, fmt.Sprintf("%.1f HEADs/s", t.SelectedRate)))
			}
		}
	}
	options.Waiting = func(p retrieval.HeadProgress) {
		status := display.headStatus(p)
		if display.processed == 0 || p.Opening > 0 || p.Open < p.Limit || p.Limit != display.limit {
			display.bar.Hint(status)
			c.Verbose(status)
		} else {
			c.VeryVerbose(status)
		}
	}
	runCtx, abort := context.WithCancel(ctx)
	defer abort()
	stop := make(chan struct{})
	options.Stop = stop
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		watchEnrichSignals(runCtx, c, stop, abort)
	}()
	summary, err := services.From(ctx).Retrieval.Enrich(runCtx, options)
	abort()
	<-watched
	select {
	case <-stop:
		err = console.Exit(130)
		ctx = runCtx
	default:
	}
	display.finish(ctx, "Enrichment", summary, err)
	printRetrievalSummary(c, "Enrichment", summary, err)
	if display.bar != nil {
		c.Infof("Estimated eligible spots left in queue: %d.", remaining)
	} else if err == nil && !summary.Skipped && !summary.Deferred {
		c.Info("No eligible spots. No NNTP connections used.")
	}
	if ctx.Err() == nil && errors.Is(err, nntp.ErrLoginTimeout) {
		c.Warn("Provider login timed out. Check the provider's connection limit and other active clients. Try a lower NNTP_CONNECTIONS or a longer NNTP_TIMEOUT.")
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
