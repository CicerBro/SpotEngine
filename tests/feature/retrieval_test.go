package feature_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"database/sql"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.laravel.com/console"
	"go.laravel.com/date"
	"go.laravel.com/db"

	"app/commands"
	"app/nntp"
	"app/nntp/nntptest"
	"app/retrieval"
	"app/services"
	"app/spotnet"
	"app/spots"
	"app/support/usenet"
	"app/tests"
)

func TestRetrievalCommandReportsRunProgressAndAvailableHistory(t *testing.T) {
	client := tests.Committed(t)
	group := nntptest.Step{Command: "GROUP free.pt", Reply: []string{"211 7 11 17 free.pt\r\n"}}
	address := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), group, {Command: "XOVER 16-17", Reply: []string{"224 Overview\r\n" + overviewRow(17) + ".\r\n"}}},
		[]nntptest.Step{greeting(), group, overviewReply(15)},
		[]nntptest.Step{greeting(), group},
		[]nntptest.Step{greeting(), group, overviewReply(14)},
		[]nntptest.Step{greeting(), group, {Command: "XOVER 12-13", Reply: []string{"224 Overview\r\n.\r\n"}}},
		[]nntptest.Step{greeting(), {Command: "GROUP free.pt", Reply: []string{"211 8 10 17 free.pt\r\n"}},
			{Command: "XOVER 10-11", Reply: []string{"224 Overview\r\n" + overviewRow(11) + ".\r\n"}}},
	)
	manager := managerForRetrieval(t, client.Context(), address, "")
	services.From(client.Context()).Retrieval = retrieval.New(manager, retrieval.Config{InitialArticles: 3, BatchSize: 2})

	client.Command("spot:retrieve --batch-size=0").AssertFailed()
	client.Command("spot:retrieve --initial-scan -v").
		AssertSuccessful().
		AssertErrorOutputContains("Checking available article ranges").
		AssertErrorOutputContains("Articles 16-17 | 2/3 processed").
		AssertErrorOutputContains("Setup + GROUP ").
		AssertErrorOutputContains("| XOVER ").
		AssertErrorOutputContains("NNTP connection limit 1 | HEAD pipelining on").
		AssertErrorOutputContains("HEAD requests 0) | DB write ").
		AssertErrorOutputContains("articles/s | ETA ").
		AssertErrorOutputContains("5 left to backfill").
		AssertErrorOutputContains("Articles 15-15 | 3/3 processed").
		AssertErrorOutputContains("3 items processed, 2 added").
		AssertErrorOutputContains("Forward retrieval lag is 0").
		AssertErrorOutputContains("History left to backfill: 4")
	client.Command("spot:retrieve").
		AssertSuccessful().
		AssertErrorOutputMissing("Scan complete").
		AssertErrorOutputContains("History left to backfill: 4")
	client.Command("spot:retrieve --backfill --initial-scan --limit=1 -v").
		AssertSuccessful().
		AssertErrorOutputContains("Articles 14-14 | 1/1 processed").
		AssertErrorOutputContains("History left to backfill: 3")
	client.Command("spot:retrieve --backfill --initial-scan -v").
		AssertSuccessful().
		AssertErrorOutputContains("Articles 12-13 | 2/3 processed").
		AssertErrorOutputContains("Updating the total for this run").
		AssertErrorOutputContains("Articles 10-11 | 4/4 processed").
		AssertErrorOutputContains("History left to backfill: 0")
}

func TestEnrichmentCommandReportsCommittedProgressAndRemainingQueue(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	for _, id := range []string{"old@example.test", "new@example.test", "latest@example.test"} {
		seedRetrievalSpot(t, ctx, id)
	}
	address := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), headReply("HEAD <latest@example.test>", 0, "latest@example.test", true)},
		[]nntptest.Step{greeting(), headReply("HEAD <new@example.test>", 0, "new@example.test", true)},
		[]nntptest.Step{greeting(), headReply("HEAD <old@example.test>", 0, "old@example.test", true)},
	)
	manager := managerForRetrieval(t, ctx, address, "")
	services.From(ctx).Retrieval = retrieval.New(manager, retrieval.Config{BatchSize: 3})

	client.Command("spot:enrich --batch-size=-1").AssertFailed()
	client.Command("spot:enrich --batch-size=1 --limit=2 -v").
		AssertSuccessful().
		AssertErrorOutputContains("Checking spots eligible for enrichment").
		AssertErrorOutputContains("NNTP connection limit 1 | HEAD pipelining on").
		AssertErrorOutputContains("Spots 1-1 | 1/2 processed").
		AssertErrorOutputContains("spots/s | ETA ").
		AssertErrorOutputContains("1 enriched | ~2 left in queue").
		AssertErrorOutputContains("Select ").
		AssertErrorOutputContains("| HEAD ").
		AssertErrorOutputContains("| Processing + fallback ").
		AssertErrorOutputContains("| DB write ").
		AssertErrorOutputContains("Spots 2-2 | 2/2 processed").
		AssertErrorOutputContains("Enrichment complete at ").
		AssertErrorOutputContains("Estimated eligible spots left in queue: 1")
	client.Command("spot:enrich -v").
		AssertSuccessful().
		AssertErrorOutputContains("Spots 1-1 | 1/1 processed").
		AssertErrorOutputContains("Estimated eligible spots left in queue: 0")
	client.Command("spot:enrich").
		AssertSuccessful().
		AssertErrorOutputMissing("Enrichment complete at").
		AssertErrorOutputContains("No NNTP connections used").
		AssertErrorOutputContains("0 items processed")
}

func TestEnrichmentReportsLoginTimeoutBeforeFirstCommit(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	seedRetrievalSpot(t, ctx, "pending@example.test")
	address := nntptest.Listen(t, nil, []nntptest.Step{
		greeting(),
		{Command: "AUTHINFO USER fixture-login", Reply: []string{"381 password required\r\n"}},
		{Command: "AUTHINFO PASS fixture-secret", Wait: make(chan struct{})},
	})
	manager := usenet.New(db.From(ctx).Pool(), usenet.Config{
		Primary: usenet.Provider{NNTP: nntp.Config{
			Address: address, Username: "fixture-login", Password: "fixture-secret", ReadTimeout: 3 * time.Second,
		}},
		Connections: 2, WebConnections: 1,
	})
	t.Cleanup(manager.Close)
	services.From(ctx).Retrieval = retrieval.New(manager, retrieval.Config{})

	client.Command("spot:enrich -v").AssertFailed().
		AssertErrorOutputContains("Eligible: 1 | Planned: 1 | Fetching HEADs for spots 1-1").
		AssertErrorOutputContains("0 open, 1 opening").
		AssertErrorOutputContains("spots 1-1 not committed (0/1 HEADs completed").
		AssertErrorOutputContains("opening primary connection failed after").
		AssertErrorOutputContains("timed out during login (AUTHINFO PASS)").
		AssertErrorOutputContains("NNTP_CONNECTIONS").
		AssertErrorOutputMissing("fixture-login").
		AssertErrorOutputMissing("fixture-secret")
	client.AssertDatabaseHas("spots", db.Values{"message_id": "pending@example.test", "enrichment_state": "pending", "enrichment_attempts": 0})
}

func TestEnrichmentFinishesBatchWithOneLoginTimeout(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	const login = "AUTHINFO USER fixture"
	stalled := make(chan struct{}, 1)
	healthy := []nntptest.Step{greeting(), {Command: login, Wait: stalled, Reply: []string{"281 OK\r\n"}}}
	for i := range 8 {
		seedRetrievalSpot(t, ctx, fmt.Sprintf("spot%d@example.test", i))
		id := fmt.Sprintf("spot%d@example.test", 7-i)
		step := headReply("HEAD <"+id+">", 0, id, true)
		if i < 3 {
			// Keep the healthy socket busy past the other login's deadline.
			step.NoCommandFor = 120 * time.Millisecond
		}
		healthy = append(healthy, step)
	}
	address := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), {Command: login, Received: stalled, Wait: make(chan struct{})}},
		healthy,
	)
	manager := usenet.New(db.From(ctx).Pool(), usenet.Config{
		Primary: usenet.Provider{NNTP: nntp.Config{
			Address: address, Username: "fixture", ReadTimeout: 250 * time.Millisecond,
			Pipeline: true, Limits: nntp.Limits{PipelineDepth: 1},
		}},
		Connections: 3, WebConnections: 1,
	})
	t.Cleanup(manager.Close)
	services.From(ctx).Retrieval = retrieval.New(manager, retrieval.Config{})

	client.Command("spot:enrich --batch-size=4 -v").AssertSuccessful().
		AssertErrorOutputContains("NNTP connection limit 2").
		AssertErrorOutputContains("NNTP login timeouts: 1").
		AssertErrorOutputContains("NNTP connection limit 1").
		AssertErrorOutputContains("8 items processed, 0 added, 8 enriched")
	client.AssertDatabaseMissing("spots", db.Values{"enrichment_state": "pending"})
	client.AssertDatabaseMissing("spots", db.Values{"enrichment_state": "retryable"})
}

