package retrieval

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"go.laravel.com/date"

	"app/nntp"
	"app/spotnet"
	"app/spots"
	"app/support/usenet"
)

const sequentialHeadsPerChunk = 16

type headOutcome struct {
	lines     [][]byte
	missing   bool
	retryable bool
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

func fetchHeads(ctx context.Context, batch *usenet.Batch, requests []nntp.HeadRequest, options headOptions) ([]headOutcome, error) {
	outcomes := make([]headOutcome, len(requests))
	if len(requests) == 0 {
		return outcomes, nil
	}
	if batch.Size() < 1 {
		return nil, usenet.ErrCapacity
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	width := options.depth
	if !batch.AutoPipeline() {
		width = headChunkSize(len(requests), batch.Size(), options.depth)
	}
	// Stop logins and retries on shutdown, but keep the wire context live
	// until every worker has read the replies it already requested.
	dispatchCtx, stopDispatch := context.WithCancel(ctx)
	defer stopDispatch()
	acquireCtx, stopAcquiring := context.WithCancel(dispatchCtx)
	defer stopAcquiring()
	var next atomic.Int64
	worker := func() error {
		for acquireCtx.Err() == nil && !stopping(options.stop) {
			lease, err := batch.Acquire(acquireCtx)
			if err != nil {
				if stopping(options.stop) || (errors.Is(err, context.Canceled) && acquireCtx.Err() != nil) {
					return nil
				}
				if !errors.Is(err, nntp.ErrTimeout) && !errors.Is(err, nntp.ErrQuota) {
					cancel(err)
				}
				return err
			}
			// Claim work only once connected. A slow login must never hold up a chunk.
			first := int(next.Add(int64(width))) - width
			if first >= len(requests) || stopping(options.stop) {
				release(lease)
				return nil
			}
			last := min(first+width, len(requests))
			if last == len(requests) {
				stopAcquiring()
			}
			if err := options.fetchHeadChunk(ctx, dispatchCtx, batch, lease, requests[first:last], outcomes[first:last]); err != nil {
				if !stopping(options.stop) {
					cancel(err)
				}
				return err
			}
			if options.completed != nil {
				options.completed.Add(int64(last - first))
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
	startWorkers(min(batch.Size(), 1+(len(requests)-1)/width))
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	stop := options.stop
	var loginErr error
	for active > 0 {
		select {
		case <-stop:
			stopDispatch()
			stop = nil
		case err := <-done:
			active--
			if err != nil {
				loginErr = err
			}
		case <-ticker.C:
			remaining := len(requests) - int(next.Load())
			if remaining > 0 {
				startWorkers(min(batch.HeadCapacity(), active+1+(remaining-1)/width))
			}
		}
	}
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	if stopping(options.stop) {
		return nil, context.Canceled
	}
	if next.Load() < int64(len(requests)) {
		return nil, loginErr
	}
	return outcomes, nil
}

func (o headOptions) fetchHeadChunk(ctx, dispatchCtx context.Context, batch *usenet.Batch, lease *usenet.Lease, requests []nntp.HeadRequest, outcomes []headOutcome) error {
	results, batchErr := lease.Conn.HeadBatchUntil(ctx, requests, o.stop)
	release(lease)
	if stopping(o.stop) {
		return context.Canceled
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(batchErr, nntp.ErrQuota) || errors.Is(batchErr, nntp.ErrLimit) {
		return batchErr
	}
	if len(results) != len(requests) {
		return errors.New("unexpected number of HEAD results")
	}
	for index, result := range results {
		outcome, complete := headResult(result.Lines, result.Err)
		if complete {
			outcomes[index] = outcome
			continue
		}
		if !errors.Is(result.Err, nntp.ErrUnresolved) && !errors.Is(result.Err, nntp.ErrTimeout) {
			return result.Err
		}
		outcome, err := o.retryHead(ctx, dispatchCtx, batch, result.Request, errors.Is(result.Err, nntp.ErrTimeout))
		if err != nil {
			return err
		}
		outcomes[index] = outcome
	}
	return nil
}

func (o headOptions) retryHead(ctx, dispatchCtx context.Context, batch *usenet.Batch, request nntp.HeadRequest, previousTimeout bool) (headOutcome, error) {
	for attempt := 0; attempt < 2; attempt++ {
		lease, err := batch.AcquireFresh(dispatchCtx)
		if err != nil {
			return headOutcome{}, err
		}
		results, batchErr := lease.Conn.HeadBatchUntil(ctx, []nntp.HeadRequest{request}, o.stop)
		release(lease)
		if stopping(o.stop) {
			return headOutcome{}, context.Canceled
		}
		if ctx.Err() != nil {
			return headOutcome{}, ctx.Err()
		}
		if len(results) != 1 {
			return headOutcome{}, errors.New("unexpected number of HEAD retry results")
		}
		result := results[0]
		if outcome, complete := headResult(result.Lines, result.Err); complete {
			return outcome, nil
		}
		if !errors.Is(result.Err, nntp.ErrTimeout) {
			if batchErr != nil {
				return headOutcome{}, batchErr
			}
			return headOutcome{}, result.Err
		}
		if previousTimeout {
			if err := verifyProvider(dispatchCtx, batch); err != nil {
				return headOutcome{}, err
			}
			return headOutcome{retryable: true}, nil
		}
		// An abandoned pipelined request has not consumed its first timeout.
		previousTimeout = true
	}
	return headOutcome{}, errors.New("unresolved HEAD request")
}

func verifyProvider(ctx context.Context, batch *usenet.Batch) error {
	lease, err := batch.AcquireFresh(ctx)
	if err != nil {
		return err
	}
	err = lease.Conn.Ping(ctx)
	release(lease)
	if err != nil {
		return fmt.Errorf("verify provider after HEAD timeouts: %w", err)
	}
	return nil
}

func headResult(lines [][]byte, err error) (headOutcome, bool) {
	switch {
	case err == nil:
		return headOutcome{lines: lines}, true
	case errors.Is(err, nntp.ErrMissing):
		return headOutcome{missing: true}, true
	default:
		return headOutcome{}, false
	}
}

func release(lease *usenet.Lease) {
	if lease.Conn.Usable() {
		lease.Release()
	} else {
		lease.Discard()
	}
}

func (s *Service) resolveMissing(ctx context.Context, command usenet.Command, requests []nntp.HeadRequest, outcomes []headOutcome, stop <-chan struct{}) error {
	fallback := s.providers.Fallback()
	if fallback == "" || fallback == s.providers.Primary() {
		return nil
	}
	indices := make([]int, 0)
	missing := make([]nntp.HeadRequest, 0)
	for index, outcome := range outcomes {
		if outcome.missing {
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
	batch, err := s.providers.BeginBatch(ctx, command, fallback, "")
	if err != nil {
		return err
	}
	defer batch.Close()
	results, err := fetchHeads(ctx, batch, missing, headOptions{depth: batch.PipelineDepth(), stop: stop})
	if err != nil {
		return err
	}
	for index, result := range results {
		outcomes[indices[index]] = result
	}
	return nil
}

func (s *Service) parseHeads(ctx context.Context, requests []nntp.HeadRequest, outcomes []headOutcome, accept func(int, spots.Result)) error {
	parser := s.parser(ctx)
	now := date.Now(ctx)
	for index, outcome := range outcomes {
		if err := ctx.Err(); err != nil {
			return err
		}
		result := spots.Result{At: now}
		switch {
		case outcome.missing:
			result.Reason = spots.ReasonMissingArticle
		case outcome.retryable:
			result.State = spots.Retryable
		default:
			parsed, err := parser.ParseHEAD(outcome.lines)
			switch {
			case errors.Is(err, spotnet.ErrMissingXML):
				result.Reason = spots.ReasonMissingXML
			case errors.Is(err, spotnet.ErrMalformedXML):
				result.Reason = spots.ReasonMalformedXML
			case errors.Is(err, spotnet.ErrUnusableNZB):
				result.Reason = spots.ReasonUnusableNZB
			case err != nil:
				return fmt.Errorf("parse HEAD reply: %w", err)
			case parsed.MessageID != "" && parsed.MessageID != requests[index].MessageID:
				return errors.New("HEAD reply message ID does not match the request")
			default:
				result.State = spots.Enriched
				result.Details = spots.Details{
					Description: parsed.Description, Website: parsed.Website, PosterKeyID: parsed.PosterKeyID,
					OwnerFingerprint: parsed.OwnerFingerprint, NZBSegments: parsed.NZBSegments,
					ImageSegments: parsed.ImageSegments, Verified: parsed.Verified,
				}
			}
		}
		accept(index, result)
	}
	return nil
}
