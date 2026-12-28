package feature_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.laravel.com/db"

	"app/nntp"
	"app/nntp/nntptest"
	"app/retrieval"
	"app/spots"
	"app/support/usenet"
	"app/tests"
)

func headWithXML(number int, id, xml string) string {
	return fmt.Sprintf("221 %d <%s> Headers\r\nMessage-ID: <%s>\r\nX-XML: %s\r\n.\r\n", number, id, id, xml)
}

func seedPending(t *testing.T, ctx context.Context, count int) {
	t.Helper()
	if _, err := db.From(ctx).ExecContext(ctx, `INSERT INTO spots (message_id, spot_posted_at, title, category_code)
		SELECT 'pending-' || n || '@example.test', now() - n * interval '1 minute', 'Pending', '01' FROM generate_series(1, $1) AS n`, count); err != nil {
		t.Fatal(err)
	}
}

func seedKnown(t *testing.T, ctx context.Context, count int) {
	t.Helper()
	if _, err := db.From(ctx).ExecContext(ctx, `INSERT INTO spots (message_id, spot_posted_at, title, category_code, nzb_segments, enrichment_state, enriched_at)
		SELECT 'known-' || n || '@example.test', now() - n * interval '1 hour', 'Known', '01', '["s@example.test"]', 'enriched', now()
		FROM generate_series(1, $1) AS n`, count); err != nil {
		t.Fatal(err)
	}
}

func countStates(t *testing.T, ctx context.Context) map[string]int64 {
	t.Helper()
	rows, err := db.Select[struct {
		State string
		Count int64
	}](ctx, "SELECT enrichment_state AS state, count(*) AS count FROM spots GROUP BY enrichment_state")
	if err != nil {
		t.Fatal(err)
	}
	counts := make(map[string]int64)
	for _, row := range rows {
		counts[row.State] = row.Count
	}
	return counts
}

func TestOversizedMetadataRemovesOnlyItsOwnSpot(t *testing.T) {
	for name, xml := range map[string]string{
		"nesting":  "<Posting><Title>x</Title>" + strings.Repeat("<a>", 70) + strings.Repeat("</a>", 70) + "<NZB><Segment>s@x</Segment></NZB></Posting>",
		"segments": "<Posting><Title>x</Title><NZB>" + strings.Repeat("<Segment>s@x</Segment>", 1025) + "</NZB></Posting>",
	} {
		t.Run(name, func(t *testing.T) {
			client := tests.Committed(t)
			ctx := client.Context()
			seedRetrievalSpot(t, ctx, "good@example.test")
			seedRetrievalSpot(t, ctx, "poison@example.test")
			address := nntptest.Serve(t, func(command string) string {
				if command == "HEAD <poison@example.test>" {
					return headWithXML(0, "poison@example.test", xml)
				}
				return headFrom(command, "good@example.test")
			})
			service := retrieval.New(managerForRetrieval(t, ctx, address, ""), retrieval.Config{})
			summary, err := service.Enrich(ctx, retrieval.EnrichOptions{})
			if err != nil || summary.Enriched != 1 || summary.Deleted != 1 {
				t.Fatalf("enrichment with an oversized article = %+v, %v", summary, err)
			}
			client.AssertDatabaseHas("spots", db.Values{"message_id": "good@example.test", "enrichment_state": "enriched"})
			client.AssertDatabaseHas("spot_invalidations", db.Values{"message_id": "poison@example.test", "reason": "oversized_metadata"})
		})
	}
}

func TestOversizedMetadataDoesNotStopForwardRetrieval(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	var last atomic.Int64
	last.Store(1)
	address := nntptest.Serve(t, func(command string) string {
		var first, end int
		switch {
		case strings.HasPrefix(command, "GROUP"):
			return groupReply(int(last.Load())).Reply[0]
		case strings.HasPrefix(command, "XOVER"):
			_, _ = fmt.Sscanf(command, "XOVER %d-%d", &first, &end)
			reply := "224 Overview\r\n"
			for number := first; number <= end; number++ {
				reply += overviewRow(number)
			}
			return reply + ".\r\n"
		case command == "HEAD 2":
			return headWithXML(2, "spot-2@example.test", "<Posting><Title>x</Title>"+strings.Repeat("<a>", 70))
		case strings.HasPrefix(command, "HEAD "):
			_, _ = fmt.Sscanf(command, "HEAD %d", &first)
			return headReply(command, first, fmt.Sprintf("spot-%d@example.test", first), true).Reply[0]
		}
		return ""
	})
	service := retrieval.New(managerForRetrieval(t, ctx, address, ""), retrieval.Config{InitialArticles: 1})
	if _, err := service.Retrieve(ctx, retrieval.RetrieveOptions{}); err != nil {
		t.Fatal(err)
	}
	last.Store(3)
	summary, err := service.Retrieve(ctx, retrieval.RetrieveOptions{})
	if err != nil || summary.Added != 1 || summary.Enriched != 1 || summary.Rejected != 1 {
		t.Fatalf("retrieval with an oversized article = %+v, %v", summary, err)
	}
	assertCheckpoint(t, ctx, 1, 3, 0)
}

