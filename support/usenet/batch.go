package usenet

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"app/nntp"
)

const (
	maxGroupLag          = 100
	groupRefreshInterval = time.Minute
)

var nextPass atomic.Uint64

type Batch struct {
	endpoint      *endpoint
	command       Command
	running       *commandPool
	pool          *pool
	ctx           context.Context
	cancel        context.CancelFunc
	group         nntp.Group
	freshest      int64
	pass          uint64
	size          int
	groupChecks   int
	loginTimeouts atomic.Int64
	setupTimeouts atomic.Int64
	quotaRefusals atomic.Int64

	mu        sync.Mutex
	leases    map[*Lease]struct{}
	closeOnce sync.Once
}

func (m *Manager) BeginBatch(ctx context.Context, command Command, providerName, group string) (*Batch, error) {
	e, err := m.find(providerName)
	if err != nil {
		return nil, err
	}
	var running *commandPool
	target := e.web
	if command != Web {
		s, _ := ctx.Value(sessionContextKey{}).(*Session)
		if s == nil || s.manager != m || s.command != command {
			return nil, errors.New("NNTP command batch requires the command's advisory lock session")
		}
		running, err = s.provider(ctx, e)
		if err != nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case running.gate <- struct{}{}:
		}
		target = running.connections
	}
	ctx, cancel := context.WithCancel(ctx)
	b := &Batch{
		endpoint: e, command: command, running: running, pool: target, ctx: ctx, cancel: cancel,
		group: nntp.Group{Name: group}, pass: nextPass.Add(1), leases: make(map[*Lease]struct{}),
	}
	context.AfterFunc(ctx, b.Close)
	if err := b.prepare(); err != nil {
		b.Close()
		return nil, err
	}
	return b, nil
}

func (b *Batch) Group() nntp.Group { return b.group }

func (b *Batch) GroupChecks() int { return b.groupChecks }

func (b *Batch) Freshest() int64 { return b.freshest }

func (b *Batch) Size() int { return b.size }

// HeadCapacity follows the command's live share while a batch is running.
func (b *Batch) HeadCapacity() int {
	if b.command != Enrich {
		return b.size
	}
	limit, _ := b.pool.state()
	return limit
}

func (b *Batch) LoginTimeouts() int { return int(b.loginTimeouts.Load()) }

func (b *Batch) SetupTimeouts() int { return int(b.setupTimeouts.Load()) }

func (b *Batch) QuotaRefusals() int { return int(b.quotaRefusals.Load()) }

type ConnectionStats struct {
	Open, Opening, Limit int
	Established          uint64
}

func (b *Batch) Connections() ConnectionStats {
	p := b.pool
	p.mu.Lock()
	defer p.mu.Unlock()
	return ConnectionStats{Open: len(p.open), Opening: p.opening, Limit: p.limit, Established: p.established}
}

func (b *Batch) AutoPipeline() bool {
	return b.command == Enrich && b.endpoint.NNTP.Pipeline && b.endpoint.AutoPipeline
}

// PipelineDepth returns zero when HEAD pipelining is disabled.
func (b *Batch) PipelineDepth() int {
	if !b.endpoint.NNTP.Pipeline {
		return 0
	}
	if b.endpoint.AutoPipeline {
		return nntp.DefaultPipelineDepth
	}
	if depth := b.endpoint.NNTP.Limits.PipelineDepth; depth > 0 {
		return depth
	}
	return nntp.DefaultPipelineDepth
}

// Only replacement sockets in this command change their compression negotiation.
func (b *Batch) DisableCompression() {
	if b.running != nil {
		b.running.disableCompression.Store(true)
	}
}

func (b *Batch) prepare() error {
	if b.running != nil {
		if err := b.running.refresh(b.ctx); err != nil {
			return err
		}
	}
	unregister := func() {}
	if b.command == Web && b.endpoint.Connections == 1 && b.group.Name != "" {
		var err error
		unregister, err = b.endpoint.webWait.register(b.ctx, b.endpoint)
		if err != nil {
			return err
		}
	}
	defer unregister()
	var wait capacityWait
	for {
		if err := context.Cause(b.ctx); err != nil {
			return err
		}
		size, changed := b.pool.state()
		if b.command == Web {
			size = min(1, size)
		}
		var err error
		switch {
		case size == 0:
			err = ErrCapacity
		case b.group.Name != "":
			err = b.selectGroup(size)
		default:
			b.size = size
		}
		if err == nil {
			return nil
		}
		if err := wait.retry(b.ctx, b, changed, err); err != nil {
			return err
		}
	}
}