func TestEnrichmentRecoversCapacityDuringTheSameBatch(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	seedRetrievalSpot(t, ctx, "old@example.test")
	seedRetrievalSpot(t, ctx, "new@example.test")
	first := make(chan struct{}, 1)
	recovered := make(chan struct{}, 1)
	login := nntptest.Step{Command: "AUTHINFO USER fixture", Reply: []string{"281 OK\r\n"}}
	newest := headReply("HEAD <new@example.test>", 0, "new@example.test", true)
	oldest := headReply("HEAD <old@example.test>", 0, "old@example.test", true)
	// Only a replacement worker can finish while the first HEAD is outstanding.
	newest.Received, newest.Wait = first, recovered
	oldest.Received = recovered
	address := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), login, newest},
		[]nntptest.Step{greeting(), {Command: login.Command, Wait: first, Reply: []string{"502 Too many connections\r\n"}}},
		[]nntptest.Step{greeting(), login, oldest},
	)
	manager := usenet.New(db.From(ctx).Pool(), usenet.Config{
		Primary: usenet.Provider{NNTP: nntp.Config{
			Address: address, Username: "fixture", ReadTimeout: 5 * time.Second,
		}},
		Connections: 3, WebConnections: 1, CapacityWait: 100 * time.Millisecond,
	})
	t.Cleanup(manager.Close)
	services.From(ctx).Retrieval = retrieval.New(manager, retrieval.Config{})

	client.Command("spot:enrich --batch-size=2 -v").AssertSuccessful().
		AssertErrorOutputContains("2 open").
		AssertErrorOutputContains("Provider quota refusals: 1").
		AssertErrorOutputContains("2 items processed, 0 added, 2 enriched")
}

func TestEnrichmentTunesDepthWhileAdditionalLoginsAreRefused(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	healthy := []nntptest.Step{greeting()}
	var replies []string
	for i := range 100 {
		seedRetrievalSpot(t, ctx, fmt.Sprintf("probe%d@example.test", i))
		id := fmt.Sprintf("probe%d@example.test", 99-i)
		step := headReply("HEAD <"+id+">", 0, id, true)
		healthy = append(healthy, nntptest.Step{Command: step.Command})
		replies = append(replies, step.Reply...)
		if len(replies) == 10 || i >= 80 && len(replies) == 5 {
			healthy = append(healthy, nntptest.Step{NoCommandFor: 20 * time.Millisecond, Reply: replies})
			replies = nil
		}
	}
	first := make(chan struct{}, 1)
	healthy[1].Received = first
	scripts := [][]nntptest.Step{healthy}
	for i := range 5 {
		refusal := nntptest.Step{Reply: []string{"400 Too many connections\r\n"}}
		if i == 0 {
			refusal.Wait = first
		}
		scripts = append(scripts, []nntptest.Step{refusal})
	}
	manager := usenet.New(db.From(ctx).Pool(), usenet.Config{
		Primary: usenet.Provider{AutoPipeline: true, NNTP: nntp.Config{
			Address: nntptest.Listen(t, nil, scripts...), Pipeline: true, ReadTimeout: time.Second,
		}},
		Connections: 3, WebConnections: 1, CapacityWait: time.Millisecond,
	})
	t.Cleanup(manager.Close)
	services.From(ctx).Retrieval = retrieval.New(manager, retrieval.Config{})

	client.Command("spot:enrich --batch-size=20 -v").AssertSuccessful().
		AssertErrorOutputContains("Provider quota refusals: 1").
		AssertErrorOutputContains("1 open, auto depth 5").
		AssertErrorOutputContains("100 items processed, 0 added, 100 enriched")
}

func TestManualEnrichmentDrainsBeyondTheScheduledLimit(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	var scripts [][]nntptest.Step
	for _, id := range []string{"old@example.test", "new@example.test", "latest@example.test"} {
		seedRetrievalSpot(t, ctx, id)
		scripts = append(scripts, []nntptest.Step{greeting(), headReply("HEAD <"+id+">", 0, id, true)})
	}
	slices.Reverse(scripts)
	manager := managerForRetrieval(t, ctx, nntptest.Listen(t, nil, scripts...), "")
	services.From(ctx).Retrieval = retrieval.New(manager, retrieval.Config{EnrichLimit: 1, BatchSize: 1})

	client.Command("spot:enrich --scheduled -v").
		AssertSuccessful().
		AssertErrorOutputContains("1/1 processed").
		AssertErrorOutputContains("Estimated eligible spots left in queue: 2")
	client.Command("spot:enrich -v").
		AssertSuccessful().
		AssertErrorOutputContains("1/2 processed").
		AssertErrorOutputContains("2/2 processed").
		AssertErrorOutputContains("Estimated eligible spots left in queue: 0")
	client.AssertDatabaseMissing("spots", db.Values{"enrichment_state": "pending"})
}

func TestEnrichmentPrefetchesHeadsWhileThePreviousWriteIsBlocked(t *testing.T) {
	client := tests.Committed(t)
	ctx, cancel := context.WithTimeout(client.Context(), 5*time.Second)
	defer cancel()
	for _, id := range []string{"old@example.test", "new@example.test", "latest@example.test"} {
		seedRetrievalSpot(t, ctx, id)
	}
	pool := db.From(ctx).Pool()
	blocker, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if err := spots.LockMessages(ctx, blocker, []string{"latest@example.test"}); err != nil {
		t.Fatal(err)
	}
	fetched := make(chan struct{}, 1)
	second := headReply("HEAD <new@example.test>", 0, "new@example.test", true)
	second.Received = fetched
	address := nntptest.Listen(t, nil, []nntptest.Step{
		greeting(), headReply("HEAD <latest@example.test>", 0, "latest@example.test", true), second,
	})
	manager := usenet.New(pool, usenet.Config{
		Primary:     usenet.Provider{Name: "primary", NNTP: nntp.Config{Address: address, Pipeline: true}},
		Connections: 2, WebConnections: 1,
	})
	t.Cleanup(manager.Close)
	service := retrieval.New(manager, retrieval.Config{})
	done := make(chan error, 1)
	var progress []int64
	go func() {
		_, err := service.Enrich(ctx, retrieval.EnrichOptions{
			BatchSize: 1, Limit: 2,
			Progress: func(p retrieval.EnrichProgress) { progress = append(progress, p.Processed) },
		})
		done <- err
	}()
	select {
	case <-fetched:
	case err := <-done:
		t.Fatalf("enrichment stopped before the second HEAD: %v", err)
	case <-ctx.Done():
		t.Fatal("second HEAD waited for the first commit")
	}
	client.AssertDatabaseMissing("spots", db.Values{"enrichment_state": "enriched"})
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(progress, []int64{0, 1, 1, 2}) {
		t.Fatalf("committed counts = %v", progress)
	}
	client.AssertDatabaseHas("spots", db.Values{"message_id": "latest@example.test", "enrichment_state": "enriched"})
	client.AssertDatabaseHas("spots", db.Values{"message_id": "new@example.test", "enrichment_state": "enriched"})
	client.AssertDatabaseHas("spots", db.Values{"message_id": "old@example.test", "enrichment_state": "pending"})
}

type drainNotice chan struct{}

func (n drainNotice) Write(data []byte) (int, error) {
	if strings.Contains(string(data), "Finishing in-flight HEAD") {
		close(n)
	}
	return len(data), nil
}

