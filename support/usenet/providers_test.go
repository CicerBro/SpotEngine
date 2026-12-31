package usenet

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"app/nntp"
	"app/nntp/nntptest"
)

func TestBackgroundSharesRotateTheExtraSlot(t *testing.T) {
	active := uint8((1 << Retrieve) | (1 << Enrich) | (1 << Precache))
	for round := int64(0); round < 3; round++ {
		for i, command := range []Command{Retrieve, Enrich, Precache} {
			want := 5
			if int64(i) == round {
				want++
			}
			if share := backgroundShare(16, active, command, round); share != want {
				t.Fatalf("round %d command %d: share %d, want %d", round, command, share, want)
			}
			if share := backgroundShare(1, active, command, round); share != want-5 {
				t.Fatalf("round %d command %d: share %d for a single background slot", round, command, share)
			}
		}
	}
	for connections, want := range map[int]int{1: 0, 2: 1, 3: 1, 8: 4, 20: 4} {
		manager := New(nil, Config{Connections: connections, Primary: Provider{NNTP: nntp.Config{Address: "127.0.0.1:119"}}})
		if got := manager.primary.reserve; got != want {
			t.Errorf("%d total connections: HTTP reserve %d, want %d", connections, got, want)
		}
	}
}

func TestGroupKeepsHealthySocketsAfterPartialLoginFailure(t *testing.T) {
	db := providerTestDatabase(t)
	greeting := nntptest.Step{Reply: []string{"200 Ready\r\n"}}
	group := nntptest.Step{Command: "GROUP test.group", Reply: []string{"211 100 1 100 test.group\r\n"}}
	address := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting, {Command: "AUTHINFO USER fixture", Wait: make(chan struct{})}},
		[]nntptest.Step{greeting, {Command: "AUTHINFO USER fixture", Reply: []string{"502 Too many connections\r\n"}}},
		[]nntptest.Step{greeting, {Command: "AUTHINFO USER fixture", Reply: []string{"281 OK\r\n"}}, group},
	)
	manager := New(db, Config{
		Primary:     Provider{NNTP: nntp.Config{Address: address, Username: "fixture", Password: "dummy", ReadTimeout: 200 * time.Millisecond}},
		Connections: 4, WebConnections: 1,
	})
	t.Cleanup(manager.Close)
	session := providerTestSession(t, manager, Retrieve)
	for range 2 {
		batch := providerTestBatch(t, manager, session.Context(), Retrieve, "test.group")
		if batch.Size() != 1 || batch.Group().Last != 100 {
			t.Fatalf("available connections %d, group %+v", batch.Size(), batch.Group())
		}
		batch.Close()
	}
}

func TestLoginBackoffSlowsRepeatedFailuresUntilCapacityRecovers(t *testing.T) {
	p := commandPool{
		endpoint:    &endpoint{manager: &Manager{wait: 5 * time.Second}},
		connections: newPool(43, nil),
	}
	for _, delay := range []time.Duration{5, 10, 20, 40, 60, 60} {
		p.reducedUntil = time.Time{}
		for range 4 {
			p.loginBackoff()
		}
		if p.loginDelay != delay*time.Second {
			t.Fatalf("cooldown %v, want %ds", p.loginDelay, delay)
		}
	}
	p.connections.open[&socket{}] = struct{}{}
	p.loginBackoff()
	if p.loginDelay != 5*time.Second {
		t.Fatalf("new connection did not reset the cooldown: %v", p.loginDelay)
	}
}

