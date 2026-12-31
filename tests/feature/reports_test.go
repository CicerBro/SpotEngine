package feature_test

import (
	"fmt"
	"net"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	"app/database/factories"
	"app/nntp/nntptest"
	"app/retrieval"
	"app/services"
	"app/tests"
)

func TestReportMigrationPreservesCountsOnExistingSpots(t *testing.T) {
	client := tests.CommittedBefore(t, "2026_12_31_160700_move_report_counts_to_spots")
	ctx := client.Context()
	posted := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	catalogSpot(t, ctx, "Existing", "", posted, "01", nil)
	catalogSpot(t, ctx, "Clean", "", posted, "01", nil)
	if _, err := db.Exec(ctx, `INSERT INTO spot_report_refs (report_hash, target_message_id)
		VALUES ('one', 'Existing@test.invalid'), ('two', 'Existing@test.invalid'), ('three', 'Missing@test.invalid')`); err != nil {
		t.Fatal(err)
	}

	client.Command("migrate").AssertSuccessful()
	client.AssertDatabaseCount("spots", 2).
		AssertDatabaseHas("spots", db.Values{"title": "Existing", "report_count": 2}).
		AssertDatabaseHas("spots", db.Values{"title": "Clean", "report_count": 0})
	if gone, err := db.SelectOne[bool](ctx, "SELECT to_regclass('spot_report_refs') IS NULL"); err != nil || !gone {
		t.Fatalf("report references removed = %v, error = %v", gone, err)
	}
}

func TestReportBackfillAndNewReportsReachCatalogAndDetails(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	user := client.Create(factories.User)
	posted := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	id := catalogSpot(t, ctx, "Existing", "", posted, "01", nil)
	catalogSpot(t, ctx, "Clean", "", posted.Add(-time.Hour), "01", nil)
	group := nntptest.Step{Command: "GROUP free.willey", Reply: []string{"211 6 9 14 free.willey\r\n"}}
	newGroup := nntptest.Step{Command: "GROUP free.willey", Reply: []string{"211 7 9 15 free.willey\r\n"}}
	newest := reportRow(14, "one", "Existing") + reportRow(13, "one", "Existing")
	history := reportRow(9, "five", "Existing") + reportRow(10, "two", "Existing") + reportRow(11, "three", "Later") + overviewRow(12)
	address := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), group, reportOverview("13-14", newest)},
		[]nntptest.Step{greeting(), newGroup, reportOverview("15-15", reportRow(15, "four", "Existing"))},
		[]nntptest.Step{greeting(), newGroup, reportOverview("9-12", history)},
		[]nntptest.Step{greeting(), newGroup},
	)
	original := services.From(ctx).Retrieval
	services.From(ctx).Retrieval = retrieval.New(managerForRetrieval(t, ctx, address, ""), retrieval.Config{InitialArticles: 1})
	client.Command("spot:retrieve-reports --limit=2").AssertSuccessful().AssertErrorOutputContains("4 article numbers")
	assertRun(t, ctx, "reports", "success", 1, 0)
	client.Command("spot:retrieve-reports --limit=1").AssertSuccessful()
	client.AssertDatabaseHas("usenet_states", db.Values{"newsgroup": "free.willey", "backfill_article": 12, "forward_article": 15})
	client.Command("spot:retrieve-reports").AssertSuccessful()
	assertRun(t, ctx, "reports", "success", 2, 0)
	client.Command("spot:retrieve-reports --reset-backfill").AssertFailed()
	client.Command("spot:retrieve-reports").AssertSuccessful()
	assertRun(t, ctx, "reports", "success", 0, 0)
	client.AssertDatabaseCount("spots", 2)
	services.From(ctx).Retrieval = original
	catalogSpot(t, ctx, "Later", "", posted.Add(time.Hour), "01", nil)
	client.ActingAs(&user).Get("/").AssertOK().AssertInertia("Spots/Index").
		AssertProp("spots.data.0.report_count", 0).
		AssertProp("spots.data.1.id", id).
		AssertProp("spots.data.1.report_count", 4).
		AssertProp("spots.data.2.report_count", 0)
	client.ActingAs(&user).Get("/spots/"+id).AssertOK().AssertInertia("Spots/Show").
		AssertProp("spot.report_count", 4).AssertPropMissing("spot.message_id")
}

func TestConfiguredGroupsKeepIndependentCheckpointsAndResumeFailedReports(t *testing.T) {
	address := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), {Command: "GROUP test.spots", Reply: []string{"211 1 1 1 test.spots\r\n"}}, overviewReply(1)},
		[]nntptest.Step{greeting(), {Command: "GROUP test.reports", Reply: []string{"211 2 5 6 test.reports\r\n"}},
			reportOverview("5-6", reportRow(5, "one", "Existing")+reportRow(7, "unexpected", "Existing"))},
		[]nntptest.Step{greeting(), {Command: "GROUP test.reports", Reply: []string{"211 2 5 6 test.reports\r\n"}},
			reportOverview("5-6", reportRow(5, "one", "Existing"))},
	)
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	client := tests.Committed(t, laraveltest.Env(map[string]string{
		"NNTP_HOST": host, "NNTP_PORT": port, "NNTP_TLS": "false", "NNTP_COMPRESS": "false",
		"NNTP_GROUP": "test.spots", "NNTP_REPORT_GROUP": "test.reports", "NNTP_CONNECTIONS": "1",
	}))
	client.Command("spot:retrieve --initial-scan").AssertSuccessful()
	catalogSpot(t, client.Context(), "Existing", "", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), "01", nil)
	client.Command("spot:retrieve-reports").AssertFailed()
	client.AssertDatabaseHas("spots", db.Values{"title": "Existing", "report_count": 0}).
		AssertDatabaseHas("usenet_states", db.Values{"newsgroup": "test.reports", "backfill_article": 6})
	client.Command("spot:retrieve-reports").AssertSuccessful()
	client.AssertDatabaseHas("spots", db.Values{"title": "Existing", "report_count": 1}).
		AssertDatabaseHas("usenet_states", db.Values{"newsgroup": "test.spots", "forward_article": 1, "backfill_article": 0}).
		AssertDatabaseHas("usenet_states", db.Values{"newsgroup": "test.reports", "forward_article": 6, "backfill_article": 4})
}

func reportRow(number int, id, target string) string {
	return fmt.Sprintf("%d\tREPORT <%s@test.invalid> Title\tReporter\tDate\t<%s@test.invalid>\t\t120\t1\r\n", number, target, id)
}

func reportOverview(numbers, rows string) nntptest.Step {
	return nntptest.Step{Command: "XOVER " + numbers, Reply: []string{"224 Overview\r\n" + rows + ".\r\n"}}
}
