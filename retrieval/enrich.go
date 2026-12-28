package retrieval

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"

	"app/nntp"
	"app/spots"
	"app/support/usenet"
)

var ErrEnrichmentUnavailable = errors.New("spot enrichment is temporarily unavailable")

type enrichmentCall struct {
	cancel  context.CancelFunc
	done    chan struct{}
	waiters int
	spot    spots.Spot
	err     error
}

func (s *Service) enrich(ctx context.Context, run *commandRun, options EnrichOptions) error {
	if options.BatchSize == 0 {
		options.BatchSize = run.config.BatchSize
	}
	limit := options.Limit
	if options.Scheduled && limit == 0 {
		limit = run.config.EnrichLimit
	}
	retriesLeft := run.config.RetryLimit
	var skipped []int64
	eligibleAt := date.Now(ctx)
	var progress EnrichProgress
	var tuner headTuner
	var outage error
	if options.Progress != nil {
		ready, due, err := spots.CountEligible(ctx, run.conn, options.RetryFailed, options.ModerationOnly, eligibleAt)
		if err != nil {
			return fmt.Errorf("count eligible spots: %w", err)
		}
		progress.Eligible = ready + due
		progress.Total = ready + min(due, int64(retriesLeft))
		if limit > 0 {
			progress.Total = min(int64(limit), progress.Total)
		}
	}

	nextBatch := func(inFlight []spots.Spot) (*enrichmentBatch, error) {
		if stopping(options.Stop) {
			return nil, context.Canceled
		}
		selected := run.summary.Processed + int64(len(inFlight))
		width := options.BatchSize
		if limit > 0 {
			width = min(width, limit-int(selected))
			if width <= 0 {
				return nil, nil
			}
		}
		started := date.Now(ctx)
		// Committed successes leave the queue. Only exclude outstanding or still eligible IDs.
		excluded := skipped
		for _, candidate := range inFlight {
			excluded = append(excluded, candidate.ID)
		}
		candidates, err := enrichmentCandidates(ctx, run.conn, width, retriesLeft, options, eligibleAt, selected, excluded)
		if err != nil {
			return nil, fmt.Errorf("select enrichment candidates: %w", err)
		}
		if len(candidates) == 0 {
			return nil, nil
		}
		for _, candidate := range candidates {
			if candidate.EnrichmentState == spots.Retryable {
				retriesLeft--
			}
		}
		return &enrichmentBatch{
			candidates: candidates, width: width, tuner: &tuner, stop: options.Stop,
			timing: EnrichTiming{Selection: date.Now(ctx).Sub(started)},
		}, nil
	}

	batch, err := nextBatch(nil)
	if err != nil || batch == nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer func() {
		// During shutdown a prefetch may still be reading its last window.
		defer cancel()
		if batch != nil {
			if !stopping(options.Stop) {
				cancel()
			}
			<-batch.done
		}
	}()
	batch.start(ctx, s)
	for batch != nil {
		current := batch
		count := int64(len(current.candidates))
		if options.Progress != nil {
			progress.First = run.summary.Processed + 1
			progress.Last = run.summary.Processed + count
			// Retrieval and on-demand enrichment can change the queue between batches.
			progress.Total = max(progress.Total, progress.Last)
			if len(current.candidates) < current.width {
				progress.Total = progress.Last
			}
			options.Progress(progress)
		}
		if err := <-current.ready; err != nil {
			return err
		}
		if options.Connections != nil {
			options.Connections(current.primary.Size(), current.depth)
		}

		// Select on the writer's session during HEAD I/O. Only one batch may run ahead.
		next, selectErr := nextBatch(current.candidates)
		current.wait(ctx, options.Waiting)
		if stopping(options.Stop) {
			return context.Canceled
		}
		batch = nil
		if next != nil && current.err == nil {
			batch = next
			batch.start(ctx, s)
		}
		started := date.Now(ctx)
		results, headErr := current.results(ctx, s, usenet.Enrich)
		if stopping(options.Stop) {
			return context.Canceled
		}
		settled := int64(0)
		for _, result := range results {
			if !result.Unresolved() {
				settled++
			}
		}
		if headErr != nil {
			outcome := "partly committed"
			if settled == 0 {
				outcome = "not committed"
			}
			headErr = fmt.Errorf("spots %d-%d %s (%d/%d HEADs completed in %s): %w",
				run.summary.Processed+1, run.summary.Processed+count, outcome, current.completed.Load(), count,
				current.timing.Heads.Round(time.Millisecond), headErr)
			if settled == 0 {
				return headErr
			}
		}
		writeStarted := date.Now(ctx)
		stats, unresolved, err := run.writeEnrichment(ctx, current.candidates, results)
		if err != nil {
			return fmt.Errorf("commit enrichment batch: %w", err)
		}
		current.timing.Processing = writeStarted.Sub(started)
		current.timing.Write = date.Now(ctx).Sub(writeStarted)
		s.evict(stats)
		run.committed(settled, stats)
		if headErr != nil && !errors.Is(headErr, errKnownMissing) {
			return headErr
		}
		outage = cmp.Or(outage, headErr)
		skipped = append(skipped, unresolved...)
		if batch == nil && selectErr == nil && limit == 0 {
			// New spots may have arrived after the last prefetch saw an empty queue.
			batch, selectErr = nextBatch(nil)
			if batch != nil {
				batch.start(ctx, s)
			}
		}
		if options.Progress != nil {
			if batch == nil && selectErr == nil {
				progress.Total = run.summary.Processed
			}
			progress.Processed = run.summary.Processed
			progress.Enriched = run.summary.Enriched
			committed := progress
			committed.LoginTimeouts = current.primary.LoginTimeouts()
			committed.SetupTimeouts = current.primary.SetupTimeouts()
			committed.QuotaRefusals = current.primary.QuotaRefusals()
			options.Progress(committed)
		}
		if options.Timing != nil {
			options.Timing(current.timing)
		}
		if stopping(options.Stop) {
			return context.Canceled
		}
		if selectErr != nil {
			return selectErr
		}
	}
	return outage
}