func TestUnreadableArticleRetriesWithoutBlockingItsBatch(t *testing.T) {
	for name, reply := range map[string]string{
		"dropped connection": "",
		"malformed reply":    "221 0 <other@example.test> Headers\r\nMessage-ID: <other@example.test>\r\n.\r\n",
		"server fault":       "503 Internal fault\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			client := tests.Committed(t)
			ctx := client.Context()
			seedPending(t, ctx, 30)
			address := nntptest.Serve(t, func(command string) string {
				switch command {
				case "HEAD <pending-7@example.test>":
					return reply
				case "DATE":
					return "111 20261228120000\r\n"
				}
				return headReply(command, 0, strings.Trim(strings.TrimPrefix(command, "HEAD "), "<>"), true).Reply[0]
			})
			service := retrieval.New(managerForRetrieval(t, ctx, address, ""), retrieval.Config{})
			summary, err := service.Enrich(ctx, retrieval.EnrichOptions{})
			if err != nil || summary.Processed != 30 || summary.Enriched != 29 {
				t.Fatalf("enrichment with an unreadable article = %+v, %v", summary, err)
			}
			client.AssertDatabaseHas("spots", db.Values{"message_id": "pending-7@example.test", "enrichment_state": "retryable", "enrichment_attempts": 1})
		})
	}
}

func TestProviderFaultStopsBeforeConsumingTheQueue(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	seedPending(t, ctx, 200)
	address := nntptest.Serve(t, func(command string) string {
		if command == "DATE" {
			return "111 20261228120000\r\n"
		}
		return "503 Internal fault\r\n"
	})
	service := retrieval.New(managerForRetrieval(t, ctx, address, ""), retrieval.Config{})
	if _, err := service.Enrich(ctx, retrieval.EnrichOptions{}); err == nil {
		t.Fatal("a provider that fails every HEAD must fail the run")
	}
	if states := countStates(t, ctx); states["pending"] < 190 || states["failed"] != 0 || states["pending"]+states["retryable"] != 200 {
		t.Fatalf("states after a provider fault = %v", states)
	}
}

func TestProviderThatLosesKnownArticlesCannotRemoveSpots(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	seedKnown(t, ctx, 10)
	seedPending(t, ctx, 40)
	var outage atomic.Bool
	outage.Store(true)
	address := nntptest.Serve(t, func(command string) string {
		if !strings.HasPrefix(command, "HEAD ") {
			return ""
		}
		if outage.Load() || command == "HEAD <pending-3@example.test>" {
			return "430 No such article\r\n"
		}
		return headReply(command, 0, strings.Trim(strings.TrimPrefix(command, "HEAD "), "<>"), true).Reply[0]
	})
	service := retrieval.New(managerForRetrieval(t, ctx, address, ""), retrieval.Config{})

	summary, err := service.Enrich(ctx, retrieval.EnrichOptions{})
	if err == nil || summary.Deleted != 0 || summary.Processed != 0 {
		t.Fatalf("enrichment during an outage = %+v, %v", summary, err)
	}
	spot, err := spots.GetByMessageID(ctx, db.From(ctx), "pending-1@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.EnrichOnDemand(ctx, spot.PublicID); !errors.Is(err, retrieval.ErrEnrichmentUnavailable) {
		t.Fatalf("on-demand enrichment during an outage = %v", err)
	}
	if states := countStates(t, ctx); states["pending"] != 40 {
		t.Fatalf("states after an outage = %v", states)
	}
	client.AssertDatabaseCount("spot_invalidations", 0)

	outage.Store(false)
	summary, err = service.Enrich(ctx, retrieval.EnrichOptions{})
	if err != nil || summary.Enriched != 39 || summary.Deleted != 1 {
		t.Fatalf("enrichment after recovery = %+v, %v", summary, err)
	}
	client.AssertDatabaseHas("spot_invalidations", db.Values{"message_id": "pending-3@example.test", "reason": "missing_article"})
}

