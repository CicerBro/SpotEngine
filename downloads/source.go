package downloads

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"

	"app/nntp"
	"app/spotnet/media"
	"app/support/usenet"
)

type batchSource struct {
	pools   *usenet.Manager
	command usenet.Command
	decodes chan struct{}

	mu      sync.Mutex
	batches map[string]*usenet.Batch
	errors  map[string]error
}

func (s *Service) source(command usenet.Command) *batchSource {
	return &batchSource{
		pools: s.pools, command: command, decodes: s.decodes,
		batches: make(map[string]*usenet.Batch),
		errors:  make(map[string]error),
	}
}

func (s *batchSource) batch(ctx context.Context, provider string) (*usenet.Batch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if batch := s.batches[provider]; batch != nil {
		return batch, nil
	}
	if err := s.errors[provider]; err != nil {
		return nil, err
	}
	batch, err := s.pools.BeginBatch(ctx, s.command, provider, "")
	s.batches[provider], s.errors[provider] = batch, err
	return batch, err
}

func (s *batchSource) close() {
	for _, batch := range s.batches {
		if batch != nil {
			batch.Close()
		}
	}
}

func (s *batchSource) fetch(ctx context.Context, ids []string, kind mediaKind) (payload, error) {
	if s.pools == nil {
		return payload{}, ErrUnavailable
	}
	countLimit, inputLimit := media.MaxNZBSegments, int64(media.MaxNZBInputBytes)
	if kind == imageKind {
		countLimit, inputLimit = media.MaxImageSegments, int64(media.MaxImageInputBytes)
	}
	if len(ids) == 0 || len(ids) > countLimit {
		return payload{}, ErrUnavailable
	}

	primary := s.pools.Primary()
	content, err := s.fetchFrom(ctx, primary, ids, kind, inputLimit)
	fallback := s.pools.Fallback()
	if err == nil || fallback == "" || fallback == primary || ctx.Err() != nil {
		return content, err
	}
	content, alternateErr := s.fetchFrom(ctx, fallback, ids, kind, inputLimit)
	if alternateErr == nil {
		return content, nil
	}
	return payload{}, errors.Join(err, alternateErr)
}

func (s *batchSource) fetchFrom(ctx context.Context, provider string, ids []string, kind mediaKind, limit int64) (payload, error) {
	if provider == "" {
		return payload{}, ErrUnavailable
	}
	batch, err := s.batch(ctx, provider)
	if err != nil {
		return payload{}, err
	}
	segments, err := collectSegments(ctx, batch.Acquire, ids, limit)
	if errors.Is(err, nntp.ErrClosed) && ctx.Err() == nil {
		// The provider may have closed a connection while it was idle in the pool.
		segments, err = collectSegments(ctx, batch.AcquireFresh, ids, limit)
	}
	if err != nil {
		return payload{}, err
	}
	if kind == imageKind {
		return s.decodeImage(ctx, segments)
	}
	data, err := media.AssembleNZB(segments)
	return payload{data: data}, err
}

func (s *batchSource) decodeImage(ctx context.Context, segments [][]byte) (payload, error) {
	select {
	case <-ctx.Done():
		return payload{}, context.Cause(ctx)
	case s.decodes <- struct{}{}:
	}
	defer func() { <-s.decodes }()
	image, err := media.DecodeImage(segments)
	if err != nil {
		return payload{}, err
	}
	return optimizeImage(ctx, image), ctx.Err()
}

func collectSegments(ctx context.Context, acquire func(context.Context) (*usenet.Lease, error), ids []string, remaining int64) (_ [][]byte, err error) {
	lease, err := acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if errors.Is(err, errSize) || !lease.Conn.Usable() {
			lease.Discard()
			return
		}
		lease.Release()
	}()

	segments := make([][]byte, 0, len(ids))
	lines := 0
	for i, id := range ids {
		if i > 0 {
			if remaining < 2 {
				return nil, errSize
			}
			remaining -= 2
		}
		var segment bytes.Buffer
		first := true
		err := lease.Conn.BodyEach(ctx, id, func(line []byte) error {
			lines++
			size := int64(len(line))
			if !first {
				size += 2
			}
			if size > remaining || lines > media.MaxInputLines {
				return errSize
			}
			remaining -= size
			if !first {
				segment.WriteString("\r\n")
			}
			first = false
			segment.Write(line)
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("fetch media segment: %w", err)
		}
		segments = append(segments, segment.Bytes())
	}
	return segments, nil
}

func capacityError(err error) bool {
	return errors.Is(err, usenet.ErrCapacity) || errors.Is(err, nntp.ErrQuota)
}
