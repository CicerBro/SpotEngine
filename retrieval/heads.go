package retrieval

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"go.laravel.com/date"

	"app/nntp"
	"app/spotnet"
	"app/spots"
	"app/support/usenet"
)

const headsPerChunk = 16

type headOutcome struct {
	lines     [][]byte
	missing   bool
	retryable bool
}

func fetchHeads(ctx context.Context, batch *usenet.Batch, requests []nntp.HeadRequest) ([]headOutcome, error) {
	outcomes := make([]headOutcome, len(requests))
	if len(requests) == 0 {
		return outcomes, nil
	}
	if batch.Size() < 1 {
		return nil, usenet.ErrCapacity
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	width := min(headsPerChunk, 1+(len(requests)-1)/batch.Size())
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(batch.Size(), 1+(len(requests)-1)/width) {
		workers.Go(func() {
			for first := range jobs {
				if ctx.Err() != nil {
					return
				}
				last := min(first+width, len(requests))
				if err := fetchHeadChunk(ctx, batch, requests[first:last], outcomes[first:last]); err != nil {
					cancel(fmt.Errorf("read HEAD batch: %w", err))
					return
				}
			}
		})
	}
submit:
	for first := 0; first < len(requests); first += width {
		select {
		case jobs <- first:
		case <-ctx.Done():
			break submit
		}
	}
	close(jobs)
	workers.Wait()
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	return outcomes, nil
}

func fetchHeadChunk(ctx context.Context, batch *usenet.Batch, requests []nntp.HeadRequest, outcomes []headOutcome) error {
	lease, err := batch.Acquire(ctx)
	if err != nil {
		return err
	}
	results, batchErr := lease.Conn.HeadBatch(ctx, requests)
	release(lease)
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
		outcome, err := retryHead(ctx, batch, result.Request, errors.Is(result.Err, nntp.ErrTimeout))
		if err != nil {
			return err
		}
		outcomes[index] = outcome
	}
	return nil
}

func retryHead(ctx context.Context, batch *usenet.Batch, request nntp.HeadRequest, previousTimeout bool) (headOutcome, error) {
	for attempt := 0; attempt < 2; attempt++ {
		lease, err := batch.AcquireFresh(ctx)
		if err != nil {
			return headOutcome{}, err
		}
		results, batchErr := lease.Conn.HeadBatch(ctx, []nntp.HeadRequest{request})
		release(lease)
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
			if err := verifyProvider(ctx, batch); err != nil {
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

func (s *Service) resolveMissing(ctx context.Context, command usenet.Command, requests []nntp.HeadRequest, outcomes []headOutcome) error {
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
	batch, err := s.providers.BeginBatch(ctx, command, fallback, "")
	if err != nil {
		return err
	}
	defer batch.Close()
	results, err := fetchHeads(ctx, batch, missing)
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
