package retrieval

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"go.laravel.com/date"

	"app/nntp"
	"app/spotnet"
	"app/spots"
	"app/support/cooldown"
	"app/support/settings"
	"app/support/usenet"
)

const (
	defaultInitialArticles   = 10_000
	defaultBatchSize         = 500
	defaultOverviewBatchSize = 4_500
	defaultEnrichLimit       = 5_000
	defaultRetryLimit        = 1_000
)

var errCoverage = errors.New("provider cannot cover the next uncommitted range")

type Config struct {
	InitialArticles   int64
	BatchSize         int
	OverviewBatchSize int
	EnrichLimit       int
	RetryLimit        int
	RunRetentionDays  int
	Parser            spotnet.Parser
	Evict             func(publicID string) error
}

type Service struct {
	providers *usenet.Manager
	config    Config
	inFlight  map[string]*enrichmentCall
	failed    *cooldown.Set
	mu        sync.Mutex
}

func (config Config) WithDefaults() Config {
	if config.InitialArticles < 1 {
		config.InitialArticles = defaultInitialArticles
	}
	if config.OverviewBatchSize < 1 {
		config.OverviewBatchSize = config.BatchSize
		if config.OverviewBatchSize < 1 {
			config.OverviewBatchSize = defaultOverviewBatchSize
		}
	}
	if config.BatchSize < 1 {
		config.BatchSize = defaultBatchSize
	}
	if config.EnrichLimit < 1 {
		config.EnrichLimit = defaultEnrichLimit
	}
	if config.RetryLimit < 1 {
		config.RetryLimit = defaultRetryLimit
	}
	if config.RunRetentionDays < 1 {
		config.RunRetentionDays = 90
	}
	return config
}

func New(manager *usenet.Manager, config Config) *Service {
	return &Service{
		providers: manager, config: config.WithDefaults(),
		inFlight: make(map[string]*enrichmentCall), failed: cooldown.New(time.Minute),
	}
}

type Summary struct {
	Skipped           bool
	Deferred          bool
	Processed         int64
	Added             int64
	Enriched          int64
	Rejected          int64
	Deleted           int64
	Lag               *int64
	BackfillRemaining *int64
}

type RetrieveOptions struct {
	Reports          bool
	BatchSize        int
	InitialScan      bool
	Backfill         bool
	ResetBackfill    bool
	ReplayModeration bool
	Limit            int64
	Progress         func(ScanProgress)
	Connections      func(limit, pipelineDepth int)
	Timing           func(ScanTiming)
}

type ScanTiming struct {
	GroupChecks                     int
	Workers, HeadRequests           int
	Setup, XOver, Processing, Write time.Duration
}

// ScanProgress reports the active range when it reaches the writer and again after commit.
// Counts refer to article numbers, including gaps in the provider's overview.
type ScanProgress struct {
	First, Last       int64
	Processed, Total  int64
	BackfillRemaining int64
}

type EnrichOptions struct {
	// Closing Stop drains outstanding HEAD replies. Canceling ctx aborts I/O.
	Stop           <-chan struct{}
	BatchSize      int
	Scheduled      bool
	RetryFailed    bool
	ModerationOnly bool
	Limit          int
	Progress       func(EnrichProgress)
	Waiting        func(HeadProgress)
	Connections    func(limit, pipelineDepth int)
	Timing         func(EnrichTiming)
}

type HeadProgress struct {
	Open, Opening, Limit int
	Completed, Total     int64
	Elapsed              time.Duration
}

type EnrichTiming struct {
	Stable                              bool
	Selection, Heads, Processing, Write time.Duration
	Open, AutoDepth, SelectedDepth      int
	HeadRate, SelectedRate              float64
}

// First and Last are positions in this run. Eligible is the queue size at startup.
type EnrichProgress struct {
	First, Last                                 int64
	Processed, Total                            int64
	Enriched, Eligible                          int64
	LoginTimeouts, SetupTimeouts, QuotaRefusals int
}

func (s *Service) Retrieve(ctx context.Context, options RetrieveOptions) (Summary, error) {
	if options.ReplayModeration && (options.InitialScan || options.manualBackfill()) {
		return Summary{}, errors.New("moderation replay cannot be combined with initial scan or backfill")
	}
	if options.BatchSize < 0 {
		return Summary{}, errors.New("batch size must be positive")
	}
	if options.Limit < 0 {
		return Summary{}, errors.New("retrieval limit must be positive")
	}
	command, name := usenet.Retrieve, "retrieve"
	if options.Reports {
		if options.ResetBackfill {
			return Summary{}, errors.New("resetting report history would count reports twice")
		}
		if options.ReplayModeration {
			return Summary{}, errors.New("reports cannot be combined with moderation replay")
		}
		command, name = usenet.Reports, "reports"
		options.InitialScan = true
	}
	return s.run(ctx, command, name, func(ctx context.Context, run *commandRun) error {
		return s.retrieve(ctx, run, options)
	})
}

