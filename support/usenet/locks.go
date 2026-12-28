package usenet

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	commandNamespace int32 = 0x53504f54
	singleSlot       int32 = 10
	webWaitKey       int32 = 11
	firstWebSlot     int32 = 20
	healthInterval         = time.Second
	sqlTimeout             = 2 * time.Second
)

const advisoryLocks = `
	FROM pg_catalog.pg_locks
	WHERE locktype = 'advisory'
	  AND database = (SELECT oid FROM pg_catalog.pg_database WHERE datname = current_database())
	  AND objsubid = 2 AND granted AND classid::bigint = $1`

type lockKey struct {
	namespace, id int32
	shared        bool
}

func (k lockKey) try(ctx context.Context, conn *sql.Conn) (bool, error) {
	query := "SELECT pg_try_advisory_lock($1, $2)"
	if k.shared {
		query = "SELECT pg_try_advisory_lock_shared($1, $2)"
	}
	var locked bool
	err := conn.QueryRowContext(ctx, query, k.namespace, k.id).Scan(&locked)
	return locked, err
}

func (k lockKey) exists(ctx context.Context, conn *sql.Conn, owner int) (bool, error) {
	var exists bool
	err := conn.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 "+advisoryLocks+
		" AND objid::bigint = $2 AND ($3::integer = 0 OR pid = CASE WHEN $3 = -1 THEN pg_backend_pid() ELSE $3 END))",
		uint32(k.namespace), uint32(k.id), owner,
	).Scan(&exists)
	return exists, err
}

func (k lockKey) unlock(ctx context.Context, conn *sql.Conn) error {
	query := "SELECT pg_advisory_unlock($1, $2)"
	if k.shared {
		query = "SELECT pg_advisory_unlock_shared($1, $2)"
	}
	var unlocked bool
	if err := conn.QueryRowContext(ctx, query, k.namespace, k.id).Scan(&unlocked); err != nil {
		return err
	}
	if !unlocked {
		return errors.New("PostgreSQL session no longer holds the advisory lock")
	}
	return nil
}

func releaseLocks(conn *sql.Conn, keys ...lockKey) error {
	ctx, cancel := context.WithTimeout(context.Background(), sqlTimeout)
	defer cancel()
	for _, key := range keys {
		if err := key.unlock(ctx, conn); err != nil {
			discardConnection(conn)
			return fmt.Errorf("unlock PostgreSQL advisory lock: %w", err)
		}
	}
	return conn.Close()
}

func discardConnection(conn *sql.Conn) {
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close()
}

type slot struct {
	conn   *sql.Conn
	key    lockKey
	cancel context.CancelFunc
}

func (s *slot) watch(disconnect func()) {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	go func() {
		ticker := time.NewTicker(healthInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				check, cancel := context.WithTimeout(ctx, sqlTimeout)
				ok, err := s.key.exists(check, s.conn, -1)
				cancel()
				if err != nil || !ok {
					disconnect()
					return
				}
			}
		}
	}()
}

func (s *slot) close() {
	if s == nil {
		return
	}
	if s.cancel != nil {
		s.cancel()
	}
	_ = releaseLocks(s.conn, s.key)
}

func (e *endpoint) trySlot(ctx context.Context, command Command) (*slot, error) {
	if e.manager.db == nil {
		return nil, errors.New("NNTP provider requires PostgreSQL advisory locks")
	}
	ctx, cancel := context.WithTimeout(ctx, sqlTimeout)
	defer cancel()
	conn, err := e.manager.db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("reserve PostgreSQL session for NNTP capacity: %w", err)
	}
	first, count := firstWebSlot, int32(e.reserve)
	if e.Connections == 1 {
		first, count = singleSlot, 1
	}
	for i := int32(0); i < count; i++ {
		key := lockKey{namespace: e.lockID, id: first + i}
		locked, err := key.try(ctx, conn)
		if err != nil {
			discardConnection(conn)
			return nil, fmt.Errorf("claim NNTP provider slot: %w", err)
		}
		if !locked {
			continue
		}
		slot := &slot{conn: conn, key: key}
		if e.Connections != 1 || command == Web {
			return slot, nil
		}
		waitKey := lockKey{namespace: e.lockID, id: webWaitKey, shared: true}
		waiting, err := waitKey.exists(ctx, conn, 0)
		if err != nil {
			discardConnection(conn)
			return nil, fmt.Errorf("check HTTP waiters for NNTP provider: %w", err)
		}
		if waiting {
			slot.close()
			return nil, ErrCapacity
		}
		return slot, nil
	}
	_ = conn.Close()
	return nil, ErrCapacity
}

type webWaiters struct {
	mu    sync.Mutex
	count int
	claim *slot
}

func (w *webWaiters) register(ctx context.Context, e *endpoint) (func(), error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.count == 0 {
		if e.manager.db == nil {
			return nil, errors.New("NNTP provider requires PostgreSQL advisory locks")
		}
		ctx, cancel := context.WithTimeout(ctx, sqlTimeout)
		defer cancel()
		conn, err := e.manager.db.Conn(ctx)
		if err != nil {
			return nil, fmt.Errorf("reserve PostgreSQL session for HTTP waiters: %w", err)
		}
		key := lockKey{namespace: e.lockID, id: webWaitKey, shared: true}
		ok, err := key.try(ctx, conn)
		if err != nil {
			discardConnection(conn)
			return nil, fmt.Errorf("register HTTP waiter for NNTP provider: %w", err)
		}
		if !ok {
			_ = conn.Close()
			return nil, ErrCapacity
		}
		w.claim = &slot{conn: conn, key: key}
	}
	w.count++
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.count--
		if w.count == 0 {
			w.claim.close()
			w.claim = nil
		}
	}, nil
}
