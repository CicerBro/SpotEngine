package feature_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/crypt"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/queuetest"

	"app/actions"
	"app/database/factories"
	"app/jobs"
	"app/models"
	"app/tests"
)

func TestAdminRoutesDenyVisitorsAndOrdinaryUsers(t *testing.T) {
	client := tests.New(t)
	client.Get("/admin").AssertRedirectToRoute("login")
	member := client.Create(factories.User)
	target := client.Create(factories.User)
	recovery := fmt.Sprintf("/admin/users/%d/two-factor-recovery", target.ID)
	key := fmt.Sprintf("/admin/users/%d/api-key", target.ID)
	client.PostJSON(key, nil).AssertUnauthorized()
	client = client.ActingAs(&member)
	for _, path := range []string{"/admin", "/admin/users", "/admin/moderation", "/admin/cleanup", recovery} {
		client.Get(path).AssertForbidden()
	}
	client.Post("/admin/users", url.Values{}).AssertForbidden()
	client.Post("/admin/cleanup", url.Values{"scope": {"runs"}}).AssertForbidden()
	client.Post(recovery, url.Values{}).AssertForbidden()
	client.PostJSON(key, nil).AssertForbidden()
	client.Delete(fmt.Sprintf("/admin/users/%d", target.ID)).AssertForbidden()
	client.AssertDatabaseHas("users", db.Values{"id": target.ID, "api_key": target.APIKey})
}

