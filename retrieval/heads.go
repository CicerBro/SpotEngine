package retrieval

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"

	"app/nntp"
	"app/spotnet"
	"app/spots"
	"app/support/usenet"
)

const (
	sequentialHeadsPerChunk = 16

	// Stop claiming work after this many windows in a row without a usable reply.
	maxBarrenWindows = 3
	// Stop blaming articles once this many failed and fewer succeeded.
	maxFailedHeads = 5

	knownArticles       = 10
	maxUncheckedMissing = 10
)

var (
	errHeadsFailing = errors.New("provider fails most HEAD requests")
	errKnownMissing = errors.New("provider also reports known articles as missing")
)

type headState uint8

const (
	headUnresolved headState = iota
	headFound
	headMissing
	headRetryable
)

type headOutcome struct {
	state headState
	lines [][]byte
	// suspect marks a missing reply from a provider that also misses known articles.
	suspect bool
}

func headChunkSize(count, connections, depth int) int {
	perConnection := 1 + (count-1)/connections
	if depth == 0 {
		return min(sequentialHeadsPerChunk, perConnection)
	}
	if connections == 1 {
		return min(depth, count)
	}
	// Spread a short final round across the pool instead of leaving most sockets idle.
	rounds := 1 + (perConnection-1)/depth
	return 1 + (perConnection-1)/rounds
}

type headOptions struct {
	depth     int
	completed *atomic.Int64
	stop      <-chan struct{}
}

func stopping(stop <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

type headFetch struct {
	headOptions
	batch    *usenet.Batch
	requests []nntp.HeadRequest
	outcomes []headOutcome
	timedOut []bool
	claimed  int
	settled  atomic.Int64
	barren   atomic.Int64
}

// fetchHeads returns every outcome the provider settled, also alongside an error.
// Requests left unresolved by a failing provider do not consume a spot's attempt.
// Interruption returns no outcomes.
func fetchHeads(ctx context.Context, batch *usenet.Batch, requests []nntp.HeadRequest, options headOptions) ([]headOutcome, error) {
	f := &headFetch{
		headOptions: options, batch: batch, requests: requests,
		outcomes: make([]headOutcome, len(requests)), timedOut: make([]bool, len(requests)),
	}
	if len(requests) == 0 {
		return f.outcomes, nil
	}
	if batch.Size() < 1 {
		return f.outcomes, usenet.ErrCapacity
	}

	windowErr := f.fetchWindows(ctx)
	if err := f.interrupted(ctx); err != nil {
		return nil, err
	}
	retryErr := f.retryUnresolved(ctx)
	if err := f.interrupted(ctx); err != nil {
		return nil, err
	}
	for _, outcome := range f.outcomes {
		if outcome.state == headUnresolved {
			return f.outcomes, cmp.Or(retryErr, windowErr)
		}
	}
	return f.outcomes, nil
}

func (f *headFetch) interrupted(ctx context.Context) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if stopping(f.stop) {
		return context.Canceled
	}
	return nil
}

// fetchWindows makes one pass over the requests. It leaves the remainder of a
// failed window unresolved and returns the last provider error.
func (f *headFetch) fetchWindows(ctx context.Context) error {
	width := f.depth
	if !f.batch.AutoPipeline() {
		width = headChunkSize(len(f.requests), f.batch.Size(), f.depth)
	}
	// Stop logins on shutdown, but keep the wire context live until every
	// worker has read the replies it already requested.
	acquireCtx, stopAcquiring := context.WithCancel(ctx)
	defer stopAcquiring()
	var next atomic.Int64
	worker := func() error {
		for acquireCtx.Err() == nil && !stopping(f.stop) {
			lease, err := f.batch.Acquire(acquireCtx)
			if err != nil {
				if stopping(f.stop) || (errors.Is(err, context.Canceled) && acquireCtx.Err() != nil) {
					return nil
				}
				return err
			}
			// Claim work only once connected. A slow login must never hold up a chunk.
			first := int(next.Add(int64(width))) - width
			if first >= len(f.requests) || stopping(f.stop) {
				release(lease)
				return nil
			}
			last := min(first+width, len(f.requests))
			if last == len(f.requests) {
				stopAcquiring()
			}
			settled, err := f.fetchWindow(ctx, lease, first, last)
			if settled > 0 {
				f.barren.Store(0)
			} else if f.barren.Add(1) >= maxBarrenWindows {
				stopAcquiring()
				return err
			}
			if errors.Is(err, nntp.ErrQuota) {
				return err
			}
		}
		return nil
	}

	done := make(chan error)
	active := 0
	startWorkers := func(limit int) {
		for active < limit && acquireCtx.Err() == nil {
			active++
			go func() { done <- worker() }()
		}
	}
	startWorkers(min(f.batch.Size(), 1+(len(f.requests)-1)/width))
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	stop := f.stop
	var providerErr error
	for active > 0 {
		select {
		case <-stop:
			stopAcquiring()
			stop = nil
		case err := <-done:
			active--
			if err != nil {
				providerErr = err
			}
		case <-ticker.C:
			remaining := len(f.requests) - int(next.Load())
			if remaining > 0 {
				startWorkers(min(f.batch.HeadCapacity(), active+1+(remaining-1)/width))
			}
		}
	}
	f.claimed = min(int(next.Load()), len(f.requests))
	return providerErr
}