func TestEnrichmentRecoversFromSevenToFortyThreeConnections(t *testing.T) {
	db := providerTestDatabase(t)
	server := newServer(t, healthyServer)
	manager := New(db, Config{
		Primary:     Provider{NNTP: nntp.Config{Address: server.address, Username: "fixture", ReadTimeout: 200 * time.Millisecond}},
		Connections: 44, WebConnections: 1, CapacityWait: 250 * time.Millisecond,
	})
	t.Cleanup(manager.Close)
	session := providerTestSession(t, manager, Enrich)
	batch := providerTestBatch(t, manager, session.Context(), Enrich, "")
	healthy := takeLeases(t, batch, 7)
	server.stallLogin.Store(true)
	if _, err := batch.Acquire(session.Context()); !errors.Is(err, nntp.ErrLoginTimeout) {
		t.Fatalf("expected login timeout, got %v", err)
	}
	for _, lease := range healthy {
		lease.Release()
	}
	batch.Close()

	server.stallLogin.Store(false)
	reduced := providerTestBatch(t, manager, session.Context(), Enrich, "")
	if reduced.Size() != 7 {
		t.Fatalf("expected seven healthy sockets, got %d", reduced.Size())
	}
	reduced.Close()
	size := 7
	within(t, func() bool {
		next := providerTestBatch(t, manager, session.Context(), Enrich, "")
		defer next.Close()
		if next.Size() == size {
			return false
		}
		if next.Size() < size || next.Size() > size+4 {
			t.Fatalf("unexpected capacity change from %d to %d", size, next.Size())
		}
		size = next.Size()
		for _, lease := range takeLeases(t, next, size) {
			lease.Release()
		}
		return size == 43
	})
	if server.logins.Load() != 44 {
		t.Fatalf("expected one failed login and 43 healthy ones, got %d attempts", server.logins.Load())
	}
}

func TestRetrievalGroupCacheRefreshesOnExpiryOrGroupChange(t *testing.T) {
	db := providerTestDatabase(t)
	server := newServer(t, healthyServer)
	manager := providerTestManager(t, db, server, 2, 1)
	session := providerTestSession(t, manager, Retrieve)
	for i, step := range []struct {
		group  string
		checks int
	}{
		{"first.group", 1},
		{"first.group", 0},
		{"first.group", 1},
		{"second.group", 1},
	} {
		batch := providerTestBatch(t, manager, session.Context(), Retrieve, step.group)
		if batch.GroupChecks() != step.checks || batch.Group().Name != step.group {
			t.Fatalf("batch %d selected %+v with %d checks", i, batch.Group(), batch.GroupChecks())
		}
		lease, err := batch.Acquire(session.Context())
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			lease.socket.groupAt = time.Now().Add(-groupRefreshInterval)
		}
		lease.Release()
		batch.Close()
	}
	if server.opened.Load() != 1 {
		t.Fatal("expected a single reused connection")
	}
}

func TestGroupChecksLagAndReplacementCoverage(t *testing.T) {
	db := providerTestDatabase(t)
	server := newServer(t, func(id int) (bool, int, int) {
		switch id {
		case 1:
			return true, 10, 2000
		case 2:
			return true, 15, 1900
		case 3, 4:
			return true, 15, 1899
		case 5:
			return true, 16, 2000
		default:
			return true, 14, 2010
		}
	})
	manager := providerTestManager(t, db, server, 4, 1)
	session := providerTestSession(t, manager, Retrieve)
	batch := providerTestBatch(t, manager, session.Context(), Retrieve, "test.group")

	group := batch.Group()
	if batch.Size() != 2 || group.First != 15 || group.Last != 1900 {
		t.Fatalf("expected two usable backends covering 15-1900, got size %d and %+v", batch.Size(), group)
	}
	for range 2 {
		lease, err := batch.AcquireFresh(session.Context())
		if lease != nil {
			lease.Discard()
		}
		if !errors.Is(err, ErrCoverage) {
			t.Fatalf("expected invalid replacement to be discarded, got %v", err)
		}
	}
	lease, err := batch.AcquireFresh(session.Context())
	if err != nil {
		t.Fatal(err)
	}
	lease.Release()
}