func TestEnrichmentInterruptDrainsHeadsBeforeQuit(t *testing.T) {
	for _, test := range []struct {
		name            string
		pipeline, force bool
	}{
		{name: "pipelined", pipeline: true},
		{name: "sequential"},
		{name: "second interrupt", pipeline: true, force: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := tests.Committed(t)
			ctx, cancel := context.WithTimeout(client.Context(), 5*time.Second)
			defer cancel()
			for i := range 6 {
				seedRetrievalSpot(t, ctx, fmt.Sprintf("drain%d@example.test", i))
			}
			busy, quit := make(chan struct{}, 2), make(chan struct{}, 2)
			reply, goodbye := make(chan struct{}), make(chan struct{})
			head := nntptest.Step{Respond: func(command string) string {
				if !strings.HasPrefix(command, "HEAD <drain") {
					t.Errorf("unexpected command %q", command)
				}
				return ""
			}}
			script := []nntptest.Step{greeting(), head}
			replies := "430 Missing\r\n"
			if test.pipeline {
				script = append(script, head)
				replies += "430 Missing\r\n"
			}
			script = append(script, nntptest.Step{Received: busy, Wait: reply, Reply: []string{replies}})
			if !test.force {
				script = append(script, nntptest.Step{Command: "QUIT", Received: quit, Wait: goodbye, Reply: []string{"205 Closing\r\n"}})
			}
			manager := usenet.New(db.From(ctx).Pool(), usenet.Config{
				Primary: usenet.Provider{NNTP: nntp.Config{
					Address: nntptest.Listen(t, nil, script, script), Pipeline: test.pipeline,
					Limits: nntp.Limits{PipelineDepth: 2}, ReadTimeout: 10 * time.Second,
				}},
				Connections: 3, WebConnections: 1,
			})
			t.Cleanup(manager.Close)
			services.From(ctx).Retrieval = retrieval.New(manager, retrieval.Config{})
			signals := make(chan os.Signal, 2)
			draining := make(drainNotice)
			c := console.New(nil, io.Discard, draining)
			c.Signals = signals
			done := make(chan error, 1)
			var command commands.Enrich
			if test.force {
				// Isolate forced network cancellation from a concurrent SQL query for the next batch.
				flags := flag.NewFlagSet(command.Name(), flag.ContinueOnError)
				command.Flags(flags)
				if err := flags.Parse([]string{"--limit=6"}); err != nil {
					t.Fatal(err)
				}
			}
			go func() { done <- command.Run(ctx, c) }()
			wait := func(event <-chan struct{}, name string) {
				t.Helper()
				select {
				case <-event:
				case err := <-done:
					t.Fatalf("command exited before %s: %v", name, err)
				case <-ctx.Done():
					t.Fatalf("timed out waiting for %s", name)
				}
			}
			for range 2 {
				wait(busy, "HEAD")
			}
			signals <- os.Interrupt
			wait(draining, "shutdown notice")
			if test.force {
				signals <- os.Interrupt
			} else {
				close(reply)
				for range 2 {
					wait(quit, "QUIT")
				}
				if duplicate, err := manager.AcquireCommand(ctx, usenet.Enrich); !errors.Is(err, usenet.ErrBusy) {
					if duplicate != nil {
						duplicate.Close()
					}
					t.Fatalf("lock released before QUIT replies: %v", err)
				}
				close(goodbye)
			}
			select {
			case err := <-done:
				var exit *console.ExitError
				if !errors.As(err, &exit) || exit.Code != 130 {
					t.Fatalf("unexpected interrupt result: %v", err)
				}
			case <-ctx.Done():
				t.Fatal("command did not exit after shutdown")
			}
			assertRun(t, ctx, "enrich", "interrupted", 0, 0)
			client.AssertDatabaseCount("spots", 6)
			client.AssertDatabaseMissing("spots", db.Values{"enrichment_state": "retryable"})
			restarted, err := manager.AcquireCommand(ctx, usenet.Enrich)
			if err != nil {
				t.Fatal(err)
			}
			restarted.Close()
		})
	}
}

func TestEnrichmentResumesInterruptedPrefetch(t *testing.T) {
	client := tests.Committed(t)
	ctx, cancel := context.WithTimeout(client.Context(), 5*time.Second)
	defer cancel()
	seedRetrievalSpot(t, ctx, "old@example.test")
	seedRetrievalSpot(t, ctx, "new@example.test")
	fetched := make(chan struct{}, 1)
	address := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), headReply("HEAD <new@example.test>", 0, "new@example.test", true)},
		[]nntptest.Step{greeting(), {Command: "HEAD <old@example.test>", Received: fetched, Wait: make(chan struct{})}},
		[]nntptest.Step{greeting(), headReply("HEAD <old@example.test>", 0, "old@example.test", true)},
	)
	service := retrieval.New(managerForRetrieval(t, ctx, address, ""), retrieval.Config{BatchSize: 1})
	summary, err := service.Enrich(ctx, retrieval.EnrichOptions{
		Timing: func(retrieval.EnrichTiming) {
			select {
			case <-fetched:
				cancel()
			case <-ctx.Done():
				t.Fatal("second HEAD never started")
			}
		},
	})
	if !errors.Is(err, context.Canceled) || summary.Processed != 1 || summary.Enriched != 1 {
		t.Fatalf("interrupted enrichment = %+v, %v", summary, err)
	}
	client.AssertDatabaseHas("spots", db.Values{"message_id": "old@example.test", "enrichment_state": "pending", "enrichment_attempts": 0})
	summary, err = service.Enrich(client.Context(), retrieval.EnrichOptions{})
	if err != nil || summary.Processed != 1 || summary.Enriched != 1 {
		t.Fatalf("resumed enrichment = %+v, %v", summary, err)
	}
}

func TestEnrichmentCommitsPreviousBatchWhenPrefetchFails(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	seedRetrievalSpot(t, ctx, "old@example.test")
	seedRetrievalSpot(t, ctx, "new@example.test")
	address := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), headReply("HEAD <new@example.test>", 0, "new@example.test", true)},
		[]nntptest.Step{greeting(), {Command: "HEAD <old@example.test>", Reply: []string{"500 Command failed\r\n"}}},
	)
	service := retrieval.New(managerForRetrieval(t, ctx, address, ""), retrieval.Config{BatchSize: 1})
	summary, err := service.Enrich(ctx, retrieval.EnrichOptions{})
	if err == nil || summary.Processed != 1 || summary.Enriched != 1 {
		t.Fatalf("failed prefetch = %+v, %v", summary, err)
	}
	client.AssertDatabaseHas("spots", db.Values{"message_id": "new@example.test", "enrichment_state": "enriched"})
	client.AssertDatabaseHas("spots", db.Values{"message_id": "old@example.test", "enrichment_state": "pending", "enrichment_attempts": 0})
}

func TestEnrichmentProgressRespectsRetryEligibilityAndQuota(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	for _, id := range []string{"due1@example.test", "due2@example.test", "later@example.test", "failed@example.test"} {
		seedRetrievalSpot(t, ctx, id)
	}
	now := date.Now(ctx)
	_, err := db.From(ctx).ExecContext(ctx, `UPDATE spots SET
		enrichment_state = CASE WHEN message_id = 'failed@example.test' THEN 'failed' ELSE 'retryable' END,
		enrich_after = CASE WHEN message_id = 'failed@example.test' THEN NULL
			WHEN message_id = 'later@example.test' THEN $1::timestamptz ELSE $2::timestamptz END`,
		now.Add(time.Hour), now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	address := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), headReply("HEAD <due1@example.test>", 0, "due1@example.test", true)},
		[]nntptest.Step{greeting(), headReply("HEAD <due2@example.test>", 0, "due2@example.test", true),
			headReply("HEAD <failed@example.test>", 0, "failed@example.test", true)},
	)
	manager := managerForRetrieval(t, ctx, address, "")
	services.From(ctx).Retrieval = retrieval.New(manager, retrieval.Config{BatchSize: 3, RetryLimit: 1})

	client.Command("spot:enrich -v").
		AssertSuccessful().
		AssertErrorOutputContains("Spots 1-1 | 1/1 processed").
		AssertErrorOutputContains("Estimated eligible spots left in queue: 1")
	client.Command("spot:enrich --retry-failed -v").
		AssertSuccessful().
		AssertErrorOutputContains("Spots 1-2 | 2/2 processed").
		AssertErrorOutputContains("Estimated eligible spots left in queue: 0")
}

func TestRetrievalPrefetchesWhileThePreviousWriteIsBlocked(t *testing.T) {
	client := tests.Committed(t)
	ctx, cancel := context.WithTimeout(client.Context(), 5*time.Second)
	defer cancel()
	pool := db.From(ctx).Pool()
	blocker, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if err := spots.LockMessages(ctx, blocker, []string{"spot-5@example.test"}); err != nil {
		t.Fatal(err)
	}

	fetched := make(chan struct{}, 1)
	second := overviewReply(4)
	second.Received = fetched
	address := nntptest.Listen(t, nil, []nntptest.Step{
		greeting(), groupReply(5), overviewReply(5), second, overviewReply(3),
	})
	manager := usenet.New(pool, usenet.Config{
		Primary:     usenet.Provider{Name: "primary", NNTP: nntp.Config{Address: address}},
		Connections: 2, WebConnections: 1,
	})
	t.Cleanup(manager.Close)
	service := retrieval.New(manager, retrieval.Config{})
	done := make(chan error, 1)
	var checks []int
	go func() {
		_, err := service.Retrieve(ctx, retrieval.RetrieveOptions{
			Backfill: true, InitialScan: true, BatchSize: 1, Limit: 3,
			Timing: func(timing retrieval.ScanTiming) { checks = append(checks, timing.GroupChecks) },
		})
		done <- err
	}()
	select {
	case <-fetched:
	case err := <-done:
		t.Fatalf("scan stopped before the second XOVER: %v", err)
	case <-ctx.Done():
		t.Fatal("second XOVER waited for the first commit")
	}
	assertCheckpoint(t, ctx, 5, 5, 5)
	client.AssertDatabaseCount("spots", 0)
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(checks, []int{1, 0, 0}) {
		t.Fatalf("GROUP checks per batch = %v", checks)
	}
	assertCheckpoint(t, ctx, 5, 5, 2)
	client.AssertDatabaseCount("spots", 3)
}

