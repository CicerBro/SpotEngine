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

	mu      sync.Mutex
	batches map[string]*usenet.Batch
	errors  map[string]error
}

func (s *Service) source(command usenet.Command) *batchSource {
	return &batchSource{
		pools: s.pools, command: command,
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

func (s *batchSource) fetch(ctx context.Context, ids []string, kind mediaKind) ([]byte, error) {
	if s.pools == nil {
		return nil, ErrUnavailable
	}
	countLimit, inputLimit := media.MaxNZBSegments, int64(media.MaxNZBInputBytes)
	if kind == imageKind {
		countLimit, inputLimit = media.MaxImageSegments, int64(media.MaxImageInputBytes)
	}
	if len(ids) == 0 || len(ids) > countLimit {
		return nil, ErrUnavailable
	}

	primary := s.pools.Primary()
	data, err := s.fetchFrom(ctx, primary, ids, kind, inputLimit)
	fallback := s.pools.Fallback()
	if err == nil || fallback == "" || fallback == primary || ctx.Err() != nil {
		return data, err
	}
	data, alternateErr := s.fetchFrom(ctx, fallback, ids, kind, inputLimit)
	if alternateErr == nil {
		return data, nil
	}
	return nil, errors.Join(err, alternateErr)
}

func (s *batchSource) fetchFrom(ctx context.Context, provider string, ids []string, kind mediaKind, limit int64) ([]byte, error) {
	if provider == "" {
		return nil, ErrUnavailable
	}
	batch, err := s.batch(ctx, provider)
	if err != nil {
		return nil, err
	}
	segments, err := collectSegments(ctx, batch, ids, limit)
	if err != nil {
		return nil, err
	}
	if kind == imageKind {
		image, err := media.DecodeImage(segments)
		return image.Data, err
	}
	return media.AssembleNZB(segments)
}

func collectSegments(ctx context.Context, batch *usenet.Batch, ids []string, remaining int64) ([][]byte, error) {
	lease, err := batch.Acquire(ctx)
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
				err = errSize
				return nil, err
			}
			remaining -= 2
		}
		var segment bytes.Buffer
		first := true
		err = lease.Conn.BodyEach(ctx, id, func(line []byte) error {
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