func (f *headFetch) fetchWindow(ctx context.Context, lease *usenet.Lease, first, last int) (int, error) {
	results, err := lease.Conn.HeadBatchUntil(ctx, f.requests[first:last], f.stop)
	release(lease)
	settled := 0
	for index, result := range results {
		if outcome := headResult(result.Lines, result.Err); outcome.state != headUnresolved {
			f.outcomes[first+index] = outcome
			settled++
		}
		f.timedOut[first+index] = errors.Is(result.Err, nntp.ErrTimeout)
	}
	f.settle(settled)
	return settled, err
}

func (f *headFetch) settle(count int) {
	f.settled.Add(int64(count))
	if f.completed != nil {
		f.completed.Add(int64(count))
	}
}

// retryUnresolved asks for each claimed request by itself, so one bad article
// cannot fail the others. It reuses connections that survived the first pass.
func (f *headFetch) retryUnresolved(ctx context.Context) error {
	var pending []int
	for index, outcome := range f.outcomes[:f.claimed] {
		if outcome.state == headUnresolved {
			pending = append(pending, index)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	dispatchCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if f.stop != nil {
		finished := make(chan struct{})
		defer close(finished)
		go func() {
			select {
			case <-f.stop:
				cancel(context.Canceled)
			case <-finished:
			}
		}()
	}

	var next, failed atomic.Int64
	var workers sync.WaitGroup
	for range min(len(pending), max(1, f.batch.Connections().Open)) {
		workers.Go(func() {
			for dispatchCtx.Err() == nil {
				position := int(next.Add(1)) - 1
				if position >= len(pending) {
					return
				}
				index := pending[position]
				outcome, err := f.retryHead(ctx, dispatchCtx, index)
				if err != nil {
					cancel(err)
					return
				}
				f.outcomes[index] = outcome
				if outcome.state != headRetryable {
					f.settle(1)
				} else if count := failed.Add(1); count >= maxFailedHeads && count > f.settled.Load() {
					cancel(errHeadsFailing)
					return
				}
			}
		})
	}
	workers.Wait()
	return context.Cause(dispatchCtx)
}

// retryHead blames the article only after two failures of its own and a
// successful check of the provider.
func (f *headFetch) retryHead(ctx, dispatchCtx context.Context, index int) (headOutcome, error) {
	failures := 0
	if f.timedOut[index] {
		failures = 1
	}
	for attempt := 0; ; attempt++ {
		var lease *usenet.Lease
		var err error
		if attempt == 0 {
			lease, err = f.batch.Acquire(dispatchCtx)
		} else {
			lease, err = f.acquireFresh(dispatchCtx)
		}
		if err != nil {
			return headOutcome{}, err
		}
		results, err := lease.Conn.HeadBatchUntil(ctx, f.requests[index:index+1], f.stop)
		release(lease)
		if err := f.interrupted(ctx); err != nil {
			return headOutcome{}, err
		}
		if outcome := headResult(results[0].Lines, results[0].Err); outcome.state != headUnresolved {
			return outcome, nil
		}
		if errors.Is(err, nntp.ErrQuota) {
			return headOutcome{}, err
		}
		// The provider may have closed a reused connection before this request.
		if attempt > 0 || !errors.Is(err, nntp.ErrClosed) {
			failures++
		}
		if failures >= 2 {
			if err := f.verifyProvider(dispatchCtx); err != nil {
				return headOutcome{}, err
			}
			return headOutcome{state: headRetryable}, nil
		}
	}
}

// acquireFresh falls back to an established connection while logins are failing.
func (f *headFetch) acquireFresh(ctx context.Context) (*usenet.Lease, error) {
	lease, err := f.batch.AcquireFresh(ctx)
	if err == nil || f.batch.Connections().Open == 0 {
		return lease, err
	}
	return f.batch.Acquire(ctx)
}

func (f *headFetch) verifyProvider(ctx context.Context) error {
	lease, err := f.acquireFresh(ctx)
	if err != nil {
		return err
	}
	err = lease.Conn.Ping(ctx)
	release(lease)
	if err != nil {
		return fmt.Errorf("verify provider after failed HEADs: %w", err)
	}
	return nil
}

func headResult(lines [][]byte, err error) headOutcome {
	switch {
	case err == nil:
		return headOutcome{state: headFound, lines: lines}
	case errors.Is(err, nntp.ErrMissing):
		return headOutcome{state: headMissing}
	default:
		return headOutcome{}
	}
}

func release(lease *usenet.Lease) {
	if lease.Conn.Usable() {
		lease.Release()
	} else {
		lease.Discard()
	}
}

// checkMissing tests a provider's missing replies against articles it should
// still have. An outage that answers 430 to everything must not remove spots.
func (s *Service) checkMissing(ctx context.Context, batch *usenet.Batch, outcomes []headOutcome, stop <-chan struct{}) error {
	missing := 0
	for _, outcome := range outcomes {
		if outcome.state == headMissing {
			missing++
		}
	}
	if missing == 0 {
		return nil
	}
	known, err := spots.NewestEnriched(ctx, db.From(ctx), knownArticles)
	if err != nil {
		return fmt.Errorf("select known articles: %w", err)
	}
	trusted := len(known) == 0 && missing < maxUncheckedMissing
	if len(known) > 0 {
		requests := make([]nntp.HeadRequest, len(known))
		for index, id := range known {
			requests[index].MessageID = id
		}
		// A provider error here only leaves the missing replies unconfirmed.
		answers, err := fetchHeads(ctx, batch, requests, headOptions{depth: batch.PipelineDepth(), stop: stop})
		if answers == nil {
			return err
		}
		present := 0
		for _, answer := range answers {
			if answer.state == headFound {
				present++
			}
		}
		trusted = 2*present > len(known)
	}
	if !trusted {
		for index := range outcomes {
			outcomes[index].suspect = outcomes[index].state == headMissing
		}
	}
	return nil
}

// resolveMissing leaves a spot unresolved unless every provider settles its absence.
func (s *Service) resolveMissing(ctx context.Context, command usenet.Command, requests []nntp.HeadRequest, outcomes []headOutcome, stop <-chan struct{}) error {
	err := s.checkFallback(ctx, command, requests, outcomes, stop)
	suspects := 0
	for index, outcome := range outcomes {
		if outcome.state == headMissing && outcome.suspect {
			outcomes[index] = headOutcome{}
			suspects++
		}
	}
	if err == nil && suspects > 0 {
		err = fmt.Errorf("%w: kept %d spots", errKnownMissing, suspects)
	}
	return err
}

func (s *Service) checkFallback(ctx context.Context, command usenet.Command, requests []nntp.HeadRequest, outcomes []headOutcome, stop <-chan struct{}) error {
	fallback := s.providers.Fallback()
	if fallback == "" || fallback == s.providers.Primary() {
		return nil
	}
	var indices []int
	var missing []nntp.HeadRequest
	for index, outcome := range outcomes {
		if outcome.state == headMissing {
			indices = append(indices, index)
			missing = append(missing, nntp.HeadRequest{MessageID: requests[index].MessageID})
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if stopping(stop) {
		return context.Canceled
	}
	results := make([]headOutcome, len(missing))
	batch, err := s.providers.BeginBatch(ctx, command, fallback, "")
	if err == nil {
		defer batch.Close()
		var answers []headOutcome
		answers, err = fetchHeads(ctx, batch, missing, headOptions{depth: batch.PipelineDepth(), stop: stop})
		copy(results, answers)
		err = cmp.Or(err, s.checkMissing(ctx, batch, results, stop))
	}
	for index, result := range results {
		original := &outcomes[indices[index]]
		result.suspect = result.suspect || original.suspect
		*original = result
	}
	return err
}

func (s *Service) parseHeads(ctx context.Context, requests []nntp.HeadRequest, outcomes []headOutcome) ([]spots.Result, error) {
	parser := s.parser(ctx)
	now := date.Now(ctx)
	results := make([]spots.Result, len(outcomes))
	for index, outcome := range outcomes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		result := &results[index]
		result.At = now
		switch outcome.state {
		case headUnresolved:
			result.State = spots.Pending
		case headMissing:
			result.Reason = spots.ReasonMissingArticle
		case headRetryable:
			result.State = spots.Retryable
		case headFound:
			parsed, err := parser.ParseHEAD(outcome.lines)
			result.Reason = rejection(err)
			switch {
			case result.Reason != "":
			case err != nil || parsed.MessageID != "" && parsed.MessageID != requests[index].MessageID:
				// The reply is not trustworthy enough to remove the spot.
				result.State = spots.Retryable
			default:
				result.State = spots.Enriched
				result.Details = spots.Details{
					Description: parsed.Description, Website: parsed.Website, PosterKeyID: parsed.PosterKeyID,
					OwnerFingerprint: parsed.OwnerFingerprint, NZBSegments: parsed.NZBSegments,
					ImageSegments: parsed.ImageSegments, Verified: parsed.Verified,
				}
			}
		}
	}
	return results, nil
}

func rejection(err error) spots.Reason {
	switch {
	case errors.Is(err, spotnet.ErrMissingXML):
		return spots.ReasonMissingXML
	case errors.Is(err, spotnet.ErrMalformedXML):
		return spots.ReasonMalformedXML
	case errors.Is(err, spotnet.ErrUnusableNZB):
		return spots.ReasonUnusableNZB
	case errors.Is(err, spotnet.ErrLimit):
		return spots.ReasonOversizedMetadata
	default:
		return ""
	}
}
