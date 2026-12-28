package feature_test

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"net/url"
	"os"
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

func TestSettingsRequireAdmin(t *testing.T) {
	client := tests.New(t)
	fields := url.Values{"batch_size": {"900"}}
	client.Get("/admin/settings").AssertRedirectToRoute("login")
	client.Patch("/admin/settings", fields).AssertRedirectToRoute("login")
	member := client.Create(factories.User)
	client = client.ActingAs(&member)
	client.Get("/admin/settings").AssertForbidden()
	client.Patch("/admin/settings", fields).AssertForbidden()
	client.AssertDatabaseEmpty("app_setting_changes")
}

func TestAdminSettingsInheritDefaultsAndAuditOnlyChangedFields(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"RETRIEVE_BATCH_SIZE": "723", "RETRIEVE_OVERVIEW_BATCH_SIZE": "5400",
		"CACHE_NZB_RETENTION_DAYS": "8", "RUN_RETENTION_DAYS": "42",
	}))
	operator := client.Create(factories.User.State(factories.Admin))
	second := client.Create(factories.User.State(factories.Admin))
	client = client.ActingAs(&operator)
	client.Get("/admin/settings").AssertOK().AssertInertia("admin/settings").
		AssertProp("defaults.batch_size", 723).AssertProp("defaults.overview_batch_size", 5400).
		AssertProp("defaults.nzb_days", 8).AssertProp("defaults.run_days", 42).AssertPropCount("changes", 0)

	fields := url.Values{"batch_size": {"700"}, "nzb_days": {"15"}}
	client.Patch("/admin/settings", fields).AssertRedirectToRoute("admin.settings")
	client.Patch("/admin/settings", fields).AssertRedirectToRoute("admin.settings")
	client.AssertDatabaseCount("app_settings", 1).AssertDatabaseCount("app_setting_changes", 2).
		AssertDatabaseHas("app_settings", db.Values{"batch_size": 700, "nzb_days": 15, "updated_by": operator.ID}).
		AssertDatabaseHas("app_setting_changes", db.Values{
			"actor_id": operator.ID, "setting": "nzb_days", "old_value": 8, "new_value": 15, "reset": false,
		})

	client = client.ActingAs(&second)
	client.PatchJSON("/admin/settings", map[string]any{"batch_size": nil, "retry_limit": 50}).
		AssertRedirectToRoute("admin.settings")
	client.AssertDatabaseHas("app_settings", db.Values{"batch_size": nil, "nzb_days": 15, "retry_limit": 50, "updated_by": second.ID}).
		AssertDatabaseCount("app_setting_changes", 4).
		AssertDatabaseHas("app_setting_changes", db.Values{
			"actor_id": second.ID, "setting": "batch_size", "old_value": 700, "new_value": 723, "reset": true,
		})
	response := client.Get("/admin/settings").AssertOK()
	response.AssertInertia("admin/settings").AssertProp("overrides.nzb_days", 15).
		AssertProp("changes.0.username", second.Username).AssertProp("changes.1.reset", true)
	response.AssertDontSee(second.APIKey)
}

func TestInvalidAdminSettingsAreRejectedTogether(t *testing.T) {
	client := tests.New(t)
	operator := client.Create(factories.User.State(factories.Admin))
	client = client.ActingAs(&operator)
	client.Patch("/admin/settings", url.Values{
		"batch_size": {"0"}, "overview_batch_size": {"50001"}, "enrich_limit": {"100001"}, "retry_limit": {"-1"},
		"download_days": {"0"}, "image_days": {"36501"}, "nzb_days": {"-1"}, "run_days": {"100000"},
	}).AssertInvalid("batch_size", "overview_batch_size", "enrich_limit", "retry_limit", "download_days", "image_days", "nzb_days", "run_days")
	client.Patch("/admin/settings", url.Values{"batch_size": {"12.5"}, "enrich_limit": {"1200"}}).AssertInvalid("batch_size")
	client.AssertDatabaseEmpty("app_setting_changes")
}

func TestAdminRetentionChangesOnlyApplyAtCleanup(t *testing.T) {
	client := tests.New(t)
	operator := client.Create(factories.User.State(factories.Admin))
	client = client.ActingAs(&operator)
	ctx := client.Context()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	client.TravelTo(now)
	old := now.AddDate(0, 0, -7)
	spot := catalogSpot(t, ctx, "Old download", "", old, "01", nil)
	adminSQL(t, ctx, `INSERT INTO user_downloads (user_id, spot_id, downloaded_at)
		SELECT ?, id, ? FROM spots WHERE public_id = ?::uuid`, operator.ID, old, spot)
	adminSQL(t, ctx, `INSERT INTO retrieval_runs (command, provider, newsgroup, started_at, finished_at, outcome)
		VALUES ('retrieve', 'primary', 'free.pt', ?, ?, 'success'), ('enrich', 'primary', 'free.pt', ?, NULL, 'running')`, old, old, old)

	client.Patch("/admin/settings", url.Values{"run_days": {"5"}, "download_days": {"7"}}).AssertRedirectToRoute("admin.settings")
	client.Get("/admin/cleanup").AssertInertia("admin/cleanup").AssertProp("run_days", 5).AssertProp("download_days", 7)
	client.AssertDatabaseCount("retrieval_runs", 2).AssertDatabaseCount("user_downloads", 1)
	client.Post("/admin/cleanup", url.Values{"scope": {"runs"}}).AssertRedirectToRoute("admin.cleanup")
	client.Command("spot:prune-download-history").AssertSuccessful()
	client.AssertDatabaseCount("retrieval_runs", 1).AssertDatabaseHas("retrieval_runs", db.Values{"outcome": "running"}).
		AssertDatabaseCount("user_downloads", 1)
	client.Patch("/admin/settings", url.Values{"download_days": {"6"}}).AssertRedirectToRoute("admin.settings")
	client.Post("/admin/cleanup", url.Values{"scope": {"downloads"}}).AssertRedirectToRoute("admin.cleanup")
	client.AssertDatabaseEmpty("user_downloads").AssertDatabaseCount("spots", 1)
}