func (run *commandRun) writeEnrichment(ctx context.Context, candidates []spots.Spot, results []spots.Result) (batchStats, []int64, error) {
	var stats batchStats
	var unresolved []int64
	err := run.transaction(ctx, func(tx *sql.Tx) error {
		ids := make([]string, len(candidates))
		for index, candidate := range candidates {
			ids[index] = candidate.MessageID
		}
		if err := spots.LockMessages(ctx, tx, ids); err != nil {
			return err
		}
		enriched, err := spots.ApplyLockedEnrichments(ctx, tx, candidates, results)
		if err != nil {
			return err
		}
		stats.enriched += int64(len(enriched))
		for index, candidate := range candidates {
			if enriched[candidate.MessageID] {
				continue
			}
			if results[index].Unresolved() {
				unresolved = append(unresolved, candidate.ID)
				continue
			}
			change, err := applyResult(ctx, tx, candidate, results[index])
			if err != nil {
				return err
			}
			stats.add(change)
			// A stale result or an exhausted retry under --retry-failed may still match the query.
			if change.Stale || results[index].State == spots.Retryable && candidate.EnrichmentAttempts+1 >= spots.MaxAttempts {
				unresolved = append(unresolved, candidate.ID)
			}
		}
		return run.record(ctx, tx, stats)
	})
	return stats, unresolved, err
}

func enrichmentCandidates(ctx context.Context, q spots.Queryer, width, retriesLeft int, options EnrichOptions, eligibleAt time.Time, selected int64, attempted []int64) ([]spots.Spot, error) {
	quota := candidateQuota(width, retriesLeft, options.RetryFailed, eligibleAt.Unix()/300+selected)
	quota.ModerationOnly = options.ModerationOnly
	quota.Now = eligibleAt
	quota.ExcludeIDs = attempted
	candidates, err := spots.EnrichmentCandidates(ctx, q, quota)
	if err != nil || len(candidates) == width {
		return candidates, err
	}

	// A queue that has no eligible rows lends its batch space to the other queues.
	unused := width - len(candidates)
	excluded := make([]int64, 0, len(attempted)+len(candidates))
	excluded = append(excluded, attempted...)
	for _, candidate := range candidates {
		excluded = append(excluded, candidate.ID)
		if candidate.EnrichmentState == spots.Retryable {
			retriesLeft--
		}
	}
	additional := spots.Candidates{
		ModerationOnly: options.ModerationOnly, Now: eligibleAt, PendingLimit: unused, RetryLimit: min(unused, retriesLeft), ExcludeIDs: excluded,
	}
	if options.RetryFailed {
		additional.FailedLimit = unused
	}
	overflow, err := spots.EnrichmentCandidates(ctx, q, additional)
	if err != nil {
		return nil, err
	}
	return append(candidates, overflow[:min(unused, len(overflow))]...), nil
}