func TestAdminUserSearchCreateAndDelete(t *testing.T) {
	client := tests.New(t)
	operator := client.Create(factories.User.State(factories.Admin))
	client = client.ActingAs(&operator)
	client.Get("/admin/users").AssertOK().AssertInertia("admin/users").
		AssertProp("users.0.id", operator.ID).
		AssertProp("users.0.can_delete", false).
		AssertProp("users.0.can_rotate_api_key", false).
		AssertProp("users.0.can_recover", false)
	client.Delete(fmt.Sprintf("/admin/users/%d", operator.ID)).AssertForbidden()
	client.AssertDatabaseHas("users", db.Values{"id": operator.ID})
	client.Post("/admin/users", url.Values{}).AssertInvalid("username", "display_name", "email")
	fields := url.Values{"username": {"Reader-Account"}, "display_name": {"Distinct Display"}, "email": {"unique-address@example.test"}}
	client.Post("/admin/users", fields).AssertRedirectToRoute("admin.users")
	created, err := model.Query[models.User]().WhereEq("username", "reader-account").First(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if created.Password != nil || created.APIKey == "" || !created.Active || created.Admin {
		t.Fatal("created user did not receive an active browser-setup account and API key")
	}
	client.Post("/admin/users", url.Values{
		"username": {"READER-ACCOUNT"}, "display_name": {"Duplicate"}, "email": {"another@example.test"},
	}).AssertInvalid("username")
	for _, term := range []string{"READER-ACCOUNT", "unique-address"} {
		response := client.Get("/admin/users?" + url.Values{"search": {term}}.Encode()).AssertOK()
		response.AssertInertia("admin/users").AssertPropCount("users", 1).AssertProp("users.0.id", created.ID).
			AssertProp("users.0.can_delete", true).AssertProp("users.0.can_recover", false)
		response.AssertDontSee(created.APIKey)
	}
	for _, term := range []string{created.APIKey, "Distinct Display", "%"} {
		client.Get("/admin/users?"+url.Values{"search": {term}}.Encode()).AssertOK().
			AssertInertia("admin/users").AssertPropCount("users", 0)
	}
	client.Delete(fmt.Sprintf("/admin/users/%d", created.ID)).AssertRedirectToRoute("admin.users")
	client.AssertDatabaseMissing("users", db.Values{"id": created.ID})
}

func TestDeletingAnAdministratorNeedsAPasswordAndLeavesARecord(t *testing.T) {
	client := tests.New(t)
	operator := client.Create(factories.User.State(factories.Admin))
	target := client.Create(factories.User.State(factories.Admin))
	path := fmt.Sprintf("/admin/users/%d", target.ID)
	client = client.ActingAs(&operator)

	client.Delete(path).AssertRedirectToRoute("password.confirm")
	client.AssertDatabaseHas("users", db.Values{"id": target.ID}).AssertDatabaseEmpty("account_security_events")
	client.PasswordConfirmed().Travel(16 * time.Minute).Delete(path).AssertRedirectToRoute("password.confirm")

	client.PasswordConfirmed().Delete(path).AssertRedirectToRoute("admin.users")
	client.AssertDatabaseMissing("users", db.Values{"id": target.ID}).
		AssertDatabaseHas("account_security_events", db.Values{
			"actor_id": operator.ID, "target_id": target.ID, "action": "admin_deleted", "outcome": "succeeded",
			"reason": "Deleted administrator " + target.Username,
		})

	err := actions.DeleteUser(client.Context(), actions.UserDeletion{TargetID: operator.ID, ActorID: target.ID, AllowAdmin: true})
	if !errors.Is(err, actions.ErrActorNotAdmin) {
		t.Fatalf("a deleted administrator could still delete the other one: %v", err)
	}
}

func TestAdminRotatesAPIKeyAndReceivesNewKeyWithoutPasswordPrompt(t *testing.T) {
	client := tests.New(t)
	api := client.NewBrowser()
	operator := client.Create(factories.User.State(factories.Admin))
	target := client.Create(factories.User)
	path := fmt.Sprintf("/admin/users/%d/api-key", target.ID)
	client = client.ActingAs(&operator)
	client.Get("/admin/users").AssertProp("users.0.id", target.ID).AssertProp("users.0.can_rotate_api_key", true)
	response := client.PostJSON(path, nil).AssertOK().AssertHeader("Cache-Control", "private, no-store")
	rotated := client.Find[models.User](target.ID).APIKey
	response.AssertJSONPath("apiKey", rotated).AssertDontSee(target.APIKey)
	client.Get("/admin/users").AssertDontSee(target.APIKey).AssertDontSee(rotated)
	api.Get("/api?t=search&apikey=" + url.QueryEscape(target.APIKey)).AssertUnauthorized()
	api.Get("/api?t=search&apikey=" + url.QueryEscape(rotated)).AssertOK()
	client.PostJSON(fmt.Sprintf("/admin/users/%d/api-key", operator.ID), nil).AssertForbidden()
	client.AssertDatabaseHas("users", db.Values{"id": operator.ID, "api_key": operator.APIKey})
}

func TestAdminCannotRotateKeysForInactiveUsersOrDuringTwoFactorReenrollment(t *testing.T) {
	client := tests.New(t)
	operator := client.Create(factories.User.State(factories.Admin))
	client = client.ActingAs(&operator)
	for _, changes := range []db.Values{{"active": false}, {"must_reenroll_two_factor": true}} {
		target := client.Create(factories.User)
		if err := model.Update(client.Context(), &target, changes); err != nil {
			t.Fatal(err)
		}
		path := fmt.Sprintf("/admin/users/%d/api-key", target.ID)
		client.Get("/admin/users").AssertProp("users.0.id", target.ID).AssertProp("users.0.can_rotate_api_key", false)
		client.PostJSON(path, nil).AssertNotFound()
		client.AssertDatabaseHas("users", db.Values{"id": target.ID, "api_key": target.APIKey})
	}
}

func TestAdminAssistedRecoveryRequiresPasswordAndIdentityVerification(t *testing.T) {
	client := tests.New(t)
	operator := client.Create(factories.User.State(factories.Admin))
	target := client.Create(factories.User)
	ctx := client.Context()
	credentials, err := auth.GenerateTwoFactorCredentials(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := model.Update(ctx, &target, db.Values{"two_factor": crypt.NewEncrypted(credentials), "remember_token": "previous-session-token"}); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/admin/users/%d/two-factor-recovery", target.ID)
	client = client.ActingAs(&operator)
	client.Get(path).AssertRedirectToRoute("password.confirm")
	client.Post(path, url.Values{"reason": {"Lost both factors"}, "verified": {"true"}}).AssertRedirectToRoute("password.confirm")
	client.PasswordConfirmed().Get(path).AssertOK().AssertInertia("admin/recovery").AssertProp("user.id", target.ID)
	client.Travel(16 * time.Minute).Get(path).AssertRedirectToRoute("password.confirm")
	client.PasswordConfirmed()
	client.Get(fmt.Sprintf("/admin/users/%d/two-factor-recovery", operator.ID)).AssertForbidden()
	client.Post(path, url.Values{"reason": {"Lost both factors"}}).AssertInvalid("verified")
	client.AssertDatabaseEmpty("account_security_events")
	client.Post(path, url.Values{"reason": {"Lost both factors"}, "verified": {"true"}}).AssertRedirectToRoute("admin.users")

	updated, err := model.Find[models.User](ctx, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.TwoFactor != nil || !updated.MustReenrollTwoFactor || updated.AuthRememberToken() == target.AuthRememberToken() {
		t.Fatal("recovery did not revoke the previous factor and sessions or require re-enrollment")
	}
	if updated.APIKey != target.APIKey || updated.AuthPassword() != target.AuthPassword() {
		t.Fatal("recovery changed the user's API key or password")
	}
	client.AssertDatabaseHas("account_security_events", db.Values{
		"actor_id": operator.ID, "target_id": target.ID, "action": "two_factor_reset", "reason": "Lost both factors", "outcome": "succeeded",
	})
}

func TestAdminDashboardShowsProviderOutageAndRedactedOperationalMetrics(t *testing.T) {
	client := tests.New(t)
	operator := client.Create(factories.User.State(factories.Admin))
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	client.TravelTo(now)
	ctx := client.Context()
	adminSQL(t, ctx, `INSERT INTO usenet_states
		(provider, newsgroup, initial_boundary, initial_floor, forward_article, backfill_article, upstream_article, updated_at)
		VALUES ('primary', 'free.pt', 30, 1, 120, 0, 132, ?)`, now)
	lastSuccess := now.Add(-time.Hour)
	adminSQL(t, ctx, `INSERT INTO retrieval_runs
		(command, provider, newsgroup, started_at, finished_at, outcome, rejected, deleted, rejection_reasons, deletion_reasons)
		VALUES ('retrieve', 'primary', 'free.pt', ?, ?, 'success', 1, 0, '{"malformed_xml":1}', '{}'),
		       ('retrieve', 'primary', 'free.pt', ?, ?, 'failed', 7, 0, '{"malformed_xml":7}', '{}'),
		       ('on-demand', 'primary', 'free.pt', ?, ?, 'success', 0, 2, '{}', '{"missing_article":2}')`,
		lastSuccess.Add(-time.Minute), lastSuccess, now.Add(-20*time.Minute), now.Add(-10*time.Minute), now.Add(-time.Minute), now)
	adminSQL(t, ctx, `INSERT INTO spots (message_id, title, category_code, spot_posted_at, enrichment_state, enrich_after)
		VALUES ('pending@admin.test', 'Pending', '01', ?, 'pending', NULL),
		       ('retry@admin.test', 'Retrievable', '01', ?, 'retryable', ?)`, now, now, now.Add(time.Hour))
	adminSQL(t, ctx, `INSERT INTO download_failures (day, attempts) VALUES (?::date, 3), (?::date, 8)`, "2026-12-20", "2026-12-13")
	adminSQL(t, ctx, `INSERT INTO failed_jobs (job_id, connection, queue, payload, error, failed_at)
		VALUES ('test-mail', 'database', 'default', '{"job":"laravel.mail.deliver","body":"private-reset-link"}', 'private-failure-detail', ?),
		       ('test-other', 'database', 'default', '{"job":"other"}', 'irrelevant-error', ?)`, now, now)

	response := client.ActingAs(&operator).Get("/admin").AssertOK()
	page := response.AssertInertia("admin/dashboard").
		AssertProp("dashboard.users", 1).
		AssertPropCount("dashboard.providers", 1).
		AssertProp("dashboard.providers.0.last_outcome", "failed").AssertProp("dashboard.providers.0.lag", 12).
		AssertProp("dashboard.recent_runs.0.rejection_reasons.malformed_xml", 7).
		AssertProp("dashboard.recent_runs.1.rejection_reasons.malformed_xml", 1).
		AssertPropCount("dashboard.enrichment", 2).
		AssertProp("dashboard.reasons.0.reason", "missing_article").AssertProp("dashboard.reasons.0.count", 2).
		AssertProp("dashboard.failed_jobs", 2).AssertProp("dashboard.download_errors", 3)
	if got := page.Prop[time.Time]("dashboard.providers.0.last_success"); !got.Equal(lastSuccess) {
		t.Fatalf("last success = %v, want %v", got, lastSuccess)
	}
	response.AssertDontSee("private-reset-link").AssertDontSee("private-failure-detail").AssertDontSee(operator.APIKey)
}

func TestAdminCleanupUsesIndependentRetentionAndKeepsModeration(t *testing.T) {
	client := tests.New(t)
	operator := client.Create(factories.User.State(factories.Admin))
	client = client.ActingAs(&operator)
	ctx := client.Context()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	client.TravelTo(now)
	oldID := catalogSpot(t, ctx, "Old-spot", "", now.AddDate(0, 0, -30).Add(-time.Second), "01", nil)
	boundaryID := catalogSpot(t, ctx, "Boundary-spot", "", now.AddDate(0, 0, -30), "01", nil)
	adminSQL(t, ctx, `INSERT INTO user_downloads (user_id, spot_id, downloaded_at)
		SELECT ?, id, ? FROM spots WHERE public_id = ?::uuid`, operator.ID, now, oldID)
	adminSQL(t, ctx, `INSERT INTO user_downloads (user_id, spot_id, downloaded_at)
		SELECT ?, id, ? FROM spots WHERE public_id = ?::uuid`, operator.ID, now.AddDate(0, 0, -91), boundaryID)
	oldRun := now.AddDate(0, 0, -90).Add(-time.Second)
	boundaryRun := now.AddDate(0, 0, -90)
	adminSQL(t, ctx, `INSERT INTO retrieval_runs (command, provider, newsgroup, started_at, finished_at, outcome)
		VALUES ('retrieve', 'expired', 'free.pt', ?, ?, 'success'),
		       ('retrieve', 'boundary', 'free.pt', ?, ?, 'success'),
		       ('enrich', 'active', 'free.pt', ?, NULL, 'running')`, oldRun, oldRun, boundaryRun, boundaryRun, oldRun)
	adminSQL(t, ctx, `INSERT INTO spot_moderations
		(command_message_id, target_message_id, signer_id, signer_fingerprint, command_at, trusted_global, disposition)
		VALUES ('mod@admin.test', 'missing@admin.test', 'moderator', 'fingerprint-not-exposed', ?, true, 'applied')`, oldRun)

	client.Get("/admin/cleanup").AssertOK().AssertInertia("admin/cleanup")
	client.Post("/admin/cleanup", url.Values{"scope": {"runs"}}).AssertRedirectToRoute("admin.cleanup")
	client.AssertDatabaseMissing("retrieval_runs", db.Values{"provider": "expired"}).
		AssertDatabaseHas("retrieval_runs", db.Values{"provider": "boundary"}).
		AssertDatabaseHas("retrieval_runs", db.Values{"provider": "active"}).
		AssertDatabaseCount("spots", 2).AssertDatabaseCount("user_downloads", 2)
	client.Post("/admin/cleanup", url.Values{"scope": {"downloads"}}).AssertRedirectToRoute("admin.cleanup")
	client.AssertDatabaseCount("spots", 2).AssertDatabaseCount("retrieval_runs", 2).AssertDatabaseCount("user_downloads", 1)

	client.Post("/admin/cleanup", url.Values{"scope": {"spots"}, "days": {"30"}}).AssertInvalid("confirmed")
	client.AssertDatabaseCount("spots", 2)
	client.Post("/admin/cleanup", url.Values{"scope": {"spots"}, "days": {"30"}, "confirmed": {"true"}}).AssertRedirectToRoute("admin.cleanup")
	client.AssertDatabaseMissing("spots", db.Values{"public_id": oldID}).
		AssertDatabaseHas("spots", db.Values{"public_id": boundaryID}).AssertDatabaseEmpty("user_downloads")
	client.Get("/spots/" + oldID + "/nzb").AssertNotFound()
	response := client.Get("/admin/moderation").AssertOK()
	response.AssertInertia("admin/moderation").AssertProp("decisions.0.command_message_id", "mod@admin.test").
		AssertProp("decisions.0.disposition", "applied")
	response.AssertDontSee("fingerprint-not-exposed")
}

func TestAdminCleanupRunsInTheQueue(t *testing.T) {
	client := tests.New(t)
	operator := client.Create(factories.User.State(factories.Admin))
	client = client.ActingAs(&operator)
	client.FreezeSecond()
	queued := queuetest.New(client)

	client.Post("/admin/cleanup", url.Values{"scope": {"unknown"}}).AssertInvalid("scope")
	queued.AssertNothingPushed()
	form := url.Values{"scope": {"spots"}, "days": {"30"}, "confirmed": {"true"}}
	client.Post("/admin/cleanup", form).AssertRedirectToRoute("admin.cleanup")
	client.Post("/admin/cleanup", form).AssertRedirectToRoute("admin.cleanup")
	client.Post("/admin/cleanup", url.Values{"scope": {"files"}}).AssertRedirectToRoute("admin.cleanup")

	queued.AssertPushedTimes[jobs.Cleanup](2)
	cutoff := date.Now(client.Context()).AddDate(0, 0, -30)
	queued.AssertPushed(func(job queuetest.Job[jobs.Cleanup]) bool {
		return job.Job.Scope == jobs.CleanupSpots && job.Job.SpotsBefore.Equal(cutoff)
	})
	client.Attempt(jobs.Cleanup{Scope: jobs.CleanupSpots}).AssertFailed()
}

func TestSpotCleanupContinuesWhenACachedFileCannotBeRemoved(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	now := date.Now(ctx)
	catalogSpot(t, ctx, "Old-one", "", now.AddDate(0, 0, -40), "01", nil)
	catalogSpot(t, ctx, "Old-two", "", now.AddDate(0, 0, -41), "01", nil)
	count, err := actions.DeleteOldSpots(ctx, now.AddDate(0, 0, -30), func(string) error { return errors.New("disk error") })
	if err != nil || count != 2 {
		t.Fatalf("cleanup = %d, %v", count, err)
	}
	client.AssertDatabaseEmpty("spots")
}

func TestPagesOnlyRunScriptsWithTheirNonce(t *testing.T) {
	client := tests.New(t)
	response := client.Get("/login").AssertOK()
	policy := response.Header.Get("Content-Security-Policy")
	_, rest, _ := strings.Cut(policy, "'nonce-")
	nonce, _, _ := strings.Cut(rest, "'")
	if nonce == "" || !strings.Contains(policy, "'strict-dynamic'") || strings.Contains(policy, "unsafe-inline") {
		t.Fatalf("unexpected policy %q", policy)
	}
	response.AssertSee(`<script nonce="` + nonce + `">`)
	if client.Get("/login").Header.Get("Content-Security-Policy") == policy {
		t.Fatal("two responses shared a nonce")
	}
}

func adminSQL(t *testing.T, ctx context.Context, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(ctx, query, args...); err != nil {
		t.Fatal(err)
	}
}