func TestRetrievalResumesInterruptedPrefetch(t *testing.T) {
	client := tests.Committed(t)
	ctx, cancel := context.WithTimeout(client.Context(), 5*time.Second)
	defer cancel()
	fetched := make(chan struct{}, 1)
	address := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), groupReply(5), overviewReply(5),
			{Command: "XOVER 4-4", Received: fetched, Wait: make(chan struct{})}},
		[]nntptest.Step{greeting(), groupReply(5), overviewReply(4)},
	)
	manager := usenet.New(db.From(ctx).Pool(), usenet.Config{
		Primary:     usenet.Provider{Name: "primary", NNTP: nntp.Config{Address: address}},
		Connections: 2, WebConnections: 1,
	})
	t.Cleanup(manager.Close)
	service := retrieval.New(manager, retrieval.Config{})
	summary, err := service.Retrieve(ctx, retrieval.RetrieveOptions{
		Backfill: true, InitialScan: true, BatchSize: 1, Limit: 2,
		Timing: func(retrieval.ScanTiming) {
			select {
			case <-fetched:
				cancel()
			case <-ctx.Done():
				t.Fatal("second XOVER never started")
			}
		},
	})
	if !errors.Is(err, context.Canceled) || summary.Processed != 1 {
		t.Fatalf("interrupted scan = %+v, %v", summary, err)
	}
	assertCheckpoint(t, client.Context(), 5, 5, 4)
	summary, err = service.Retrieve(client.Context(), retrieval.RetrieveOptions{
		Backfill: true, InitialScan: true, Limit: 1,
	})
	if err != nil || summary.Added != 1 {
		t.Fatalf("resumed scan = %+v, %v", summary, err)
	}
	assertCheckpoint(t, client.Context(), 5, 5, 3)
	client.AssertDatabaseCount("spots", 2)
}

func TestOverviewDefaultBatchAndLimit(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	address := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), groupReply(6000), {Command: "XOVER 1501-6000", Reply: []string{"420 Empty\r\n"}}},
		[]nntptest.Step{greeting(), groupReply(6000), {Command: "XOVER 1001-1500", Reply: []string{"420 Empty\r\n"}}},
	)
	manager := managerForRetrieval(t, ctx, address, "")
	summary, err := retrieval.New(manager, retrieval.Config{}).Retrieve(ctx, retrieval.RetrieveOptions{
		Backfill: true, InitialScan: true, Limit: 5000,
	})
	if err != nil || summary.Processed != 5000 {
		t.Fatalf("bounded backfill = %+v, %v", summary, err)
	}
	assertCheckpoint(t, ctx, 6000, 6000, 1000)
}

func TestParallelOverviewUsesAllSlotsAndCommitsInArticleOrder(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	var active atomic.Int32
	ready := make(chan struct{})
	respond := func(command string) string {
		if active.Add(1) == 3 {
			close(ready)
		}
		select {
		case <-ready:
		case <-time.After(2 * time.Second):
			t.Error("three XOVER requests were not in flight together")
			return ""
		}
		var first, last int
		if _, err := fmt.Sscanf(command, "XOVER %d-%d", &first, &last); err != nil || first < 3 || last > 10 || last < first {
			t.Errorf("unexpected command %q", command)
			return ""
		}
		var response strings.Builder
		response.WriteString("224 Overview\r\n")
		for i := first; i <= last; i++ {
			response.WriteString(overviewRow(i))
		}
		return response.String() + ".\r\n"
	}
	script := []nntptest.Step{greeting(), groupReply(10), {Respond: respond}}
	address := nntptest.Listen(t, nil, script, script, script)
	manager := usenet.New(db.From(ctx).Pool(), usenet.Config{
		Primary:     usenet.Provider{Name: "primary", NNTP: nntp.Config{Address: address, ReadTimeout: 3 * time.Second}},
		Connections: 4, WebConnections: 1,
	})
	t.Cleanup(manager.Close)
	services.From(ctx).Retrieval = retrieval.New(manager, retrieval.Config{BatchSize: 1})
	client.Command("spot:retrieve --backfill --initial-scan --batch-size=8 --limit=8 -v").
		AssertSuccessful().
		AssertErrorOutputContains("NNTP connection limit 3").
		AssertErrorOutputContains("Articles 3-10 | 8/8 processed").
		AssertErrorOutputContains("3 workers").
		AssertErrorOutputContains("8 added")
	assertCheckpoint(t, ctx, 10, 10, 2)
	var ids string
	if err := db.From(ctx).QueryRowContext(ctx, `SELECT string_agg(message_id, ',' ORDER BY id) FROM spots`).Scan(&ids); err != nil {
		t.Fatal(err)
	}
	var expected []string
	for i := 10; i >= 3; i-- {
		expected = append(expected, fmt.Sprintf("spot-%d@example.test", i))
	}
	if ids != strings.Join(expected, ",") {
		t.Fatalf("out-of-order scan: %s", ids)
	}
}

func TestParallelOverviewRejectsRowsFromAnotherWorkerAndResumes(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	var active atomic.Int32
	ready := make(chan struct{})
	bad := []nntptest.Step{greeting(), groupReply(4), {Respond: func(command string) string {
		if active.Add(1) == 2 {
			close(ready)
		}
		select {
		case <-ready:
		case <-time.After(time.Second):
			t.Error("second XOVER was not received")
		}
		if command == "XOVER 1-2" {
			return "224 Overview\r\n" + overviewRow(3) + ".\r\n"
		}
		return "224 Overview\r\n" + overviewRow(4) + ".\r\n"
	}}}
	address := nntptest.Listen(t, nil, bad, bad)
	manager := usenet.New(db.From(ctx).Pool(), usenet.Config{
		Primary:     usenet.Provider{Name: "primary", NNTP: nntp.Config{Address: address}},
		Connections: 3, WebConnections: 1,
	})
	t.Cleanup(manager.Close)
	summary, err := retrieval.New(manager, retrieval.Config{}).Retrieve(ctx, retrieval.RetrieveOptions{})
	if err == nil || !strings.Contains(err.Error(), "unexpected XOVER article number") || summary.Processed != 0 {
		t.Fatalf("bad worker range = %+v, %v", summary, err)
	}
	assertCheckpoint(t, ctx, 4, 4, 4)
	client.AssertDatabaseCount("spots", 0)
	resume := managerForRetrieval(t, ctx, nntptest.Listen(t, nil, []nntptest.Step{greeting(), groupReply(4), overviewReply(4)}), "")
	summary, err = retrieval.New(resume, retrieval.Config{}).Retrieve(ctx, retrieval.RetrieveOptions{Limit: 1})
	if err != nil || summary.Added != 1 {
		t.Fatalf("resumed scan = %+v, %v", summary, err)
	}
	assertCheckpoint(t, ctx, 4, 4, 3)
}