func TestEnrichmentCancellationClosesSocketsBeforeRestart(t *testing.T) {
	db := providerTestDatabase(t)
	server := newServer(t, healthyServer)
	manager := New(db, Config{
		Primary:     Provider{NNTP: nntp.Config{Address: server.address, Username: "fixture"}},
		Connections: 4, WebConnections: 1,
	})
	t.Cleanup(manager.Close)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	session, err := manager.AcquireCommand(ctx, Enrich)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	batch := providerTestBatch(t, manager, session.Context(), Enrich, "")
	leases := takeLeases(t, batch, 2)
	server.stallLogin.Store(true)
	pending := takeAsync(batch)
	within(t, func() bool { return server.logins.Load() == 3 })
	leases[0].Release()
	cancel()
	select {
	case result := <-pending:
		if !errors.Is(result.err, context.Canceled) {
			t.Fatalf("interrupted login returned %v", result.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not interrupt login")
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	within(t, func() bool { return server.active.Load() == 0 })

	if server.quits.Load() != 1 {
		t.Fatalf("expected QUIT on the idle socket, got %d", server.quits.Load())
	}
	server.stallLogin.Store(false)
	restarted := providerTestSession(t, manager, Enrich)
	next := providerTestBatch(t, manager, restarted.Context(), Enrich, "")
	takeLeases(t, next, 3)
	if server.active.Load() != 3 {
		t.Fatal("restart did not regain all three connections")
	}
}

func TestCommandLockExcludesDuplicateAndCancelsDeadWriter(t *testing.T) {
	db := providerTestDatabase(t)
	server := newServer(t, healthyServer)
	manager := providerTestManager(t, db, server, 2, 1)
	other := providerTestManager(t, db, server, 2, 1)
	session := providerTestSession(t, manager, Retrieve)
	if _, err := other.AcquireCommand(t.Context(), Retrieve); !errors.Is(err, ErrBusy) {
		t.Fatalf("duplicate retrieval: got %v, want ErrBusy", err)
	}
	providerTestSession(t, other, Enrich)

	batch := providerTestBatch(t, manager, session.Context(), Retrieve, "")
	lease, err := batch.Acquire(session.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Discard()
	tx, err := session.Conn().BeginTx(session.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var pid int
	if err := tx.QueryRowContext(session.Context(), "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if pid != session.pid {
		t.Fatalf("writer backend %d does not own command lock held by %d", pid, session.pid)
	}
	var terminated bool
	if err := db.QueryRowContext(t.Context(), "SELECT pg_terminate_backend($1)", pid).Scan(&terminated); err != nil || !terminated {
		t.Fatalf("terminate test lock backend: %v, returned %t", err, terminated)
	}
	select {
	case <-session.Context().Done():
		if err := context.Cause(session.Context()); !errors.Is(err, ErrSessionLost) {
			t.Fatalf("command stopped with %v, expected ErrSessionLost", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("dead command lock did not cancel its run")
	}
	within(t, func() bool { return !lease.Conn.Usable() })
	if err := tx.Commit(); err == nil {
		t.Fatal("the old writer committed after losing its lock backend")
	}
	if err := session.Close(); err == nil {
		t.Fatal("loss of the lock session should make explicit unlock fail")
	}
	providerTestSession(t, other, Retrieve)
}

func TestCommandLockIsReleasedAfterProcessDeath(t *testing.T) {
	db := providerTestDatabase(t)
	var name string
	if err := db.QueryRowContext(t.Context(), "SELECT current_database()").Scan(&name); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestProviderLockProcess$")
	cmd.Env = append(os.Environ(), "SPOT_PROVIDER_LOCK_PROCESS_URL="+providerTestURL(t, name))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "provider lock ready" {
		t.Fatalf("child did not acquire the advisory lock: %q, %v", line, err)
	}
	manager := New(db, Config{})
	if _, err := manager.AcquireCommand(t.Context(), Retrieve); !errors.Is(err, ErrBusy) {
		t.Fatalf("parent should be blocked by child's command lock, got %v", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	var acquired *Session
	within(t, func() bool {
		var err error
		acquired, err = manager.AcquireCommand(t.Context(), Retrieve)
		if err != nil && !errors.Is(err, ErrBusy) {
			t.Fatal(err)
		}
		return acquired != nil
	})
	if err := acquired.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestProviderLockProcess(t *testing.T) {
	dsn := os.Getenv("SPOT_PROVIDER_LOCK_PROCESS_URL")
	if dsn == "" {
		return
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	manager := New(db, Config{})
	session := providerTestSession(t, manager, Retrieve)
	fmt.Println("provider lock ready")
	<-session.Context().Done()
}

func TestWebReserveAndBackgroundHandoffAcrossManagers(t *testing.T) {
	db := providerTestDatabase(t)
	server := newServer(t, healthyServer)
	first := providerTestManager(t, db, server, 20, 4)
	second := providerTestManager(t, db, server, 20, 4)
	third := providerTestManager(t, db, server, 20, 4)
	retrieve := providerTestSession(t, first, Retrieve)
	read := providerTestBatch(t, first, retrieve.Context(), Retrieve, "test.group")
	if read.Size() != 16 {
		t.Fatalf("retrieve gets %d slots, want 16", read.Size())
	}
	retrievalLeases := takeLeases(t, read, 16)

	web := providerTestBatch(t, third, t.Context(), Web, "")
	takeLeases(t, web, 4)
	blockedWeb := providerTestBatch(t, second, t.Context(), Web, "")
	quick, cancel := context.WithTimeout(t.Context(), 125*time.Millisecond)
	defer cancel()
	if _, err := blockedWeb.Acquire(quick); !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, ErrCapacity) {
		t.Fatalf("fifth Web socket should wait across processes, got %v", err)
	}

	enrich := providerTestSession(t, second, Enrich)
	details := providerTestBatch(t, second, enrich.Context(), Enrich, "test.group")
	if details.Size() != 8 {
		t.Fatalf("joining enrich gets %d slots, want 8", details.Size())
	}
	within(t, func() bool { return server.active.Load() == 28 })
	t.Logf("handoff held %d NNTP sockets and %d PostgreSQL sessions", server.active.Load(), db.Stats().InUse)
	for _, lease := range retrievalLeases {
		lease.Release()
	}
	read.Close()
	read = providerTestBatch(t, first, retrieve.Context(), Retrieve, "test.group")
	if read.Size() != 8 {
		t.Fatalf("retrieve after handoff gets %d slots, want 8", read.Size())
	}
	within(t, func() bool { return server.active.Load() == 20 })

	precache := providerTestSession(t, third, Precache)
	files := providerTestBatch(t, third, precache.Context(), Precache, "test.group")
	read.Close()
	details.Close()
	read = providerTestBatch(t, first, retrieve.Context(), Retrieve, "test.group")
	details = providerTestBatch(t, second, enrich.Context(), Enrich, "test.group")
	within(t, func() bool {
		a, _ := read.pool.state()
		b, _ := details.pool.state()
		c, _ := files.pool.state()
		shares := []int{a, b, c}
		slices.Sort(shares)
		return slices.Equal(shares, []int{5, 5, 6}) && server.active.Load() <= 20
	})
	t.Logf("three-command steady state held %d NNTP sockets and %d PostgreSQL sessions", server.active.Load(), db.Stats().InUse)

	fourth := providerTestManager(t, db, server, 20, 4)
	reports := providerTestSession(t, fourth, Reports)
	headers := providerTestBatch(t, fourth, reports.Context(), Reports, "test.group")
	if headers.Size() != 4 {
		t.Fatalf("joining report retrieval gets %d slots, want 4", headers.Size())
	}
}

func TestProviderQuotaRetriesAreBounded(t *testing.T) {
	db := providerTestDatabase(t)
	server := newServer(t, func(id int) (bool, int, int) {
		return id > 2, 10, 2000
	})
	manager := providerTestManager(t, db, server, 2, 1)
	batch := providerTestBatch(t, manager, t.Context(), Web, "")
	start := time.Now()
	lease, err := batch.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	lease.Release()
	if server.opened.Load() != 3 || time.Since(start) < 70*time.Millisecond {
		t.Fatalf("expected two backed-off refusals before success, opened %d in %v", server.opened.Load(), time.Since(start))
	}

	full := newServer(t, func(int) (bool, int, int) { return false, 0, 0 })
	blocked := providerTestManager(t, db, full, 2, 1)
	blocked.wait = 150 * time.Millisecond
	attempt := providerTestBatch(t, blocked, t.Context(), Web, "")
	start = time.Now()
	_, err = attempt.Acquire(t.Context())
	if !errors.Is(err, ErrCapacity) || !errors.Is(err, nntp.ErrQuota) {
		t.Fatalf("expected bounded quota error, got %v", err)
	}
	if full.opened.Load() < 2 || time.Since(start) > time.Second {
		t.Fatalf("quota backoff opened %d connections over %v", full.opened.Load(), time.Since(start))
	}
}

func TestQuotaDuringHandoffDefersUntilThePreviousPoolShrinks(t *testing.T) {
	db := providerTestDatabase(t)
	var server *testServer
	var refusals atomic.Int32
	ready := make(chan struct{})
	server = newServer(t, func(int) (bool, int, int) {
		<-ready
		if server.active.Load() >= 4 {
			refusals.Add(1)
			return false, 0, 0
		}
		return true, 10, 2000
	})
	close(ready)
	first := providerTestManager(t, db, server, 4, 1)
	second := providerTestManager(t, db, server, 4, 1)
	retrieve := providerTestSession(t, first, Retrieve)
	enrich := providerTestSession(t, second, Enrich)
	read := providerTestBatch(t, first, retrieve.Context(), Retrieve, "test.group")
	leases := takeLeases(t, read, 3)
	web := providerTestBatch(t, first, t.Context(), Web, "")
	takeLeases(t, web, 1)

	type result struct {
		batch *Batch
		err   error
	}
	resultCh := make(chan result, 1)
	go func() {
		batch, err := second.BeginBatch(enrich.Context(), Enrich, second.Primary(), "test.group")
		resultCh <- result{batch, err}
	}()
	within(t, func() bool { return refusals.Load() > 0 })
	for _, lease := range leases {
		lease.Release()
	}
	read.Close()
	read = providerTestBatch(t, first, retrieve.Context(), Retrieve, "test.group")

	select {
	case outcome := <-resultCh:
		if outcome.err != nil {
			t.Fatal(outcome.err)
		}
		defer outcome.batch.Close()
		if outcome.batch.Size()+read.Size() < 2 || outcome.batch.Size()+read.Size() > 4 {
			t.Fatalf("unexpected handoff shares: %d and %d", outcome.batch.Size(), read.Size())
		}
	case <-time.After(4 * time.Second):
		t.Fatal("joining command did not retry after quota refusal")
	}
}

func TestSingleSlotPrefersAWaitingWebRequestAtHandoff(t *testing.T) {
	db := providerTestDatabase(t)
	server := newServer(t, healthyServer)
	first := providerTestManager(t, db, server, 1, 4)
	second := providerTestManager(t, db, server, 1, 4)
	retrieve := providerTestSession(t, first, Retrieve)
	enrich := providerTestSession(t, second, Enrich)
	read := providerTestBatch(t, first, retrieve.Context(), Retrieve, "")
	leases := takeLeases(t, read, 1)
	details := providerTestBatch(t, second, enrich.Context(), Enrich, "")
	web := providerTestBatch(t, second, t.Context(), Web, "")
	webResult := takeAsync(web)
	key := lockKey{namespace: first.primary.lockID, id: webWaitKey}
	waitConn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer waitConn.Close()
	within(t, func() bool {
		ok, err := key.exists(t.Context(), waitConn, 0)
		return err == nil && ok
	})
	commandResult := takeAsync(details)
	leases[0].Release()
	read.Close()

	select {
	case result := <-webResult:
		if result.err != nil {
			t.Fatal(result.err)
		}
		select {
		case other := <-commandResult:
			t.Fatalf("another command took the occupied HTTP slot: %v", other.err)
		default:
		}
		result.lease.Release()
	case result := <-commandResult:
		t.Fatalf("waiting HTTP request lost priority: %v", result.err)
	case <-time.After(4 * time.Second):
		t.Fatal("HTTP never acquired the shared connection")
	}
	select {
	case result := <-commandResult:
		if result.err != nil {
			t.Fatal(result.err)
		}
		result.lease.Release()
	case <-time.After(4 * time.Second):
		t.Fatal("background command never resumed after HTTP")
	}
}

type takeResult struct {
	lease *Lease
	err   error
}

func takeAsync(b *Batch) <-chan takeResult {
	result := make(chan takeResult, 1)
	go func() {
		lease, err := b.Acquire(b.ctx)
		result <- takeResult{lease, err}
	}()
	return result
}

func takeLeases(t *testing.T, batch *Batch, count int) []*Lease {
	t.Helper()
	leases := make([]*Lease, 0, count)
	for range count {
		lease, err := batch.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		leases = append(leases, lease)
		t.Cleanup(lease.Discard)
	}
	return leases
}

func within(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition did not become true")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func providerTestManager(t *testing.T, db *sql.DB, server *testServer, connections, reserve int) *Manager {
	t.Helper()
	manager := New(db, Config{
		Primary:     Provider{NNTP: nntp.Config{Address: server.address, ReadTimeout: time.Second}},
		Connections: connections, WebConnections: reserve,
	})
	t.Cleanup(manager.Close)
	return manager
}

func providerTestSession(t *testing.T, manager *Manager, command Command) *Session {
	t.Helper()
	session, err := manager.AcquireCommand(t.Context(), command)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func providerTestBatch(t *testing.T, manager *Manager, ctx context.Context, command Command, group string) *Batch {
	t.Helper()
	batch, err := manager.BeginBatch(ctx, command, manager.Primary(), group)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(batch.Close)
	return batch
}

var databaseID atomic.Int64

func providerTestDatabase(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("SPOT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set SPOT_TEST_DATABASE_URL to run provider integration tests")
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	name := fmt.Sprintf("spotproviders_%d_%d", os.Getpid(), databaseID.Add(1))
	if _, err := admin.ExecContext(t.Context(), "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(ctx, "DROP DATABASE "+name); err != nil {
			t.Error(err)
		}
	})
	db, err := sql.Open("pgx", providerTestURL(t, name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func providerTestURL(t *testing.T, name string) string {
	t.Helper()
	testURL, err := url.Parse(os.Getenv("SPOT_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	testURL.Path = "/" + name
	return testURL.String()
}

type testServer struct {
	address    string
	active     atomic.Int32
	opened     atomic.Int32
	logins     atomic.Int32
	stallLogin atomic.Bool
	quits      atomic.Int32
}

func healthyServer(int) (bool, int, int) { return true, 10, 2000 }

func newServer(t *testing.T, handle func(id int) (accept bool, first int, last int)) *testServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &testServer{address: listener.Addr().String()}
	var mu sync.Mutex
	connections := make(map[net.Conn]struct{})
	var running sync.WaitGroup
	acceptDone := make(chan struct{})
	running.Go(func() {
		defer close(acceptDone)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			accept, first, last := handle(int(server.opened.Add(1)))
			mu.Lock()
			connections[conn] = struct{}{}
			mu.Unlock()
			running.Go(func() {
				defer func() {
					_ = conn.Close()
					mu.Lock()
					delete(connections, conn)
					mu.Unlock()
				}()
				if !accept {
					_, _ = fmt.Fprint(conn, "400 Too many connections\r\n")
					return
				}
				server.active.Add(1)
				defer server.active.Add(-1)
				if _, err := fmt.Fprint(conn, "200 ready\r\n"); err != nil {
					return
				}
				scanner := bufio.NewScanner(conn)
				for scanner.Scan() {
					if scanner.Text() == "QUIT" {
						server.quits.Add(1)
						_, _ = fmt.Fprint(conn, "205 closing\r\n")
						return
					}
					if scanner.Text() == "AUTHINFO USER fixture" {
						stall := server.stallLogin.Load()
						server.logins.Add(1)
						if !stall {
							_, _ = fmt.Fprint(conn, "281 OK\r\n")
						}
						continue
					}
					if group, ok := strings.CutPrefix(scanner.Text(), "GROUP "); ok {
						if _, err := fmt.Fprintf(conn, "211 %d %d %d %s\r\n", last-first+1, first, last, group); err != nil {
							return
						}
					}
				}
			})
		}
	})
	t.Cleanup(func() {
		_ = listener.Close()
		<-acceptDone
		mu.Lock()
		for conn := range connections {
			_ = conn.Close()
		}
		mu.Unlock()
		running.Wait()
	})
	return server
}