func TestOverviewBatchSettingsAndCommandOverride(t *testing.T) {
	client := tests.Committed(t)
	operator := client.Create(factories.User.State(factories.Admin))
	client = client.ActingAs(&operator)
	ctx := client.Context()
	address := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), groupReply(7), {Command: "XOVER 6-7", Reply: []string{"224 Overview\r\n.\r\n"}}},
		[]nntptest.Step{greeting(), groupReply(7), overviewReply(5)},
		[]nntptest.Step{greeting(), groupReply(7), overviewReply(4)},
		[]nntptest.Step{greeting(), groupReply(7), {Command: "XOVER 1-3", Reply: []string{"224 Overview\r\n.\r\n"}}},
	)
	services.From(ctx).Retrieval = retrieval.New(managerForRetrieval(t, ctx, address, ""), retrieval.Config{})
	client.Patch("/admin/settings", url.Values{"overview_batch_size": {"2"}}).AssertRedirectToRoute("admin.settings")
	client.Command("spot:retrieve --initial-scan --limit=3 -v").AssertSuccessful().AssertErrorOutputContains("Articles 6-7")
	client.Patch("/admin/settings", url.Values{"overview_batch_size": {"1"}}).AssertRedirectToRoute("admin.settings")
	client.Command("spot:retrieve --initial-scan --limit=1 -v").AssertSuccessful().AssertErrorOutputContains("Articles 4-4")
	client.Command("spot:retrieve --initial-scan --batch-size=3 -v").AssertSuccessful().AssertErrorOutputContains("Articles 1-3")
}

func TestEnrichmentKeepsOneSettingsSnapshotPerRun(t *testing.T) {
	client := tests.Committed(t)
	operator := client.Create(factories.User.State(factories.Admin))
	client = client.ActingAs(&operator)
	ctx := client.Context()
	for _, id := range []string{"first@example.test", "second@example.test", "third@example.test", "fourth@example.test"} {
		seedRetrievalSpot(t, ctx, id)
	}
	address := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), headReply("HEAD <fourth@example.test>", 0, "fourth@example.test", true)},
		[]nntptest.Step{greeting(), headReply("HEAD <third@example.test>", 0, "third@example.test", true)},
		[]nntptest.Step{greeting(), headReply("HEAD <first@example.test>", 0, "first@example.test", true)},
	)
	service := retrieval.New(managerForRetrieval(t, ctx, address, ""), retrieval.Config{})
	services.From(ctx).Retrieval = service
	client.Patch("/admin/settings", url.Values{"batch_size": {"1"}, "enrich_limit": {"2"}}).AssertRedirectToRoute("admin.settings")
	summary, err := service.Enrich(ctx, retrieval.EnrichOptions{Scheduled: true, Progress: func(p retrieval.EnrichProgress) {
		if p.Processed == 0 {
			client.Patch("/admin/settings", url.Values{"batch_size": {"3"}, "enrich_limit": {"3"}, "retry_limit": {"1"}}).
				AssertRedirectToRoute("admin.settings")
		}
	}})
	if err != nil || summary.Processed != 2 {
		t.Fatalf("enrichment = %+v, error = %v", summary, err)
	}
	adminSQL(t, ctx, `UPDATE spots SET enrichment_state='retryable', enrich_after=now()-interval '1 hour' WHERE enrichment_state='pending'`)
	client.Command("spot:enrich -v").AssertSuccessful().AssertErrorOutputContains("Spots 1-1 | 1/1 processed")
	client.AssertDatabaseHas("spots", db.Values{"message_id": "second@example.test", "enrichment_state": "retryable"})
}

func TestCacheSettingsApplyIndependentlyToFiles(t *testing.T) {
	client := tests.New(t)
	operator := client.Create(factories.User.State(factories.Admin))
	client = client.ActingAs(&operator)
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	server := tests.ServeBodies(t, map[string]string{
		"nzb@example.test":   mediaFixtureNZB,
		"image@example.test": "Content-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString(data.Bytes()),
	})
	_, _, root := installTestDownloads(t, client, server, nil)
	_, id := mediaSpot(t, client.Context(), "Retention", []string{"nzb@example.test"}, []string{"image@example.test"})
	client.Get("/spots/"+id+"/image").AssertOK().AssertHeader("Content-Type", "image/png")
	client.Get("/spots/" + id + "/nzb").AssertOK()
	nzb := singleMediaFile(t, root, "nzb", id, ".nzb.gz")
	cover := singleMediaFile(t, root, "images", id, ".png")
	client.Travel(48 * time.Hour)
	client.Patch("/admin/settings", url.Values{"nzb_days": {"1"}, "image_days": {"3"}}).AssertRedirectToRoute("admin.settings")
	client.Command("spot:prune-cache").AssertSuccessful()
	if _, err := os.Stat(nzb); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired NZB still present: %v", err)
	}
	if _, err := os.Stat(cover); err != nil {
		t.Fatal(err)
	}
	client.Patch("/admin/settings", url.Values{"image_days": {"1"}}).AssertRedirectToRoute("admin.settings")
	client.Post("/admin/cleanup", url.Values{"scope": {"files"}}).AssertRedirectToRoute("admin.cleanup")
	if _, err := os.Stat(cover); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired image still present: %v", err)
	}
}