func TestBulkOverviewEnforcesPolicyAndPreservesDecisions(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	q := db.From(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO spot_bans (kind, type, value) VALUES ('blacklist', 'poster', 'blocked')`); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO spot_invalidations (message_id, reason, invalidate_permanently)
		VALUES ('spot-3@example.test', 'missing_xml', true)`); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO spot_moderations
		(command_message_id, target_message_id, signer_id, signer_fingerprint, command_at, trusted_global)
		VALUES ('remove@example.test', 'spot-2@example.test', '', '', '2023-11-14 23:00:00+00', true)`); err != nil {
		t.Fatal(err)
	}
	overview := overviewRow(1) + overviewRow(2) + overviewRow(3) + strings.Replace(overviewRow(4), "Poster", "Blocked", 1)
	script := []nntptest.Step{greeting(), groupReply(4), {Command: "XOVER 1-4", Reply: []string{"224 Overview\r\n" + overview + ".\r\n"}}}
	manager := managerForRetrieval(t, ctx, nntptest.Listen(t, nil, script, script), "")
	service := retrieval.New(manager, retrieval.Config{})
	first, err := service.Retrieve(ctx, retrieval.RetrieveOptions{InitialScan: true})
	if err != nil || first.Added != 1 || first.Rejected != 2 || first.Processed != 4 {
		t.Fatalf("first scan = %+v, %v", first, err)
	}
	replay, err := service.Retrieve(ctx, retrieval.RetrieveOptions{InitialScan: true, ResetBackfill: true})
	if err != nil || replay.Added != 0 || replay.Rejected != 0 {
		t.Fatalf("replayed scan = %+v, %v", replay, err)
	}
	client.AssertDatabaseCount("spots", 1)
	client.AssertDatabaseHas("spots", db.Values{"message_id": "spot-1@example.test"})
	client.AssertDatabaseHas("spot_moderations", db.Values{"disposition": "applied"})
	client.AssertDatabaseHas("spot_invalidations", db.Values{"message_id": "spot-4@example.test", "reason": "banned_poster"})
}

func TestCompressedOverviewRetriesMalformedFrameWithoutCompression(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	address := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), {Command: "XFEATURE COMPRESS GZIP", Reply: []string{"290 Compression enabled\r\n"}},
			groupReply(2), {Command: "XOVER 1-2", Reply: []string{"224 Overview\r\n" + overviewRow(1) + "broken\n"}}},
		[]nntptest.Step{greeting(), groupReply(2), {Command: "XOVER 1-2", Reply: []string{"224 Overview\r\n" + overviewRow(2) + ".\r\n"}}},
	)
	manager := usenet.New(db.From(ctx).Pool(), usenet.Config{
		Primary:     usenet.Provider{Name: "primary", NNTP: nntp.Config{Address: address, Compression: true, Pipeline: true}},
		Connections: 1,
	})
	t.Cleanup(manager.Close)
	summary, err := retrieval.New(manager, retrieval.Config{}).Retrieve(ctx, retrieval.RetrieveOptions{})
	if err != nil || summary.Processed != 2 || summary.Added != 1 {
		t.Fatalf("retried range = %+v, %v", summary, err)
	}
	client.AssertDatabaseMissing("spots", db.Values{"message_id": "spot-1@example.test"})
	assertCheckpoint(t, ctx, 2, 2, 0)
}

func TestRetrievalResumesCommittedBatchesAndRetainsIndependentHistory(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	q := db.From(ctx)
	client.Freeze()
	now := date.Now(ctx).UTC()
	for _, command := range []string{"retrieve", "enrich"} {
		if _, err := q.ExecContext(ctx, `INSERT INTO retrieval_runs (command, provider, newsgroup, started_at)
			VALUES ($1, 'primary', 'free.pt', $2)`, command, now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO retrieval_runs (command, provider, newsgroup, started_at, finished_at, outcome)
		VALUES ('retrieve', 'primary', 'free.pt', $1, $2, 'success'), ('retrieve', 'primary', 'free.pt', $3, $4, 'success')`,
		now.AddDate(0, 0, -91).Add(-time.Hour), now.AddDate(0, 0, -91), now.AddDate(0, 0, -90).Add(-time.Hour), now.AddDate(0, 0, -90)); err != nil {
		t.Fatal(err)
	}

	interrupted := []nntptest.Step{
		greeting(), groupReply(4), {Command: "XOVER 3-3", Reply: []string{"224 Overview\r\n" + overviewRow(3)}},
	}
	address := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), groupReply(4), overviewReply(4)},
		interrupted, interrupted, interrupted,
		[]nntptest.Step{greeting(), groupReply(4), overviewReply(3)},
		[]nntptest.Step{greeting(), groupReply(5), overviewReply(5), headReply("HEAD 5", 5, "spot-5@example.test", true)},
		[]nntptest.Step{greeting(), groupReply(5), overviewReply(2)},
		[]nntptest.Step{greeting(), groupReply(5), overviewReply(4)},
	)
	manager := managerForRetrieval(t, ctx, address, "")
	service := retrieval.New(manager, retrieval.Config{InitialArticles: 2, BatchSize: 1})

	held, err := manager.AcquireCommand(ctx, usenet.Retrieve)
	if err != nil {
		t.Fatal(err)
	}
	skipped, err := service.Retrieve(ctx, retrieval.RetrieveOptions{})
	if err != nil || !skipped.Skipped {
		t.Fatalf("busy retrieval = %+v, %v", skipped, err)
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	assertRun(t, ctx, "retrieve", "running", 0, 0)

	var progress []retrieval.ScanProgress
	first, err := service.Retrieve(ctx, retrieval.RetrieveOptions{
		Progress: func(p retrieval.ScanProgress) { progress = append(progress, p) },
	})
	if err == nil || first.Processed != 1 || first.Added != 1 {
		t.Fatalf("interrupted XOVER after first commit = %+v, %v", first, err)
	}
	if !slices.Equal(progress, []retrieval.ScanProgress{
		{First: 4, Last: 4, Total: 2, BackfillRemaining: 4},
		{First: 4, Last: 4, Total: 2, Processed: 1, BackfillRemaining: 3},
		{First: 3, Last: 3, Total: 2, Processed: 1, BackfillRemaining: 3},
	}) {
		t.Fatalf("progress across interrupted batch = %+v", progress)
	}
	assertCheckpoint(t, ctx, 4, 4, 3)
	assertRun(t, ctx, "retrieve", "failed", 1, 0)
	assertRun(t, ctx, "retrieve", "interrupted", 0, 0)
	assertRun(t, ctx, "enrich", "running", 0, 0)
	spot4, err := spots.GetByMessageID(ctx, q, "spot-4@example.test")
	if err != nil || spot4.EnrichmentState != spots.Pending {
		t.Fatalf("initial spot = %+v, %v", spot4, err)
	}
	if _, err := spots.GetByMessageID(ctx, q, "spot-3@example.test"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("partial XOVER row was persisted: %v", err)
	}

	resume, err := service.Retrieve(ctx, retrieval.RetrieveOptions{Limit: 1})
	if err != nil || resume.Added != 1 || resume.Enriched != 0 {
		t.Fatalf("resume initial range = %+v, %v", resume, err)
	}
	assertCheckpoint(t, ctx, 4, 4, 2)

	forward, err := service.Retrieve(ctx, retrieval.RetrieveOptions{Limit: 1})
	if err != nil || forward.Added != 1 || forward.Enriched != 1 {
		t.Fatalf("forward range = %+v, %v", forward, err)
	}
	assertCheckpoint(t, ctx, 4, 5, 2)

	backfill, err := service.Retrieve(ctx, retrieval.RetrieveOptions{Backfill: true, InitialScan: true, Limit: 1})
	if err != nil || backfill.Added != 1 {
		t.Fatalf("backfill = %+v, %v", backfill, err)
	}
	assertCheckpoint(t, ctx, 4, 5, 1)

	replay, err := service.Retrieve(ctx, retrieval.RetrieveOptions{ResetBackfill: true, InitialScan: true, Limit: 1})
	if err != nil || replay.Added != 0 || replay.Processed != 1 {
		t.Fatalf("reset and replay = %+v, %v", replay, err)
	}
	assertCheckpoint(t, ctx, 4, 5, 3)
	if current, err := spots.GetByMessageID(ctx, q, spot4.MessageID); err != nil || current.PublicID != spot4.PublicID {
		t.Fatalf("replay changed public ID = %q, %v", current.PublicID, err)
	}

	pruned, err := service.PruneRuns(ctx)
	if err != nil || pruned != 1 {
		t.Fatalf("pruned %d runs, %v", pruned, err)
	}
	assertRun(t, ctx, "enrich", "running", 0, 0)
}