func candidateQuota(width, retriesLeft int, retryFailed bool, rank int64) spots.Candidates {
	if width == 1 {
		switch {
		case retryFailed:
			return spots.Candidates{FailedLimit: 1}
		case retriesLeft > 0 && rank%2 == 0:
			return spots.Candidates{RetryLimit: 1}
		default:
			return spots.Candidates{PendingLimit: 1}
		}
	}
	retryQuota := min(retriesLeft, width/2)
	failedQuota := 0
	if retryFailed {
		failedQuota = max(1, width/3)
		retryQuota = min(retryQuota, width-failedQuota-1)
	}
	return spots.Candidates{PendingLimit: width - retryQuota - failedQuota, RetryLimit: retryQuota, FailedLimit: failedQuota}
}

type enrichmentBatch struct {
	stop       <-chan struct{}
	candidates []spots.Spot
	width      int
	ready      chan error
	done       chan struct{}
	primary    *usenet.Batch
	tuner      *headTuner
	depth      int
	started    time.Time
	completed  atomic.Int64
	requests   []nntp.HeadRequest
	outcomes   []headOutcome
	err        error
	timing     EnrichTiming
}

func (b *enrichmentBatch) start(ctx context.Context, s *Service) {
	b.ready, b.done = make(chan error, 1), make(chan struct{})
	b.started = date.Now(ctx)
	go func() {
		defer close(b.done)
		b.err = b.fetch(ctx, s, usenet.Enrich)
		b.timing.Heads = date.Now(ctx).Sub(b.started)
	}()
}

func (b *enrichmentBatch) wait(ctx context.Context, report func(HeadProgress)) {
	if report == nil {
		<-b.done
		return
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-b.done:
			return
		case <-ticker.C:
			connections := b.primary.Connections()
			report(HeadProgress{
				Open: connections.Open, Opening: connections.Opening, Limit: connections.Limit, Completed: b.completed.Load(),
				Total: int64(len(b.candidates)), Elapsed: date.Now(ctx).Sub(b.started),
			})
		}
	}
}

func (b *enrichmentBatch) fetch(ctx context.Context, s *Service, command usenet.Command) error {
	primary, err := s.providers.BeginBatch(ctx, command, s.providers.Primary(), "")
	var before usenet.ConnectionStats
	if err == nil {
		defer primary.Close()
		b.primary = primary
		b.depth = primary.PipelineDepth()
		if primary.AutoPipeline() {
			before = primary.Connections()
			connections := before.Open
			if connections == 0 {
				connections = primary.Size()
			}
			b.depth = b.tuner.depth(len(b.candidates), connections)
			b.timing.AutoDepth = b.depth
		}
	}
	if b.ready != nil {
		b.ready <- err
	}
	if err != nil {
		return err
	}
	b.requests = make([]nntp.HeadRequest, len(b.candidates))
	for index, candidate := range b.candidates {
		b.requests[index] = nntp.HeadRequest{MessageID: candidate.MessageID}
	}
	started := date.Now(ctx)
	b.outcomes, err = fetchHeads(ctx, primary, b.requests, headOptions{depth: b.depth, completed: &b.completed, stop: b.stop})
	elapsed := date.Now(ctx).Sub(started)
	after := primary.Connections()
	b.timing.Open = after.Open
	if elapsed > 0 {
		b.timing.HeadRate = float64(len(b.requests)) / elapsed.Seconds()
	}
	if err == nil && primary.AutoPipeline() {
		// Failed probes change the limit but do not change the sockets doing the work.
		b.timing.Stable = before.Open > 0 && before.Open == after.Open && before.Established == after.Established
		if b.timing.Stable && len(b.requests) == b.width && b.tuner.observe(elapsed) {
			b.timing.SelectedDepth = b.tuner.depths[0]
			b.timing.SelectedRate = b.tuner.bestRate
		}
	}
	return cmp.Or(err, s.checkMissing(ctx, primary, b.outcomes, b.stop))
}