type groupSample struct {
	socket  *socket
	group   nntp.Group
	err     error
	checked bool
}

func (b *Batch) selectGroup(size int) error {
	samples := make(chan groupSample, size)
	for range size {
		go func() {
			s, err := b.pool.take(b.ctx, false)
			if err != nil {
				samples <- groupSample{err: err}
				return
			}
			if (b.command == Retrieve || b.command == Reports) && s.group.Name == b.group.Name && s.group.Count > 0 && time.Since(s.groupAt) < groupRefreshInterval {
				samples <- groupSample{socket: s, group: s.group}
				return
			}
			group, err := s.selectGroup(b.ctx, b.group.Name)
			samples <- groupSample{socket: s, group: group, err: err, checked: true}
		}()
	}
	selected := make([]groupSample, 0, size)
	var failure error
	freshest := int64(0)
	for range size {
		sample := <-samples
		if sample.checked {
			b.groupChecks++
		}
		if sample.err != nil {
			if sample.socket != nil {
				b.pool.put(sample.socket, true)
			}
			if !errors.Is(sample.err, errPoolWait) && (failure == nil || isCapacityError(failure) || errors.Is(failure, nntp.ErrTimeout)) {
				failure = sample.err
			}
			continue
		}
		freshest = max(freshest, sample.group.Last)
		selected = append(selected, sample)
	}
	if failure != nil && b.running != nil && (isCapacityError(failure) || errors.Is(failure, nntp.ErrTimeout)) {
		// Keep healthy connections. When all slots are refused, probe with one
		// connection during backoff instead of repeating the full login burst.
		b.running.reduce(max(1, len(selected)))
		if len(selected) > 0 {
			failure = nil
		}
	}
	if failure != nil {
		for _, sample := range selected {
			b.pool.put(sample.socket, false)
		}
		return fmt.Errorf("select NNTP group %q: %w", b.group.Name, failure)
	}
	if len(selected) == 0 {
		return errPoolWait
	}
	b.freshest = freshest
	b.group = nntp.Group{Name: b.group.Name, Last: freshest}
	for _, sample := range selected {
		if freshest-sample.group.Last > maxGroupLag {
			b.pool.put(sample.socket, true)
			continue
		}
		b.group.First = max(b.group.First, sample.group.First)
		b.group.Last = min(b.group.Last, sample.group.Last)
		if b.size == 0 {
			b.group.Count = sample.group.Count
		} else {
			b.group.Count = min(b.group.Count, sample.group.Count)
		}
		b.size++
		sample.socket.pass = b.pass
		b.pool.put(sample.socket, false)
	}
	if b.group.Count == 0 || b.group.First < 1 || b.group.Last < b.group.First {
		b.group.First, b.group.Count = 0, 0
	} else {
		b.group.Count = min(b.group.Count, b.group.Last-b.group.First+1)
	}
	return nil
}

func (b *Batch) Acquire(ctx context.Context) (*Lease, error) {
	return b.acquire(ctx, false)
}

func (b *Batch) AcquireFresh(ctx context.Context) (*Lease, error) {
	return b.acquire(ctx, true)
}

func (b *Batch) acquire(ctx context.Context, fresh bool) (*Lease, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(b.ctx, func() { cancel(context.Cause(b.ctx)) })
	defer func() {
		stop()
		cancel(nil)
	}()
	if b.command == Web && b.endpoint.Connections == 1 {
		unregister, err := b.endpoint.webWait.register(ctx, b.endpoint)
		if err != nil {
			return nil, err
		}
		defer unregister()
	}
	var wait capacityWait
	for {
		if err := context.Cause(b.ctx); err != nil {
			return nil, err
		}
		if err := context.Cause(ctx); err != nil {
			return nil, err
		}
		_, changed := b.pool.state()
		s, err := b.pool.take(ctx, fresh)
		if err != nil {
			if !fresh && b.command == Enrich && b.group.Name == "" {
				if errors.Is(err, nntp.ErrTimeout) {
					if errors.Is(err, nntp.ErrLoginTimeout) {
						b.loginTimeouts.Add(1)
					} else {
						b.setupTimeouts.Add(1)
					}
					b.running.loginBackoff()
				}
				if errors.Is(err, nntp.ErrQuota) {
					b.quotaRefusals.Add(1)
					b.running.loginBackoff()
					if b.Connections().Open > 0 {
						return nil, err
					}
				}
			}
			if err := wait.retry(ctx, b, changed, err); err != nil {
				return nil, err
			}
			continue
		}
		if err := b.checkReplacement(ctx, s); err != nil {
			b.pool.put(s, true)
			return nil, err
		}
		b.mu.Lock()
		if err := context.Cause(b.ctx); err != nil {
			b.mu.Unlock()
			b.pool.put(s, true)
			return nil, err
		}
		lease := &Lease{Conn: s.conn, socket: s, batch: b}
		b.leases[lease] = struct{}{}
		b.mu.Unlock()
		return lease, nil
	}
}