func TestEnrichmentTimeoutsExhaustScheduledRetriesAndRecoverOnDemand(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	q := db.From(ctx)
	const messageID = "retry@example.test"
	publicID := seedRetrievalSpot(t, ctx, messageID)
	never := make(chan struct{})
	head := "HEAD <" + messageID + ">"
	scripts := [][]nntptest.Step{
		{greeting(), {Command: head, Wait: never}},
		{greeting(), {Command: head, Wait: never}},
		{greeting(), {Command: "DATE", Reply: []string{"400 Provider unavailable\r\n"}}},
	}
	for range spots.MaxAttempts + 1 {
		scripts = append(scripts,
			[]nntptest.Step{greeting(), {Command: head, Wait: never}},
			[]nntptest.Step{greeting(), {Command: head, Wait: never}},
			[]nntptest.Step{greeting(), {Command: "DATE", Reply: []string{"111 20261228120000\r\n"}}},
		)
	}
	scripts = append(scripts, []nntptest.Step{greeting(), headReply(head, 0, messageID, true)})
	manager := managerForRetrieval(t, ctx, nntptest.Listen(t, nil, scripts...), "")
	service := retrieval.New(manager, retrieval.Config{EnrichLimit: 1, BatchSize: 1})
	client.Freeze()

	if failed, err := service.Enrich(ctx, retrieval.EnrichOptions{}); err == nil || failed.Processed != 0 {
		t.Fatalf("provider outage = %+v, %v", failed, err)
	}
	stored, err := spots.GetByMessageID(ctx, q, messageID)
	if err != nil || stored.EnrichmentState != spots.Pending || stored.EnrichmentAttempts != 0 || stored.EnrichAfter != nil {
		t.Fatalf("provider outage consumed a spot attempt: %+v, %v", stored, err)
	}

	for attempt := 1; attempt <= spots.MaxAttempts; attempt++ {
		summary, err := service.Enrich(ctx, retrieval.EnrichOptions{})
		if err != nil || summary.Processed != 1 || summary.Rejected != 0 || summary.Deleted != 0 {
			t.Fatalf("enrichment attempt %d = %+v, %v", attempt, summary, err)
		}
		stored, err := spots.GetByMessageID(ctx, q, messageID)
		if err != nil || stored.EnrichmentAttempts != attempt || stored.PublicID != publicID {
			t.Fatalf("stored attempt %d = %+v, %v", attempt, stored, err)
		}
		if attempt == spots.MaxAttempts {
			if stored.EnrichmentState != spots.Failed || stored.EnrichAfter != nil {
				t.Fatalf("exhausted retry = %+v", stored)
			}
			continue
		}
		if stored.EnrichmentState != spots.Retryable || stored.EnrichAfter == nil || !stored.EnrichAfter.After(date.Now(ctx)) {
			t.Fatalf("retry deadline after attempt %d = %+v", attempt, stored)
		}
		if early, err := service.Enrich(ctx, retrieval.EnrichOptions{}); err != nil || early.Processed != 0 {
			t.Fatalf("future retry was processed = %+v, %v", early, err)
		}
		client.TravelTo(*stored.EnrichAfter)
	}
	if exhausted, err := service.Enrich(ctx, retrieval.EnrichOptions{}); err != nil || exhausted.Processed != 0 {
		t.Fatalf("exhausted retry was processed automatically = %+v, %v", exhausted, err)
	}
	if retry, err := service.Enrich(ctx, retrieval.EnrichOptions{RetryFailed: true}); err != nil || retry.Processed != 1 {
		t.Fatalf("manual run should attempt an exhausted spot only once = %+v, %v", retry, err)
	}
	got, err := service.EnrichOnDemand(ctx, publicID)
	if err != nil || got.PublicID != publicID || got.EnrichmentState != spots.Enriched || got.EnrichmentAttempts != 0 || got.EnrichAfter != nil {
		t.Fatalf("on-demand success = %+v, %v", got, err)
	}
	assertRun(t, ctx, "on-demand", "success", 0, 1)
}

func TestForwardRetrievalRecoversUnresolvedPipelinedHeads(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	const invalid = "spot-2@example.test"
	const valid = "spot-3@example.test"
	primary := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), groupReply(1), overviewReply(1)},
		[]nntptest.Step{
			greeting(), groupReply(3),
			{Command: "XOVER 2-3", Reply: []string{"224 Overview\r\n" + overviewRow(3) + overviewRow(2) + ".\r\n"}},
			{Command: "HEAD 2"}, headReply("HEAD 3", 3, valid, true),
		},
		[]nntptest.Step{greeting(), groupReply(3), headReply("HEAD 2", 2, invalid, false)},
	)
	manager := managerForRetrieval(t, ctx, primary, "")
	service := retrieval.New(manager, retrieval.Config{InitialArticles: 1, BatchSize: 3})
	if _, err := service.Retrieve(ctx, retrieval.RetrieveOptions{}); err != nil {
		t.Fatal(err)
	}
	summary, err := service.Retrieve(ctx, retrieval.RetrieveOptions{})
	if err != nil || summary.Processed != 2 || summary.Added != 1 || summary.Enriched != 1 || summary.Rejected != 1 {
		t.Fatalf("pipelined recovery = %+v, %v", summary, err)
	}
	assertCheckpoint(t, ctx, 1, 3, 0)
	q := db.From(ctx)
	if _, err := spots.GetByMessageID(ctx, q, invalid); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("invalid HEAD created a spot: %v", err)
	}
	if spot, err := spots.GetByMessageID(ctx, q, valid); err != nil || spot.EnrichmentState != spots.Enriched {
		t.Fatalf("completed pipelined reply was lost: %+v, %v", spot, err)
	}
	var missingXML int64
	if err := q.QueryRowContext(ctx, `SELECT (rejection_reasons->>'missing_xml')::bigint
		FROM retrieval_runs WHERE command = 'retrieve' AND added = 1 AND rejected = 1`).Scan(&missingXML); err != nil || missingXML != 1 {
		t.Fatalf("missing XML rejection count = %d, %v", missingXML, err)
	}
}

func TestOnDemandSuccessCanReplaceAConcurrentScheduledTimeout(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	const messageID = "concurrent@example.test"
	publicID := seedRetrievalSpot(t, ctx, messageID)
	request := "HEAD <" + messageID + ">"
	received := make(chan struct{}, 1)
	reply := make(chan struct{}, 1)
	defer close(reply)
	delayed := headReply(request, 0, messageID, true)
	delayed.Received = received
	delayed.Wait = reply
	webAddress := nntptest.Listen(t, nil, []nntptest.Step{greeting(), delayed})
	webManager := usenet.New(db.From(ctx).Pool(), usenet.Config{
		Primary:     usenet.Provider{Name: "web-primary", NNTP: nntp.Config{Address: webAddress, ReadTimeout: 5 * time.Second}},
		Connections: 1,
	})
	t.Cleanup(webManager.Close)
	web := retrieval.New(webManager, retrieval.Config{})
	never := make(chan struct{})
	scheduledAddress := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), {Command: request, Wait: never}},
		[]nntptest.Step{greeting(), {Command: request, Wait: never}},
		[]nntptest.Step{greeting(), {Command: "DATE", Reply: []string{"111 20261228120000\r\n"}}},
	)
	scheduled := retrieval.New(managerForRetrieval(t, ctx, scheduledAddress, ""), retrieval.Config{})

	type result struct {
		spot spots.Spot
		err  error
	}
	const requests = 4
	done := make(chan result, requests)
	for range requests {
		go func() {
			spot, err := web.EnrichOnDemand(ctx, publicID)
			done <- result{spot, err}
		}()
	}
	select {
	case <-received:
	case <-time.After(4 * time.Second):
		t.Fatal("on-demand HEAD was not received")
	}
	if summary, err := scheduled.Enrich(ctx, retrieval.EnrichOptions{Limit: 1}); err != nil || summary.Processed != 1 {
		t.Fatalf("scheduled timeout = %+v, %v", summary, err)
	}
	retry, err := spots.ByPublicID(ctx, db.From(ctx), publicID)
	if err != nil || retry.EnrichmentState != spots.Retryable || retry.EnrichmentAttempts != 1 {
		t.Fatalf("scheduled attempt did not commit retry: %+v, %v", retry, err)
	}
	reply <- struct{}{}
	deadline := time.After(4 * time.Second)
	for range requests {
		select {
		case got := <-done:
			if got.err != nil || got.spot.EnrichmentState != spots.Enriched || got.spot.EnrichmentAttempts != 0 ||
				got.spot.EnrichmentVersion != retry.EnrichmentVersion+1 {
				t.Fatalf("late on-demand success = %+v, %v", got.spot, got.err)
			}
		case <-deadline:
			t.Fatal("on-demand enrichment did not finish")
		}
	}
}

