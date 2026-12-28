package usenet

import (
	"context"
	"errors"
	"sync"
	"time"

	"app/nntp"
)

var errPoolWait = errors.New("NNTP pool has no available connection")

// Providers drop idle clients, sometimes without a visible close. Such a socket
// would hold the next request until its read timeout.
const maxIdle = time.Minute

type socket struct {
	conn      *nntp.Conn
	slot      *slot
	idleSince time.Time
	pass      uint64
	group     nntp.Group
	groupAt   time.Time
	closeOnce sync.Once
}

func (s *socket) close() {
	s.closeOnce.Do(func() {
		_ = s.conn.Close()
		s.slot.close()
	})
}

type pool struct {
	mu          sync.Mutex
	limit       int
	opening     int
	established uint64
	open        map[*socket]struct{}
	idle        []*socket
	changed     chan struct{}
	closed      bool
	noIdle      bool
	dial        func(context.Context) (*socket, error)
}

func newPool(limit int, dial func(context.Context) (*socket, error)) *pool {
	return &pool{
		limit: limit, dial: dial, open: make(map[*socket]struct{}), changed: make(chan struct{}),
	}
}

func (p *pool) state() (int, <-chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.limit, p.changed
}

func (p *pool) notify() {
	close(p.changed)
	p.changed = make(chan struct{})
}

func (p *pool) take(ctx context.Context, fresh bool) (*socket, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, context.Canceled
	}
	for len(p.idle) > 0 {
		if fresh && len(p.open)+p.opening < p.limit {
			break
		}
		last := len(p.idle) - 1
		s := p.idle[last]
		p.idle[last] = nil
		p.idle = p.idle[:last]
		if !fresh && s.conn.Usable() && time.Since(s.idleSince) < maxIdle {
			p.mu.Unlock()
			return s, nil
		}
		delete(p.open, s)
		p.mu.Unlock()
		s.close()
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return nil, context.Canceled
		}
		if fresh {
			break
		}
	}
	if len(p.open)+p.opening >= p.limit {
		p.mu.Unlock()
		return nil, errPoolWait
	}
	p.opening++
	p.mu.Unlock()

	s, err := p.dial(ctx)
	p.mu.Lock()
	p.opening--
	switch {
	case err != nil:
	case p.closed:
		err = context.Canceled
	case len(p.open) >= p.limit:
		err = errPoolWait
	default:
		p.open[s] = struct{}{}
		p.established++
	}
	p.notify()
	p.mu.Unlock()
	if err != nil && s != nil {
		s.close()
		return nil, err
	}
	return s, err
}

func (p *pool) put(s *socket, discard bool) {
	p.mu.Lock()
	_, tracked := p.open[s]
	discard = discard || p.noIdle || !tracked || !s.conn.Usable()
	retire := len(p.open) > p.limit
	if discard || retire {
		delete(p.open, s)
	} else {
		s.idleSince = time.Now()
		p.idle = append(p.idle, s)
	}
	p.notify()
	p.mu.Unlock()
	if discard {
		s.close()
	} else if retire {
		quitIdle([]*socket{s})
	}
}

func (p *pool) setLimit(limit int) {
	p.mu.Lock()
	if limit == p.limit || p.closed {
		p.mu.Unlock()
		return
	}
	p.limit = limit
	var retired []*socket
	for len(p.open) > p.limit && len(p.idle) > 0 {
		last := len(p.idle) - 1
		s := p.idle[last]
		p.idle[last] = nil
		p.idle = p.idle[:last]
		delete(p.open, s)
		retired = append(retired, s)
	}
	p.notify()
	p.mu.Unlock()
	quitIdle(retired)
}

func (p *pool) close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	sockets, idle := p.open, p.idle
	for _, s := range idle {
		delete(sockets, s)
	}
	p.open, p.idle = nil, nil
	p.notify()
	p.mu.Unlock()
	for s := range sockets {
		s.close()
	}
	quitIdle(idle)
}

func quitIdle(idle []*socket) {
	if len(idle) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var quitting sync.WaitGroup
	for _, s := range idle {
		quitting.Go(func() {
			_ = s.conn.Quit(ctx)
			s.close()
		})
	}
	quitting.Wait()
}