func (s *socket) selectGroup(ctx context.Context, name string) (nntp.Group, error) {
	group, err := s.conn.Group(ctx, name)
	if err == nil {
		s.group, s.groupAt = group, time.Now()
	}
	return group, err
}

func (b *Batch) checkReplacement(ctx context.Context, s *socket) error {
	if b.group.Name == "" || s.pass == b.pass {
		return nil
	}
	group, err := s.selectGroup(ctx, b.group.Name)
	if err != nil {
		return fmt.Errorf("check replacement NNTP connection: %w", err)
	}
	if b.freshest-group.Last > maxGroupLag ||
		(b.group.Count > 0 && (group.First > b.group.First || group.Last < b.group.Last)) {
		return fmt.Errorf("%w: %s has %d-%d, batch requires %d-%d",
			ErrCoverage, group.Name, group.First, group.Last, b.group.First, b.group.Last)
	}
	s.pass = b.pass
	return nil
}

func (b *Batch) Close() {
	b.closeOnce.Do(func() {
		b.cancel()
		b.mu.Lock()
		leases := make([]*Lease, 0, len(b.leases))
		for lease := range b.leases {
			leases = append(leases, lease)
		}
		b.mu.Unlock()
		for _, lease := range leases {
			lease.Discard()
		}
		if b.running != nil {
			if b.endpoint.Connections == 1 {
				b.pool.setLimit(0)
			}
			<-b.running.gate
		}
	})
}

type Lease struct {
	Conn   *nntp.Conn
	socket *socket
	batch  *Batch
	once   sync.Once
}

func (l *Lease) Release() { l.finish(false) }

func (l *Lease) Discard() { l.finish(true) }

func (l *Lease) finish(discard bool) {
	l.once.Do(func() {
		l.batch.pool.put(l.socket, discard)
		l.batch.mu.Lock()
		delete(l.batch.leases, l)
		l.batch.mu.Unlock()
	})
}

type capacityWait struct {
	until time.Time
	delay time.Duration
}

func isCapacityError(err error) bool {
	return errors.Is(err, nntp.ErrQuota) || errors.Is(err, ErrCapacity) || errors.Is(err, errPoolWait)
}

func (w *capacityWait) retry(ctx context.Context, b *Batch, changed <-chan struct{}, err error) error {
	if !isCapacityError(err) {
		return err
	}
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if w.until.IsZero() {
		w.until = time.Now().Add(b.endpoint.manager.wait)
		w.delay = 25 * time.Millisecond
	}
	if remaining := time.Until(w.until); remaining <= 0 {
		return fmt.Errorf("%w: %w", ErrCapacity, err)
	}
	limit, _ := b.pool.state()
	if !errors.Is(err, errPoolWait) || limit == 0 {
		changed = nil
	}
	timer := time.NewTimer(min(w.delay, time.Until(w.until)))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-changed:
	case <-timer.C:
		w.delay = min(w.delay*2, 400*time.Millisecond)
	}
	if b.running != nil && changed == nil {
		refresh, cancel := context.WithDeadline(ctx, w.until)
		defer cancel()
		if refreshErr := b.running.refresh(refresh); refreshErr != nil {
			if ctx.Err() == nil && errors.Is(refreshErr, context.DeadlineExceeded) {
				return fmt.Errorf("%w: %w", ErrCapacity, err)
			}
			return refreshErr
		}
	}
	return nil
}