func TestOnDemandChecksFallbackBeforeDeletingAndEvictsAfterCommit(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	q := db.From(ctx)
	const knownID = "known@example.test"
	const keptID = "fallback@example.test"
	const missingID = "missing@example.test"
	knownPublicID := seedRetrievalSpot(t, ctx, knownID)
	keptPublicID := seedRetrievalSpot(t, ctx, keptID)
	missingPublicID := seedRetrievalSpot(t, ctx, missingID)
	provider := func(ids ...string) string {
		return nntptest.Serve(t, func(command string) string { return headFrom(command, ids...) })
	}
	manager := managerForRetrieval(t, ctx, provider(knownID), provider(knownID, keptID))
	var evicted []string
	service := retrieval.New(manager, retrieval.Config{Evict: func(id string) error {
		if _, err := spots.ByPublicID(ctx, q, id); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("cache evicted before spot deletion committed: %v", err)
		}
		evicted = append(evicted, id)
		return nil
	}})
	if _, err := service.EnrichOnDemand(ctx, knownPublicID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.EnrichOnDemand(ctx, missingPublicID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing on both providers = %v", err)
	}
	if !slices.Equal(evicted, []string{missingPublicID}) {
		t.Fatalf("evicted spot IDs = %v", evicted)
	}
	kept, err := service.EnrichOnDemand(ctx, keptPublicID)
	if err != nil || kept.EnrichmentState != spots.Enriched || !slices.Equal(kept.NZBSegments, []string{"segment@example.test"}) {
		t.Fatalf("fallback enrichment = %+v, %v", kept, err)
	}
	var deleted, missing int64
	if err := q.QueryRowContext(ctx, `SELECT deleted, (deletion_reasons->>'missing_article')::bigint
		FROM retrieval_runs WHERE command = 'on-demand' AND deleted > 0`).Scan(&deleted, &missing); err != nil || deleted != 1 || missing != 1 {
		t.Fatalf("on-demand deletion counts = %d, %d, %v", deleted, missing, err)
	}
}

func managerForRetrieval(t *testing.T, ctx context.Context, address, fallback string) *usenet.Manager {
	t.Helper()
	provider := func(name, address string) usenet.Provider {
		return usenet.Provider{Name: name, NNTP: nntp.Config{
			Address: address, ReadTimeout: 100 * time.Millisecond, Pipeline: true,
			ConnectTimeout: time.Second, WriteTimeout: time.Second,
		}}
	}
	manager := usenet.New(db.From(ctx).Pool(), usenet.Config{
		Primary: provider("primary", address), Fallback: provider("fallback", fallback),
		Connections: 1, CapacityWait: time.Second,
	})
	t.Cleanup(manager.Close)
	return manager
}

func seedRetrievalSpot(t *testing.T, ctx context.Context, messageID string) string {
	t.Helper()
	var change spots.Change
	if err := db.Transaction(ctx, func(ctx context.Context) error {
		var err error
		change, err = spots.Store(ctx, db.From(ctx), spots.Spot{
			MessageID: messageID, Title: "Example", Poster: "Test Poster", CategoryCode: "01", PostedAt: date.Now(ctx),
		}, spots.Result{State: spots.Pending, At: date.Now(ctx)})
		return err
	}); err != nil || !change.Added {
		t.Fatalf("seed pending spot = %+v, %v", change, err)
	}
	return change.PublicID
}

func assertCheckpoint(t *testing.T, ctx context.Context, boundary, forward, backfill int64) {
	t.Helper()
	var gotBoundary, gotForward, gotBackfill int64
	if err := db.From(ctx).QueryRowContext(ctx, `SELECT initial_boundary, forward_article, backfill_article
		FROM usenet_states WHERE provider = 'primary' AND newsgroup = 'free.pt'`).Scan(&gotBoundary, &gotForward, &gotBackfill); err != nil {
		t.Fatal(err)
	}
	if gotBoundary != boundary || gotForward != forward || gotBackfill != backfill {
		t.Fatalf("checkpoint %d/%d/%d, expected %d/%d/%d", gotBoundary, gotForward, gotBackfill, boundary, forward, backfill)
	}
}

func assertRun(t *testing.T, ctx context.Context, command, outcome string, added, enriched int64) {
	t.Helper()
	var gotAdded, gotEnriched int64
	var finished *time.Time
	if err := db.From(ctx).QueryRowContext(ctx, `SELECT added, enriched, finished_at FROM retrieval_runs
		WHERE command = $1 AND outcome = $2 ORDER BY id DESC LIMIT 1`, command, outcome).Scan(&gotAdded, &gotEnriched, &finished); err != nil {
		t.Fatalf("find %s %s run: %v", command, outcome, err)
	}
	if gotAdded != added || gotEnriched != enriched || (finished == nil) != (outcome == "running") {
		t.Fatalf("%s %s run = %d added, %d enriched, finished at %v", command, outcome, gotAdded, gotEnriched, finished)
	}
}

func greeting() nntptest.Step {
	return nntptest.Step{Reply: []string{"200 Ready\r\n"}}
}

func groupReply(last int) nntptest.Step {
	return nntptest.Step{Command: "GROUP free.pt", Reply: []string{fmt.Sprintf("211 %d 1 %d free.pt\r\n", last, last)}}
}

func overviewRow(number int) string {
	return fmt.Sprintf("%d\tExample title|tag\tPoster <fixture@11a00z00.100.0.1700000000.misc.sig>\tTue, 14 Nov 2023 22:13:20 +0000\t<spot-%d@example.test>\t\t120\t1\r\n", number, number)
}

func overviewReply(number int) nntptest.Step {
	return nntptest.Step{Command: fmt.Sprintf("XOVER %d-%d", number, number), Reply: []string{"224 Overview\r\n" + overviewRow(number) + ".\r\n"}}
}

func headReply(command string, number int, messageID string, valid bool) nntptest.Step {
	reply := fmt.Sprintf("221 %d <%s> Headers\r\nMessage-ID: <%s>\r\n", number, messageID, messageID)
	if valid {
		reply += "X-XML: <Posting><Title>Example</Title><Description>Example description</Description><NZB><Segment>segment@example.test</Segment></NZB></Posting>\r\n"
	}
	return nntptest.Step{Command: command, Reply: []string{reply + ".\r\n"}}
}

// headFrom serves valid headers for the listed articles and 430 for any other.
func headFrom(command string, ids ...string) string {
	id, isHead := strings.CutPrefix(command, "HEAD ")
	if !isHead {
		return ""
	}
	id = strings.Trim(id, "<>")
	if !slices.Contains(ids, id) {
		return "430 No such article\r\n"
	}
	return headReply(command, 0, id, true).Reply[0]
}

func TestReplayModerationUsesOnlyScannedHistoryAndPreservesCheckpoints(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	q := db.From(ctx)
	target := catalogArticle("target")
	target.PostedAt = date.Now(ctx).AddDate(-1, 0, 0)
	if _, err := spots.Store(ctx, q, target, enrichedResult()); err != nil {
		t.Fatal(err)
	}
	seedRetrievalSpot(t, ctx, "unrelated@example.test")
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	subject := "DISPOSE target@example.test - Original"
	domain := fmt.Sprintf("12a0.0.0.%d.0.NL", date.Now(ctx).Add(time.Minute).Unix())
	digest := sha1.Sum([]byte(subject + domain + "Moderator"))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA1, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	row := fmt.Sprintf("13\t%s\tModerator <key@%s.%s>\tdate\t<removal@example.test>\t\t120\t1\r\n", subject, domain, base64.StdEncoding.EncodeToString(sig))
	forged := strings.NewReplacer("target@", "unrelated@", "13\t", "14\t", "removal@", "forged@").Replace(row)
	script := []nntptest.Step{greeting(), {Command: "GROUP free.pt", Reply: []string{"211 20 1 20 free.pt\r\n"}},
		{Command: "XOVER 12-14", Reply: []string{"224 Overview\r\n" + overviewRow(12) + row + forged + ".\r\n"}}}
	address := nntptest.Listen(t, nil, script, script)
	manager := managerForRetrieval(t, ctx, address, "")
	services.From(ctx).Retrieval = retrieval.New(manager, retrieval.Config{Parser: spotnet.Parser{ModeratorKeys: []spotnet.PublicKey{{Modulus: base64.StdEncoding.EncodeToString(key.N.Bytes()), Exponent: "AQAB"}}}})
	client.Command("spot:retrieve --replay-moderation --reset-backfill").AssertFailed()
	client.Command("spot:retrieve --replay-moderation").AssertFailed()
	_, err = q.ExecContext(ctx, `INSERT INTO usenet_states(provider,newsgroup,initial_boundary,initial_floor,forward_article,backfill_article,upstream_article,updated_at)
 VALUES ('primary','free.pt',13,12,14,11,15,now())`)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		client.Command("spot:retrieve --replay-moderation").AssertSuccessful().AssertErrorOutputContains(fmt.Sprintf("3 items processed, 0 added, 0 enriched, 0 rejected and %d deleted", 1-i))
		client.AssertDatabaseCount("spots", 1)
		client.AssertDatabaseHas("spots", db.Values{"message_id": "unrelated@example.test"})
		client.AssertDatabaseCount("spot_moderations", 1)
		client.AssertDatabaseHas("spot_moderations", db.Values{"target_message_id": "target@example.test", "disposition": "applied"})
		client.AssertDatabaseHas("usenet_states", db.Values{"forward_article": 14, "backfill_article": 11, "upstream_article": 15})
	}
}

