package usenet

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

type sessionContextKey struct{}

type Session struct {
	manager *Manager
	command Command
	conn    *sql.Conn
	key     lockKey
	pid     int
	ctx     context.Context
	cancel  context.CancelCauseFunc
	done    chan struct{}

	mu        sync.Mutex
	active    map[*endpoint]*commandPool
	closeOnce sync.Once
	closeErr  error
}

func (m *Manager) AcquireCommand(ctx context.Context, command Command) (*Session, error) {
	if command < Retrieve || command > lastCommand {
		return nil, fmt.Errorf("invalid NNTP command: %d", command)
	}
	if m.db == nil {
		return nil, errors.New("NNTP commands require PostgreSQL advisory locks")
	}
	conn, err := m.db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("reserve PostgreSQL session for NNTP command: %w", err)
	}
	key := lockKey{namespace: commandNamespace, id: int32(command)}
	ok, err := key.try(ctx, conn)
	if err != nil {
		discardConnection(conn)
		return nil, fmt.Errorf("lock NNTP command: %w", err)
	}
	if !ok {
		_ = conn.Close()
		return nil, ErrBusy
	}
	var pid int
	if err := conn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		_ = releaseLocks(conn, key)
		return nil, fmt.Errorf("identify NNTP lock session: %w", err)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	s := &Session{
		manager: m, command: command, conn: conn, key: key, pid: pid,
		cancel: cancel, done: make(chan struct{}), active: make(map[*endpoint]*commandPool),
	}
	s.ctx = context.WithValue(ctx, sessionContextKey{}, s)
	go s.monitor()
	return s, nil
}

func (s *Session) Context() context.Context { return s.ctx }

func (s *Session) Conn() *sql.Conn { return s.conn }

func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		s.cancel(nil)
		<-s.done
		keys := make([]lockKey, 0, len(s.active)+1)
		for _, pool := range s.active {
			keys = append(keys, pool.key)
		}
		keys = append(keys, s.key)
		s.closeErr = releaseLocks(s.conn, keys...)
	})
	return s.closeErr
}

func (s *Session) monitor() {
	defer close(s.done)
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, pool := range s.active {
			pool.connections.close()
		}
	}()
	ticker := time.NewTicker(healthInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if err := s.check(); err != nil {
				s.cancel(fmt.Errorf("%w: %w", ErrSessionLost, err))
				return
			}
			s.mu.Lock()
			pools := make([]*commandPool, 0, len(s.active))
			for _, pool := range s.active {
				pools = append(pools, pool)
			}
			s.mu.Unlock()
			for _, pool := range pools {
				ctx, cancel := context.WithTimeout(s.ctx, sqlTimeout)
				_ = pool.refresh(ctx)
				cancel()
			}
		}
	}
}

func (s *Session) check() error {
	ctx, cancel := context.WithTimeout(s.ctx, sqlTimeout)
	defer cancel()
	conn, err := s.manager.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	ok, err := s.key.exists(ctx, conn, s.pid)
	if err == nil && !ok {
		err = errors.New("advisory lock is no longer held")
	}
	return err
}

func (s *Session) provider(ctx context.Context, e *endpoint) (*commandPool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := context.Cause(s.ctx); err != nil {
		return nil, err
	}
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	if pool := s.active[e]; pool != nil {
		return pool, nil
	}
	key := lockKey{namespace: e.lockID, id: int32(s.command)}
	locked, err := key.try(ctx, s.conn)
	if err != nil {
		s.cancel(fmt.Errorf("%w: register active NNTP command: %w", ErrSessionLost, err))
		return nil, context.Cause(s.ctx)
	}
	if !locked {
		return nil, fmt.Errorf("%w: another session is registered for this provider and command", ErrBusy)
	}
	p := &commandPool{endpoint: e, command: s.command, key: key, gate: make(chan struct{}, 1)}
	p.connections = newPool(0, func(ctx context.Context) (*socket, error) {
		return e.dial(ctx, s.command, p.disableCompression.Load())
	})
	s.active[e] = p
	return p, nil
}

type commandPool struct {
	endpoint           *endpoint
	command            Command
	key                lockKey
	gate               chan struct{}
	connections        *pool
	disableCompression atomic.Bool

	mu           sync.Mutex
	reducedUntil time.Time
	reducedSize  int
	loginDelay   time.Duration
	lastOpen     int
}

func (p *commandPool) reduce(size int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reducedSize = size
	p.reducedUntil = time.Now().Add(p.endpoint.manager.wait)
}

func (p *commandPool) loginBackoff() {
	p.mu.Lock()
	defer p.mu.Unlock()
	pool := p.connections
	pool.mu.Lock()
	defer pool.mu.Unlock()
	// Back off once per failed wave, not once per socket in the wave.
	now := time.Now()
	open := len(pool.open)
	switch {
	case p.loginDelay == 0 || open > p.lastOpen:
		p.loginDelay = p.endpoint.manager.wait
	case !now.Before(p.reducedUntil):
		p.loginDelay = min(2*p.loginDelay, time.Minute)
	}
	p.lastOpen = open
	p.reducedSize = max(1, open+pool.opening)
	p.reducedUntil = now.Add(p.loginDelay)
	if pool.limit > p.reducedSize {
		pool.limit = p.reducedSize
		pool.notify()
	}
}

func (p *commandPool) refresh(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	e := p.endpoint
	if e.Connections == 1 {
		p.connections.setLimit(1)
		return nil
	}
	rows, err := e.manager.db.QueryContext(ctx, `SELECT objid::bigint,
		floor(extract(epoch FROM statement_timestamp()) / 2)::bigint `+advisoryLocks+
		" AND objid::bigint BETWEEN $2 AND $3 AND mode = 'ExclusiveLock'", uint32(e.lockID), Retrieve, lastCommand)
	if err != nil {
		return fmt.Errorf("read active NNTP commands: %w", err)
	}
	defer rows.Close()
	var active uint8
	var rotation int64
	for rows.Next() {
		var command uint8
		if err := rows.Scan(&command, &rotation); err != nil {
			return fmt.Errorf("read active NNTP command: %w", err)
		}
		active |= 1 << command
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read active NNTP commands: %w", err)
	}
	// Each process uses the same rotation, including when a command is waiting for its first slot.
	limit := backgroundShare(e.Connections-e.reserve, active, p.command, rotation)
	if time.Now().Before(p.reducedUntil) {
		limit = min(limit, p.reducedSize)
	} else if p.command == Enrich && p.reducedSize > 0 && limit > 0 {
		// Probe a few slots at a time instead of replaying the initial login burst.
		p.connections.mu.Lock()
		open := len(p.connections.open)
		p.connections.mu.Unlock()
		if open >= limit {
			p.reducedSize, p.loginDelay = 0, 0
		} else {
			probes := 4
			if p.loginDelay > p.endpoint.manager.wait && open <= p.lastOpen {
				probes = 1
			}
			limit = min(limit, open+probes)
		}
	}
	p.connections.setLimit(limit)
	return nil
}

func backgroundShare(slots int, active uint8, command Command, rotation int64) int {
	count, index := 0, -1
	for candidate := Retrieve; candidate <= lastCommand; candidate++ {
		if active&(1<<candidate) != 0 {
			if candidate == command {
				index = count
			}
			count++
		}
	}
	if index < 0 {
		return 0
	}
	offset := int(rotation % int64(count))
	share := slots / count
	if (index-offset+count)%count < slots%count {
		share++
	}
	return share
}