// results may accompany an error with the spots that both providers could settle.
func (b *enrichmentBatch) results(ctx context.Context, s *Service, command usenet.Command) ([]spots.Result, error) {
	if b.outcomes == nil {
		return nil, b.err
	}
	fallbackErr := s.resolveMissing(ctx, command, b.requests, b.outcomes, b.stop)
	results, err := s.parseHeads(ctx, b.requests, b.outcomes)
	if err != nil {
		return nil, err
	}
	return results, cmp.Or(b.err, fallbackErr)
}

func (s *Service) EnrichOnDemand(ctx context.Context, publicID string) (spots.Spot, error) {
	spot, err := spots.ByPublicID(ctx, db.From(ctx), publicID)
	if err != nil || spot.EnrichmentState == spots.Enriched {
		return spot, err
	}
	if s.providers == nil || s.providers.Primary() == "" || s.failed.Active(publicID, date.Now(ctx)) {
		return spot, ErrEnrichmentUnavailable
	}

	s.mu.Lock()
	call := s.inFlight[publicID]
	if call == nil {
		workCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		call = &enrichmentCall{cancel: cancel, done: make(chan struct{})}
		s.inFlight[publicID] = call
		go s.finishEnrichment(workCtx, spot, call)
	}
	call.waiters++
	s.mu.Unlock()

	select {
	case <-call.done:
		return call.spot, call.err
	case <-ctx.Done():
		s.mu.Lock()
		call.waiters--
		if call.waiters == 0 && s.inFlight[publicID] == call {
			delete(s.inFlight, publicID)
			call.cancel()
		}
		s.mu.Unlock()
		return spot, ctx.Err()
	}
}

func (s *Service) finishEnrichment(ctx context.Context, original spots.Spot, call *enrichmentCall) {
	defer call.cancel()
	call.spot, call.err = s.enrichOnDemand(ctx, original)
	if errors.Is(call.err, ErrEnrichmentUnavailable) && ctx.Err() == nil &&
		!errors.Is(call.err, usenet.ErrCapacity) && !errors.Is(call.err, nntp.ErrQuota) {
		s.failed.Start(original.PublicID, date.Now(ctx))
	}
	s.mu.Lock()
	if s.inFlight[original.PublicID] == call {
		delete(s.inFlight, original.PublicID)
	}
	close(call.done)
	s.mu.Unlock()
}

func (s *Service) enrichOnDemand(ctx context.Context, original spots.Spot) (spots.Spot, error) {
	original, err := spots.ByPublicID(ctx, db.From(ctx), original.PublicID)
	if err != nil || original.EnrichmentState == spots.Enriched {
		return original, err
	}
	started := date.Now(ctx)
	batch := enrichmentBatch{candidates: []spots.Spot{original}}
	batch.err = batch.fetch(ctx, s, usenet.Web)
	results, err := batch.results(ctx, s, usenet.Web)
	// Scheduled enrichment owns the retry budget. A page view must not use it up.
	if len(results) == 0 || results[0].Unresolved() || results[0].State == spots.Retryable {
		return original, errors.Join(ErrEnrichmentUnavailable, err)
	}
	result := results[0]

	var stats batchStats
	if err := db.Transaction(ctx, func(txCtx context.Context) error {
		q := db.From(txCtx)
		change, err := applyResult(txCtx, q, original, result)
		if err != nil {
			return err
		}
		stats.add(change)
		return recordOnDemand(txCtx, q, s.providers.Primary(), s.providers.Group(), started, stats)
	}); err != nil {
		return original, fmt.Errorf("commit on-demand enrichment: %w", err)
	}
	s.evict(stats)
	current, err := spots.ByPublicID(ctx, db.From(ctx), original.PublicID)
	if err != nil {
		return current, err
	}
	if current.EnrichmentState != spots.Enriched {
		return current, ErrEnrichmentUnavailable
	}
	return current, nil
}