func TestPendingModerationTakesPriorityWithoutDuplicatingOrBypassingRetries(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	q := db.From(ctx)
	for _, id := range []string{"old", "waiting", "latest"} {
		seedRetrievalSpot(t, ctx, id+"@example.test")
	}
	for i, id := range []string{"old", "old", "waiting"} {
		if err := db.Transaction(ctx, func(ctx context.Context) error {
			_, err := spots.Moderate(ctx, db.From(ctx), spots.Moderation{CommandMessageID: fmt.Sprintf("remove-%d@example.test", i), TargetMessageID: id + "@example.test", SignerFingerprint: "poster", CommandAt: date.Now(ctx), Verified: true})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := q.ExecContext(ctx, `UPDATE spots SET enrichment_state='retryable',enrich_after=now()+interval '1 hour' WHERE message_id='waiting@example.test'`); err != nil {
		t.Fatal(err)
	}
	opts := spots.Candidates{Now: date.Now(ctx), PendingLimit: 2, RetryLimit: 1}
	if got := candidateMessageIDs(t, ctx, opts); !slices.Equal(got, []string{"old@example.test", "latest@example.test"}) {
		t.Fatalf("priority order: %v", got)
	}
	opts.PendingLimit = 1
	if got := candidateMessageIDs(t, ctx, opts); !slices.Equal(got, []string{"old@example.test"}) {
		t.Fatalf("first candidate: %v", got)
	}
	address := nntptest.Listen(t, nil, []nntptest.Step{greeting(), headReply("HEAD <old@example.test>", 0, "old@example.test", true)})
	services.From(ctx).Retrieval = retrieval.New(managerForRetrieval(t, ctx, address, ""), retrieval.Config{})
	client.Command("spot:enrich --moderation-only").AssertSuccessful().AssertErrorOutputContains("1 items processed")
	client.AssertDatabaseHas("spots", db.Values{"message_id": "latest@example.test", "enrichment_state": "pending"})
	client.AssertDatabaseHas("spots", db.Values{"message_id": "old@example.test", "enrichment_state": "enriched"})
	client.AssertDatabaseHas("spots", db.Values{"message_id": "waiting@example.test", "enrichment_state": "retryable"})
	client.Command("spot:enrich --moderation-only").AssertSuccessful().AssertErrorOutputContains("No eligible spots")
}

func signedPosterHeader(t *testing.T) func(string, string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	return func(title, domain string) string {
		digest := sha1.Sum([]byte(title + domain + "Poster"))
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA1, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		return "Poster <" + base64.StdEncoding.EncodeToString(key.N.Bytes()) + "@" + domain + "." + base64.StdEncoding.EncodeToString(sig) + ">"
	}
}

func TestPersonalRemovalTimeLimitFollowsScanDirection(t *testing.T) {
	const target = "Spot-48271@example.test"
	const removal = "Spot-196678@example.test"
	const posted = "Tue, 14 Nov 2023 22:13:20 +0000"
	from := signedPosterHeader(t)
	subject := "DISPOSE " + target + " - Example"
	sender := from(subject, "12a0.999.0.1701000000.0.NL")
	poster := from("Example", "17a00.100.0.1700000000.misc")
	rows := fmt.Sprintf("12\tExample\t%s\t%s\t<%s>\t\t120\t1\r\n13\t%s\t%s\t%s\t<%s>\t\t120\t1\r\n",
		poster, posted, target, subject, sender, posted, removal)
	for _, test := range []struct {
		name, flags, outcome string
		boundary, backfill   int
		backfilled           bool
	}{
		{"forward", "--initial-scan", "late", 11, 10, false},
		{"backfill", "--backfill --initial-scan", "applied", 13, 13, true},
		{"initial history", "--initial-scan", "applied", 13, 13, true},
		{"replay", "--replay-moderation", "pending", 13, 11, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := tests.Committed(t)
			ctx := client.Context()
			q := db.From(ctx)
			_, err := q.ExecContext(ctx, `INSERT INTO usenet_states(provider,newsgroup,initial_boundary,initial_floor,forward_article,backfill_article,upstream_article,updated_at)
				VALUES ('primary','free.pt',$1,$1::bigint-1,$1,$2,13,now())`, test.boundary, test.backfill)
			if err != nil {
				t.Fatal(err)
			}
			script := []nntptest.Step{greeting(), {Command: "GROUP free.pt", Reply: []string{"211 2 12 13 free.pt\r\n"}},
				{Command: "XOVER 12-13", Reply: []string{"224 Overview\r\n" + rows + ".\r\n"}}}
			manager := managerForRetrieval(t, ctx, nntptest.Listen(t, nil, script), "")
			services.From(ctx).Retrieval = retrieval.New(manager, retrieval.Config{})
			client.Command("spot:retrieve " + test.flags).AssertSuccessful()
			client.AssertDatabaseHas("spot_moderations", db.Values{"command_message_id": removal, "disposition": test.outcome, "backfilled": test.backfilled})
			if test.outcome == "late" {
				client.AssertDatabaseHas("spots", db.Values{"message_id": target})
			} else {
				client.AssertDatabaseCount("spots", 0)
			}
		})
	}
}

func TestReplayChecksHistoricalProofAndPreviouslyRejectedPersonalDispose(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	q := db.From(ctx)
	const target = "Spot-48271@example.test"
	const removal = "Spot-196678@example.test"
	const invalid = "invalid@example.test"
	const domain = "17a00.100.0.1700000000.misc"
	const posted = "Tue, 14 Nov 2023 22:13:20 +0000"
	from := signedPosterHeader(t)
	poster := from("Example", domain)
	subject := "DISPOSE " + target + " - Example"
	sender := from(subject, "12a0.999.0.1700000100.0.NL")
	parser := spotnet.Parser{}
	original, err := parser.ParseOverview("Example", poster, posted, target)
	if err != nil || original.Spot.OwnerFingerprint == "" {
		t.Fatalf("signed target: %v", err)
	}
	command, err := parser.ParseOverview(subject, sender, posted, removal)
	if err != nil || command.Moderation == nil {
		t.Fatalf("signed command: %v", err)
	}

	// Simulate rows imported before header ownership and proof checks.
	for _, id := range []string{target, invalid} {
		source := spots.Spot{MessageID: id, PostedAt: original.Spot.PostedAt, Title: "Example", Poster: "Poster",
			Size: 100, CategoryCode: "01", Subcategories: original.Spot.Subcategories}
		if _, err := spots.Store(ctx, q, source, enrichedResult()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := spots.Moderate(ctx, q, spots.Moderation{CommandMessageID: removal, TargetMessageID: target,
		CommandAt: command.Moderation.PostedAt, Verified: true, SignerFingerprint: command.Moderation.SignerFingerprint}); err != nil {
		t.Fatal(err)
	}
	client.AssertDatabaseHas("spot_moderations", db.Values{"disposition": "unauthorized"})
	_, err = q.ExecContext(ctx, `INSERT INTO usenet_states(provider,newsgroup,initial_boundary,initial_floor,forward_article,backfill_article,upstream_article,updated_at)
		VALUES ('primary','free.pt',14,12,14,11,15,now())`)
	if err != nil {
		t.Fatal(err)
	}
	rows := fmt.Sprintf("12\tExample\t%s\t%s\t<%s>\t\t120\t1\r\n13\tExample\t%s\t%s\t<%s>\t\t120\t1\r\n14\t%s\t%s\t%s\t<%s>\t\t120\t1\r\n",
		poster, posted, target, poster, posted, invalid, subject, sender, posted, removal)
	script := []nntptest.Step{greeting(), {Command: "GROUP free.pt", Reply: []string{"211 20 1 20 free.pt\r\n"}},
		{Command: "XOVER 12-14", Reply: []string{"224 Overview\r\n" + rows + ".\r\n"}}}
	manager := managerForRetrieval(t, ctx, nntptest.Listen(t, nil, script, script), "")
	services.From(ctx).Retrieval = retrieval.New(manager, retrieval.Config{Parser: parser})
	for _, deleted := range []int{2, 0} {
		client.Command("spot:retrieve --replay-moderation").AssertSuccessful().AssertErrorOutputContains(fmt.Sprintf("0 rejected and %d deleted", deleted))
		client.AssertDatabaseCount("spots", 0)
		client.AssertDatabaseHas("spot_invalidations", db.Values{"message_id": invalid, "reason": "invalid_proof_of_work"})
		client.AssertDatabaseHas("spot_moderations", db.Values{"target_message_id": target, "disposition": "applied"})
		client.AssertDatabaseHas("usenet_states", db.Values{"forward_article": 14, "backfill_article": 11, "upstream_article": 15})
	}
}