func (s *Service) Enrich(ctx context.Context, options EnrichOptions) (Summary, error) {
	if options.BatchSize < 0 {
		return Summary{}, errors.New("batch size must be positive")
	}
	if options.Limit < 0 {
		return Summary{}, errors.New("enrichment limit must be positive")
	}
	return s.run(ctx, usenet.Enrich, "enrich", func(ctx context.Context, run *commandRun) error {
		return s.enrich(ctx, run, options)
	})
}

func (s *Service) run(ctx context.Context, command usenet.Command, name string, work func(context.Context, *commandRun) error) (summary Summary, err error) {
	if s.providers == nil || s.providers.Primary() == "" {
		return summary, errors.New("NNTP primary provider is not configured")
	}
	group := s.providers.Group()
	if command == usenet.Reports {
		if strings.EqualFold(s.providers.ReportGroup(), group) {
			return summary, errors.New("NNTP report and spot groups must be different")
		}
		group = s.providers.ReportGroup()
	}
	if command == usenet.Retrieve && group == "" {
		return summary, errors.New("NNTP spots group is not configured")
	}
	overrides, err := settings.Load(ctx)
	if err != nil {
		return summary, err
	}
	session, err := s.providers.AcquireCommand(ctx, command)
	if errors.Is(err, usenet.ErrBusy) {
		summary.Skipped = true
		return summary, nil
	}
	if err != nil {
		return summary, fmt.Errorf("acquire %s lock: %w", name, err)
	}
	defer func() { err = errors.Join(err, session.Close()) }()

	runCtx := session.Context()
	run := &commandRun{command: command, conn: session.Conn(), provider: s.providers.Primary(), group: group, config: s.config}
	run.config.BatchSize = settings.Or(overrides.BatchSize, s.config.BatchSize)
	run.config.OverviewBatchSize = settings.Or(overrides.OverviewBatchSize, s.config.OverviewBatchSize)
	run.config.EnrichLimit = settings.Or(overrides.EnrichLimit, s.config.EnrichLimit)
	run.config.RetryLimit = settings.Or(overrides.RetryLimit, s.config.RetryLimit)
	if err := run.start(runCtx, name); err != nil {
		return summary, fmt.Errorf("record %s start: %w", name, err)
	}

	workErr := work(runCtx, run)
	outcome := "success"
	switch {
	case runCtx.Err() != nil:
		outcome = "interrupted"
		cause := context.Cause(runCtx)
		if !errors.Is(workErr, cause) {
			workErr = errors.Join(workErr, cause)
		}
	case errors.Is(workErr, context.Canceled):
		outcome = "interrupted"
	case errors.Is(workErr, usenet.ErrCapacity), errors.Is(workErr, nntp.ErrQuota):
		outcome = "deferred"
		run.summary.Deferred = true
		workErr = nil
	case workErr != nil:
		outcome = "failed"
	}
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(runCtx), 5*time.Second)
	defer cancel()
	finishErr := run.finish(finishCtx, outcome)
	return run.summary, errors.Join(workErr, finishErr)
}

func (s *Service) evict(stats batchStats) {
	if s.config.Evict == nil {
		return
	}
	for _, publicID := range stats.evicted {
		if err := s.config.Evict(publicID); err != nil {
			slog.Warn("Failed to evict spot cache", "public_id", publicID)
		}
	}
}

func (s *Service) parser(ctx context.Context) spotnet.Parser {
	parser := s.config.Parser
	if parser.Now == nil {
		now := date.Now(ctx)
		parser.Now = func() time.Time { return now }
	}
	return parser
}

func applyResult(ctx context.Context, q spots.Queryer, original spots.Spot, result spots.Result) (spots.Change, error) {
	change, err := spots.Apply(ctx, q, original, result)
	if err != nil || !change.Stale || result.Reason != "" || result.State != spots.Enriched {
		return change, err
	}
	latest, err := spots.GetByMessageID(ctx, q, original.MessageID)
	if errors.Is(err, sql.ErrNoRows) {
		return change, nil
	}
	if err != nil {
		return change, err
	}
	// Only a success can replace a stale timeout, and only for the same source.
	if latest.ID != original.ID || latest.EnrichmentState == spots.Enriched || !latest.SourceMatches(original) {
		return change, nil
	}
	return spots.Apply(ctx, q, latest, result)
}
