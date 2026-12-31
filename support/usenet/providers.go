package usenet

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"app/nntp"
)

type Command uint8

const (
	Web Command = iota
	Retrieve
	Enrich
	Precache
	Reports
	lastCommand = Reports
)

var (
	ErrBusy        = errors.New("command already running")
	ErrCapacity    = errors.New("NNTP provider capacity unavailable")
	ErrCoverage    = errors.New("NNTP connection cannot cover the batch range")
	ErrSessionLost = errors.New("NNTP advisory lock session lost")
	ErrProvider    = errors.New("NNTP provider is not configured")
)

const (
	defaultConnections = 20
	defaultWebReserve  = 4
	defaultWait        = 5 * time.Second
)

type Provider struct {
	Name         string
	NNTP         nntp.Config
	AutoPipeline bool
	Connections  int
}

type Config struct {
	Primary        Provider
	Fallback       Provider
	Group          string
	ReportGroup    string
	Connections    int
	WebConnections int
	CapacityWait   time.Duration
}

type Manager struct {
	db          *sql.DB
	primary     *endpoint
	fallback    *endpoint
	group       string
	reportGroup string
	wait        time.Duration
}

type endpoint struct {
	Provider
	manager *Manager
	lockID  int32
	reserve int
	web     *pool
	webWait webWaiters
}

func New(db *sql.DB, config Config) *Manager {
	if config.Connections <= 0 {
		config.Connections = defaultConnections
	}
	if config.WebConnections <= 0 {
		config.WebConnections = defaultWebReserve
	}
	if config.Group == "" {
		config.Group = "free.pt"
	}
	if config.ReportGroup == "" {
		config.ReportGroup = "free.willey"
	}
	if config.CapacityWait <= 0 {
		config.CapacityWait = defaultWait
	}
	manager := &Manager{db: db, group: config.Group, reportGroup: config.ReportGroup, wait: config.CapacityWait}
	manager.primary = manager.newEndpoint(config.Primary, "primary", config)
	manager.fallback = manager.newEndpoint(config.Fallback, "fallback", config)
	if manager.primary != nil && manager.fallback != nil && manager.primary.lockID == manager.fallback.lockID {
		manager.fallback = nil
	}
	return manager
}

func (m *Manager) newEndpoint(provider Provider, name string, config Config) *endpoint {
	if provider.NNTP.Address == "" {
		return nil
	}
	if provider.Name == "" {
		provider.Name = name
	}
	if provider.Connections <= 0 {
		provider.Connections = config.Connections
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte("SpotEngine NNTP\x00" + strings.ToLower(provider.NNTP.Address) + "\x00" + provider.NNTP.Username))
	e := &endpoint{
		Provider: provider,
		manager:  m,
		lockID:   int32(hash.Sum32() | 1<<31),
		reserve:  min(config.WebConnections, provider.Connections/2),
	}
	e.web = newPool(max(1, e.reserve), func(ctx context.Context) (*socket, error) {
		return e.dial(ctx, Web, false)
	})
	e.web.noIdle = provider.Connections == 1
	return e
}

func (m *Manager) Primary() string {
	if m.primary == nil {
		return ""
	}
	return m.primary.Name
}

func (m *Manager) Fallback() string {
	if m.fallback == nil {
		return ""
	}
	return m.fallback.Name
}

func (m *Manager) Group() string { return m.group }

func (m *Manager) ReportGroup() string { return m.reportGroup }

func (m *Manager) Close() {
	if m.primary != nil {
		m.primary.web.close()
	}
	if m.fallback != nil {
		m.fallback.web.close()
	}
}

func (m *Manager) find(name string) (*endpoint, error) {
	if m.primary != nil && name == m.primary.Name {
		return m.primary, nil
	}
	if m.fallback != nil && name == m.fallback.Name {
		return m.fallback, nil
	}
	return nil, fmt.Errorf("%w: %q", ErrProvider, name)
}

func (e *endpoint) dial(ctx context.Context, command Command, disableCompression bool) (*socket, error) {
	var claim *slot
	if command == Web || e.Connections == 1 {
		var err error
		claim, err = e.trySlot(ctx, command)
		if err != nil {
			return nil, err
		}
	}
	cfg := e.NNTP
	if disableCompression {
		cfg.Compression = false
	}
	started := time.Now()
	conn, err := nntp.Dial(ctx, cfg)
	if err != nil {
		claim.close()
		role := "primary"
		if e == e.manager.fallback {
			role = "fallback"
		}
		return nil, fmt.Errorf("opening %s connection failed after %s: %w", role, time.Since(started).Round(time.Millisecond), err)
	}
	socket := &socket{conn: conn, slot: claim}
	if claim != nil {
		claim.watch(socket.close)
	}
	return socket, nil
}