func TestNewCatalogDoesNotTrustMostlyMissingArticles(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	seedPending(t, ctx, 40)
	address := nntptest.Serve(t, func(command string) string { return headFrom(command) })
	service := retrieval.New(managerForRetrieval(t, ctx, address, ""), retrieval.Config{})
	if summary, err := service.Enrich(ctx, retrieval.EnrichOptions{}); err == nil || summary.Deleted != 0 {
		t.Fatalf("enrichment without known articles = %+v, %v", summary, err)
	}
	if states := countStates(t, ctx); states["pending"] != 40 {
		t.Fatalf("states = %v", states)
	}
}

func TestReplacementLoginTimeoutKeepsFinishedHeads(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	seedPending(t, ctx, 64)
	const login = "AUTHINFO USER fixture"
	var logins atomic.Int64
	var dropped atomic.Bool
	address := nntptest.Serve(t, func(command string) string {
		switch {
		case command == login:
			if logins.Add(1) > 2 {
				time.Sleep(400 * time.Millisecond)
			}
			return "281 OK\r\n"
		case command == "HEAD <pending-9@example.test>" && !dropped.Swap(true):
			return ""
		case strings.HasPrefix(command, "HEAD "):
			time.Sleep(time.Millisecond)
			return headReply(command, 0, strings.Trim(strings.TrimPrefix(command, "HEAD "), "<>"), true).Reply[0]
		}
		return ""
	})
	manager := usenet.New(db.From(ctx).Pool(), usenet.Config{
		Primary: usenet.Provider{NNTP: nntp.Config{
			Address: address, Username: "fixture", ReadTimeout: 200 * time.Millisecond,
			Pipeline: true, Limits: nntp.Limits{PipelineDepth: 8},
		}},
		Connections: 3, WebConnections: 1,
	})
	t.Cleanup(manager.Close)
	summary, err := retrieval.New(manager, retrieval.Config{}).Enrich(ctx, retrieval.EnrichOptions{})
	if err != nil || summary.Enriched != 64 {
		t.Fatalf("enrichment with a slow replacement login = %+v, %v", summary, err)
	}
}

func TestProviderFailureCommitsTheHeadsItAnswered(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	seedPending(t, ctx, 30)
	var answered atomic.Int64
	address := nntptest.Serve(t, func(command string) string {
		if !strings.HasPrefix(command, "HEAD ") || answered.Add(1) > 20 {
			return ""
		}
		return headReply(command, 0, strings.Trim(strings.TrimPrefix(command, "HEAD "), "<>"), true).Reply[0]
	})
	service := retrieval.New(managerForRetrieval(t, ctx, address, ""), retrieval.Config{})
	summary, err := service.Enrich(ctx, retrieval.EnrichOptions{})
	if err == nil || summary.Processed != 20 || summary.Enriched != 20 {
		t.Fatalf("partial enrichment = %+v, %v", summary, err)
	}
	if states := countStates(t, ctx); states["enriched"] != 20 || states["pending"] != 10 {
		t.Fatalf("states after a partial batch = %v", states)
	}
	assertRun(t, ctx, "enrich", "failed", 0, 20)
}

func TestLongDescriptionIsStored(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	const id = "long@example.test"
	seedRetrievalSpot(t, ctx, id)
	var words strings.Builder
	for i := 0; words.Len() < 900_000; i++ {
		fmt.Fprintf(&words, "w%x ", i)
	}
	address := nntptest.Serve(t, func(command string) string {
		if command != "HEAD <"+id+">" {
			return ""
		}
		var lines strings.Builder
		xml := "<Posting><Title>x</Title><Description>" + words.String() + "</Description><NZB><Segment>s@x</Segment></NZB></Posting>"
		for len(xml) > 0 {
			size := min(900, len(xml))
			lines.WriteString("X-XML: " + xml[:size] + "\r\n")
			xml = xml[size:]
		}
		return "221 0 <" + id + "> Headers\r\nMessage-ID: <" + id + ">\r\n" + lines.String() + ".\r\n"
	})
	service := retrieval.New(managerForRetrieval(t, ctx, address, ""), retrieval.Config{})
	if summary, err := service.Enrich(ctx, retrieval.EnrichOptions{}); err != nil || summary.Enriched != 1 {
		t.Fatalf("enrichment of a long description = %+v, %v", summary, err)
	}
	size, err := db.SelectOne[int](ctx, "SELECT char_length(description) FROM spots WHERE message_id = ?", id)
	if err != nil || size != 100_000 {
		t.Fatalf("stored description = %d characters, %v", size, err)
	}
}
