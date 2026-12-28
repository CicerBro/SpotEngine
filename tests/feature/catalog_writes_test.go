package feature_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"go.laravel.com/db"

	"app/database/factories"
	"app/spots"
	"app/tests"
)

func TestCatalogReplayAndStaleEnrichment(t *testing.T) {
	ctx := tests.New(t).Context()
	q := db.From(ctx)
	article := catalogArticle("replay")
	article.Title = "A release tt0023425"

	added, err := spots.Store(ctx, q, article, spots.Result{State: spots.Pending})
	if err != nil || !added.Added || uuid.MustParse(added.PublicID).Version() != 7 {
		t.Fatalf("initial insert = %+v, %v", added, err)
	}
	original := findArticle(t, ctx, article.MessageID)
	replay, err := spots.Store(ctx, q, article, spots.Result{State: spots.Pending})
	if err != nil || !replay.Stale || replay.Added {
		t.Fatalf("replay = %+v, %v", replay, err)
	}

	failed := spots.Result{State: spots.Retryable, At: article.PostedAt}
	if _, err := spots.Apply(ctx, q, original, failed); err != nil {
		t.Fatal(err)
	}
	stale, err := spots.Apply(ctx, q, original, failed)
	if err != nil || !stale.Stale {
		t.Fatalf("stale timeout = %+v, %v", stale, err)
	}
	pending := findArticle(t, ctx, article.MessageID)
	if pending.EnrichmentAttempts != 1 || pending.EnrichAfter == nil || !pending.EnrichAfter.Equal(article.PostedAt.Add(5*time.Minute)) {
		t.Fatalf("retry metadata = %+v", pending)
	}

	full := enrichedResult()
	full.Details.Website = "https://themoviedb.org/movie/123"
	success, err := spots.Apply(ctx, q, pending, full)
	if err != nil || !success.Enriched || success.PublicID != added.PublicID {
		t.Fatalf("enrichment = %+v, %v", success, err)
	}
	stale, err = spots.Apply(ctx, q, pending, spots.Result{Reason: spots.ReasonMissingArticle})
	if err != nil || !stale.Stale || stale.Deleted {
		t.Fatalf("stale definitive absence = %+v, %v", stale, err)
	}
	stored, err := spots.ByPublicID(ctx, q, added.PublicID)
	if err != nil || stored.EnrichmentState != spots.Enriched || stored.EnrichmentAttempts != 0 || stored.EnrichAfter != nil ||
		!slices.Equal(stored.ExternalIdentifiers, []string{"imdb:tt0023425", "tmdb_movie:123"}) {
		t.Fatalf("stored enrichment = %+v, %v", stored, err)
	}
}

func TestBulkEnrichmentChecksVersionsAndLeavesPolicyMatchesForIndividualWrites(t *testing.T) {
	ctx := tests.New(t).Context()
	q := db.From(ctx)
	var originals []spots.Spot
	var ids []string
	for _, name := range []string{"normal", "stale", "blocked", "moderated"} {
		spot := catalogArticle(name)
		spot.Title = "A release tt0023425"
		if _, err := spots.Store(ctx, q, spot, spots.Result{State: spots.Pending}); err != nil {
			t.Fatal(err)
		}
		originals = append(originals, findArticle(t, ctx, spot.MessageID))
		ids = append(ids, spot.MessageID)
	}
	if _, err := spots.Apply(ctx, q, originals[1], spots.Result{State: spots.Retryable}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO spot_bans (kind, type, value) VALUES ('blacklist', 'poster_key_id', 'blocked')`); err != nil {
		t.Fatal(err)
	}
	if _, err := spots.Moderate(ctx, q, spots.Moderation{
		CommandMessageID: "pending@example.test", TargetMessageID: ids[3], Verified: true,
		SignerFingerprint: "owner", CommandAt: originals[3].PostedAt.Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if err := spots.LockMessages(ctx, q, ids); err != nil {
		t.Fatal(err)
	}
	results := []spots.Result{enrichedResult(), enrichedResult(), enrichedResult(), enrichedResult()}
	results[0].Details.Website = "https://themoviedb.org/movie/123"
	results[2].Details.PosterKeyID = "blocked"
	results[3].Details.Verified = true
	results[3].Details.OwnerFingerprint = "owner"
	changed, err := spots.ApplyLockedEnrichments(ctx, q, originals, results)
	if err != nil || len(changed) != 1 || !changed[ids[0]] {
		t.Fatalf("bulk enrichment = %v, %v", changed, err)
	}
	got := findArticle(t, ctx, ids[0])
	if got.EnrichmentVersion != 1 || got.EnrichmentState != spots.Enriched ||
		!slices.Equal(got.ExternalIdentifiers, []string{"imdb:tt0023425", "tmdb_movie:123"}) {
		t.Fatalf("enriched spot = %+v", got)
	}
	for i, reason := range map[int]spots.Reason{2: spots.ReasonBannedPoster, 3: spots.ReasonAuthorizedModeration} {
		change, err := spots.Apply(ctx, q, originals[i], results[i])
		if err != nil || !change.Deleted || change.Reason != reason {
			t.Fatalf("individual write %d = %+v, %v", i, change, err)
		}
	}
}

func TestCatalogCandidatesUseIndependentQueues(t *testing.T) {
	ctx := tests.New(t).Context()
	q := db.From(ctx)
	older := catalogArticle("older-pending")
	newer := catalogArticle("newer-pending")
	newer.PostedAt = older.PostedAt.Add(time.Minute)
	retryA := catalogArticle("retry-a")
	retryB := catalogArticle("retry-b")
	future := catalogArticle("future")
	exhausted := catalogArticle("exhausted")
	for _, article := range []spots.Spot{older, newer, retryA, retryB, future, exhausted} {
		if _, err := spots.Store(ctx, q, article, spots.Result{State: spots.Pending}); err != nil {
			t.Fatal(err)
		}
	}
	for _, article := range []spots.Spot{retryA, retryB, future} {
		at := article.PostedAt
		if article.MessageID == future.MessageID {
			at = at.Add(time.Hour)
		}
		if _, err := spots.Apply(ctx, q, findArticle(t, ctx, article.MessageID), spots.Result{State: spots.Retryable, At: at}); err != nil {
			t.Fatal(err)
		}
	}
	for range spots.MaxAttempts {
		current := findArticle(t, ctx, exhausted.MessageID)
		if _, err := spots.Apply(ctx, q, current, spots.Result{State: spots.Retryable, At: current.PostedAt}); err != nil {
			t.Fatal(err)
		}
	}
	failed := findArticle(t, ctx, exhausted.MessageID)
	if failed.EnrichmentState != spots.Failed || failed.EnrichAfter != nil || failed.EnrichmentAttempts != spots.MaxAttempts {
		t.Fatalf("exhausted row = %+v", failed)
	}

	limits := spots.Candidates{Now: older.PostedAt.Add(5 * time.Minute), PendingLimit: 1, RetryLimit: 2}
	got := candidateMessageIDs(t, ctx, limits)
	if want := []string{newer.MessageID, retryA.MessageID, retryB.MessageID}; !slices.Equal(got, want) {
		t.Fatalf("scheduled candidates = %v, want %v", got, want)
	}
	limits.ExcludeIDs = []int64{findArticle(t, ctx, newer.MessageID).ID, findArticle(t, ctx, retryA.MessageID).ID}
	limits.FailedLimit = 1
	got = candidateMessageIDs(t, ctx, limits)
	if want := []string{older.MessageID, retryB.MessageID, exhausted.MessageID}; !slices.Equal(got, want) {
		t.Fatalf("manual candidates = %v, want %v", got, want)
	}
}

func TestCatalogOverviewRefreshInvalidatesInFlightResults(t *testing.T) {
	ctx := tests.New(t).Context()
	q := db.From(ctx)
	article := catalogArticle("revised")
	if _, err := spots.Store(ctx, q, article, spots.Result{State: spots.Pending}); err != nil {
		t.Fatal(err)
	}
	original := findArticle(t, ctx, article.MessageID)
	article.Title = "Revised title tt0000012"
	article.Tag = "tt0133093"
	updated, err := spots.RefreshOverview(ctx, q, original, article)
	if err != nil || updated.PublicID != original.PublicID || updated.EnrichmentVersion != original.EnrichmentVersion+1 ||
		!slices.Equal(updated.ExternalIdentifiers, []string{"imdb:tt0000012", "imdb:tt0133093"}) {
		t.Fatalf("updated overview = %+v, %v", updated, err)
	}
	if _, err := spots.RefreshOverview(ctx, q, original, article); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("stale overview refresh = %v", err)
	}
	if change, err := spots.Apply(ctx, q, original, spots.Result{Reason: spots.ReasonMissingArticle}); err != nil || !change.Stale {
		t.Fatalf("result tied to the old overview = %+v, %v", change, err)
	}
	if change, err := spots.Apply(ctx, q, updated, enrichedResult()); err != nil || !change.Enriched {
		t.Fatalf("result tied to the new overview = %+v, %v", change, err)
	}
}

func TestCatalogModerationWaitsForVerifiedOwnerAndSurvivesReplay(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)
	ctx := client.Context()
	q := db.From(ctx)
	article := catalogArticle("moderated")
	command := spots.Moderation{
		CommandMessageID: "valid-command@example.test", TargetMessageID: article.MessageID,
		SignerID: "short-key", SignerFingerprint: "owner-fingerprint", CommandAt: article.PostedAt.Add(time.Hour), Verified: true,
	}
	if change, err := spots.Moderate(ctx, q, command); err != nil || change.Deleted || change.Rejected {
		t.Fatalf("early command = %+v, %v", change, err)
	}
	if change, err := spots.Store(ctx, q, article, spots.Result{State: spots.Pending}); err != nil || !change.Added {
		t.Fatalf("pending target = %+v, %v", change, err)
	}
	pending := findArticle(t, ctx, article.MessageID)
	if _, err := q.ExecContext(ctx, `INSERT INTO user_downloads (user_id, spot_id) VALUES ($1, $2)`, user.ID, pending.ID); err != nil {
		t.Fatal(err)
	}
	full := enrichedResult()
	full.Details.Verified = true
	full.Details.PosterKeyID = command.SignerID
	full.Details.OwnerFingerprint = command.SignerFingerprint
	change, err := spots.Apply(ctx, q, pending, full)
	if err != nil || !change.Deleted || change.Reason != spots.ReasonAuthorizedModeration || change.PublicID != pending.PublicID {
		t.Fatalf("authorized deletion = %+v, %v", change, err)
	}
	if _, err := spots.ByPublicID(ctx, q, pending.PublicID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("old public link lookup = %v", err)
	}
	var downloadCount int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM user_downloads WHERE spot_id=$1`, pending.ID).Scan(&downloadCount); err != nil || downloadCount != 0 {
		t.Fatalf("download rows = %d, %v", downloadCount, err)
	}
	if replay, err := spots.Store(ctx, q, article, full); err != nil || replay.Added || replay.Rejected {
		t.Fatalf("moderated article replay = %+v, %v", replay, err)
	}
	if replay, err := spots.Moderate(ctx, q, command); err != nil || replay.Deleted {
		t.Fatalf("moderation replay = %+v, %v", replay, err)
	}
	var disposition string
	if err := q.QueryRowContext(ctx, `SELECT disposition FROM spot_moderations WHERE command_message_id=$1`, command.CommandMessageID).Scan(&disposition); err != nil || disposition != "applied" {
		t.Fatalf("moderation disposition = %q, %v", disposition, err)
	}
}

func TestCatalogModerationExcludesLateUnverifiedAndMismatchedCommands(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	q := db.From(ctx)
	article := catalogArticle("owner-check")
	full := enrichedResult()
	full.Details.Verified = true
	full.Details.PosterKeyID = "same-short-id"
	full.Details.OwnerFingerprint = "owner-fingerprint"
	if change, err := spots.Store(ctx, q, article, full); err != nil || !change.Added {
		t.Fatalf("insert owner target = %+v, %v", change, err)
	}

	command := spots.Moderation{
		CommandMessageID: "mismatch@example.test", TargetMessageID: article.MessageID, SignerID: "same-short-id",
		SignerFingerprint: "different-fingerprint", CommandAt: article.PostedAt.Add(time.Hour), Verified: true,
	}
	if change, err := spots.Moderate(ctx, q, command); err != nil || change.Deleted {
		t.Fatalf("mismatched owner = %+v, %v", change, err)
	}
	command.CommandMessageID = "late@example.test"
	command.CommandAt = article.PostedAt.Add(5*24*time.Hour + time.Second)
	command.SignerFingerprint = full.Details.OwnerFingerprint
	if change, err := spots.Moderate(ctx, q, command); err != nil || change.Deleted {
		t.Fatalf("late personal command = %+v, %v", change, err)
	}
	client.AssertDatabaseHas("spot_moderations", db.Values{"command_message_id": command.CommandMessageID, "disposition": "late"})
	command.CommandMessageID = "unverified@example.test"
	command.TrustedGlobal = true
	command.Verified = false
	if change, err := spots.Moderate(ctx, q, command); err != nil || change.Deleted {
		t.Fatalf("unverified command = %+v, %v", change, err)
	}
	_ = findArticle(t, ctx, article.MessageID)
	var count int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM spot_moderations WHERE target_message_id=$1`, article.MessageID).Scan(&count); err != nil || count != 2 {
		t.Fatalf("verified command audit rows = %d, %v", count, err)
	}
	command.CommandMessageID = "boundary@example.test"
	command.CommandAt = article.PostedAt.Add(120 * time.Hour)
	command.TrustedGlobal = false
	command.Verified = true
	if change, err := spots.Moderate(ctx, q, command); err != nil || !change.Deleted {
		t.Fatalf("owner at five days = %+v, %v", change, err)
	}
}

func TestCatalogTrustedGlobalModerationRejectsAnUnseenTarget(t *testing.T) {
	ctx := tests.New(t).Context()
	q := db.From(ctx)
	article := catalogArticle("unseen-moderated")
	command := spots.Moderation{
		CommandMessageID: "global-command@example.test", TargetMessageID: article.MessageID,
		CommandAt: article.PostedAt.AddDate(1, 0, 0), TrustedGlobal: true, Verified: true,
	}
	if _, err := spots.Moderate(ctx, q, command); err != nil {
		t.Fatal(err)
	}
	if change, err := spots.Store(ctx, q, article, spots.Result{State: spots.Pending}); err != nil || !change.Rejected || change.Added || change.Reason != spots.ReasonAuthorizedModeration {
		t.Fatalf("first arrival of the target = %+v, %v", change, err)
	}
	if change, err := spots.Store(ctx, q, article, enrichedResult()); err != nil || change.Rejected || change.Added {
		t.Fatalf("later replay of the target = %+v, %v", change, err)
	}
	if _, err := spots.GetByMessageID(ctx, q, article.MessageID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unseen moderated target was persisted: %v", err)
	}
}

func TestCatalogConcurrentModerationLocksAnAbsentTarget(t *testing.T) {
	ctx := tests.New(t).Context()
	pool := db.From(ctx).Pool()
	article := catalogArticle("locked-target")
	command := spots.Moderation{
		CommandMessageID: "locking-command@example.test", TargetMessageID: article.MessageID,
		CommandAt: article.PostedAt.Add(time.Hour), TrustedGlobal: true, Verified: true,
	}
	moderator, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer moderator.Rollback()
	if _, err := spots.Moderate(ctx, moderator, command); err != nil {
		t.Fatal(err)
	}

	ingestion, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ingestion.Rollback()
	if _, err := ingestion.ExecContext(ctx, `SET LOCAL lock_timeout='100ms'`); err != nil {
		t.Fatal(err)
	}
	_, err = spots.Store(ctx, ingestion, article, spots.Result{State: spots.Pending})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("ingestion while the absent target was locked: %v", err)
	}
	if err := ingestion.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := moderator.Rollback(); err != nil {
		t.Fatal(err)
	}

	retry, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer retry.Rollback()
	if change, err := spots.Store(ctx, retry, article, spots.Result{State: spots.Pending}); err != nil || !change.Added {
		t.Fatalf("ingestion after moderation rollback = %+v, %v", change, err)
	}
}

func TestCatalogInvalidationIsPermanentAndCommitsOnlyOnce(t *testing.T) {
	ctx := tests.New(t).Context()
	q := db.From(ctx)
	article := catalogArticle("invalid")
	failure := spots.Result{Reason: spots.ReasonMalformedXML}
	rollback := errors.New("simulate cancelled scan")
	err := db.Transaction(ctx, func(ctx context.Context) error {
		change, err := spots.Store(ctx, db.From(ctx), article, failure)
		if err != nil || !change.Rejected {
			t.Fatalf("uncommitted rejection = %+v, %v", change, err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if change, err := spots.Store(ctx, q, article, failure); err != nil || !change.Rejected {
		t.Fatalf("committed rejection = %+v, %v", change, err)
	}
	if change, err := spots.Store(ctx, q, article, failure); err != nil || change.Rejected {
		t.Fatalf("replayed rejection = %+v, %v", change, err)
	}
	if change, err := spots.Store(ctx, q, article, enrichedResult()); err != nil || change.Added {
		t.Fatalf("later provider replay = %+v, %v", change, err)
	}
}

func TestCatalogListImportAndVerifiedPosterOverride(t *testing.T) {
	ctx := tests.New(t).Context()
	q := db.From(ctx)
	const body = `<Keys>
		<Key Name=" Example ">rKflaUf7aBQ6pFGm34N/sf1klvSsk9RmCLQClebgdFfo8lXr1l7NKuty77wo4qsn</Key>
		<Key Name="Duplicate">rKflaUf7aBQ6pFGm34N/sf1klvSsk9RmCLQClebgdFfo8lXr1l7NKuty77wo4qsn</Key>
		<Key Name="Malformed">!</Key>
	</Keys>`
	list, err := spots.ParseList(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []spots.ListKind{spots.Blacklist, spots.Whitelist} {
		counts, err := spots.ImportList(ctx, q, kind, list)
		if err != nil || counts != (spots.ImportCounts{Total: 3, Imported: 1, Skipped: 2}) {
			t.Fatalf("%s import = %+v, %v", kind, counts, err)
		}
		counts, err = spots.ImportList(ctx, q, kind, list)
		if err != nil || counts != (spots.ImportCounts{Total: 3, Skipped: 3}) {
			t.Fatalf("%s replay = %+v, %v", kind, counts, err)
		}
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO spot_bans (kind, type, value) VALUES ('blacklist', 'poster', 'blocked poster')`); err != nil {
		t.Fatal(err)
	}

	claimed := catalogArticle("claimed")
	claimed.Poster = " Blocked Poster "
	full := enrichedResult()
	full.Details.PosterKeyID = "ziCA"
	if change, err := spots.Store(ctx, q, claimed, full); err != nil || !change.Rejected || change.Reason != spots.ReasonBannedPoster {
		t.Fatalf("unverified allowlist claim = %+v, %v", change, err)
	}
	verified := catalogArticle("verified")
	verified.Poster = claimed.Poster
	if change, err := spots.Store(ctx, q, verified, spots.Result{State: spots.Pending}); err != nil || !change.Added {
		t.Fatalf("overview awaits signer evidence = %+v, %v", change, err)
	}
	full.Details.Verified = true
	if change, err := spots.Apply(ctx, q, findArticle(t, ctx, verified.MessageID), full); err != nil || !change.Enriched {
		t.Fatalf("verified allowlist override = %+v, %v", change, err)
	}
	if _, err := q.ExecContext(ctx, `DELETE FROM spot_bans WHERE kind='whitelist' AND value='ziCA'`); err != nil {
		t.Fatal(err)
	}
	if change, err := spots.Apply(ctx, q, findArticle(t, ctx, verified.MessageID), spots.Result{State: spots.Pending}); err != nil || !change.Deleted || change.Reason != spots.ReasonBannedPoster {
		t.Fatalf("ban recheck = %+v, %v", change, err)
	}
}

func TestCatalogListCommandRemovesNewlyBlockedRows(t *testing.T) {
	const list = `<Keys><Key Name="Example">rKflaUf7aBQ6pFGm34N/sf1klvSsk9RmCLQClebgdFfo8lXr1l7NKuty77wo4qsn</Key></Keys>`
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bad" {
			_, _ = fmt.Fprint(w, `<Keys>`)
			return
		}
		_, _ = fmt.Fprint(w, list)
	}))
	defer source.Close()

	client := tests.New(t)
	ctx := client.Context()
	q := db.From(ctx)
	blocked := catalogArticle("import-command-blocked")
	allowed := catalogArticle("import-command-allowed")
	full := enrichedResult()
	full.Details.PosterKeyID = "ziCA"
	blockedRow, err := spots.Store(ctx, q, blocked, full)
	if err != nil || !blockedRow.Added {
		t.Fatalf("catalog before import = %+v, %v", blockedRow, err)
	}
	full.Details.Verified = true
	if change, err := spots.Store(ctx, q, allowed, full); err != nil || !change.Added {
		t.Fatalf("verified catalog before import = %+v, %v", change, err)
	}

	command := "spot:import-lists --blacklist-url=" + source.URL + "/blacklist --whitelist-url=" + source.URL + "/whitelist"
	client.Command(command).AssertSuccessful().AssertErrorOutputContains("Removed 1 blocked spots")
	if _, err := spots.ByPublicID(ctx, q, blockedRow.PublicID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("public ID for a blocked row remains visible: %v", err)
	}
	findArticle(t, ctx, allowed.MessageID)
	client.Command(command).AssertSuccessful().AssertErrorOutputContains("Removed 0 blocked spots")
	client.AssertDatabaseCount("spot_bans", 2)

	command = "spot:import-lists --blacklist-url=" + source.URL + "/bad --whitelist-url=" + source.URL + "/whitelist"
	client.Command(command).AssertFailed().AssertErrorOutputContains("parse Spotweb list XML")
	client.AssertDatabaseCount("spot_bans", 2)
}

func catalogArticle(key string) spots.Spot {
	return spots.Spot{
		MessageID: key + "@example.test", PostedAt: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
		Title: "Fixture " + key, Poster: "Catalog poster", CategoryCode: "01", Subcategories: []string{"01a00"},
	}
}

func enrichedResult() spots.Result {
	return spots.Result{State: spots.Enriched, Details: spots.Details{NZBSegments: []string{"segment@example.test"}}}
}

func findArticle(t *testing.T, ctx context.Context, messageID string) spots.Spot {
	t.Helper()
	article, err := spots.GetByMessageID(ctx, db.From(ctx), messageID)
	if err != nil {
		t.Fatal(err)
	}
	return article
}

func candidateMessageIDs(t *testing.T, ctx context.Context, options spots.Candidates) []string {
	t.Helper()
	candidates, err := spots.EnrichmentCandidates(ctx, db.From(ctx), options)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, candidate := range candidates {
		ids = append(ids, candidate.MessageID)
	}
	return ids
}

func TestVerifiedHeaderOwnerSurvivesEnrichmentWithoutVerifyingXML(t *testing.T) {
	ctx := tests.New(t).Context()
	q := db.From(ctx)
	source := catalogArticle("header-owner")
	source.OwnerFingerprint = "signed-header"
	if err := spots.LockMessages(ctx, q, []string{source.MessageID}); err != nil {
		t.Fatal(err)
	}
	if _, err := spots.InsertLockedOverviews(ctx, q, []spots.Spot{source}); err != nil {
		t.Fatal(err)
	}
	pending := findArticle(t, ctx, source.MessageID)
	full := enrichedResult()
	full.Details.OwnerFingerprint = "unsigned-xml"
	if _, err := spots.ApplyLockedEnrichments(ctx, q, []spots.Spot{pending}, []spots.Result{full}); err != nil {
		t.Fatal(err)
	}
	stored := findArticle(t, ctx, source.MessageID)
	if stored.EnrichmentState != spots.Enriched || stored.Verified || stored.OwnerFingerprint != source.OwnerFingerprint {
		t.Fatalf("unexpected owner after enrichment: %+v", stored)
	}
	command := spots.Moderation{CommandMessageID: "different@example.test", TargetMessageID: source.MessageID,
		SignerFingerprint: "unsigned-xml", CommandAt: source.PostedAt.Add(time.Hour), Verified: true}
	if change, err := spots.Moderate(ctx, q, command); err != nil || change.Deleted {
		t.Fatalf("unverified XML owner authorized: %+v, %v", change, err)
	}
	command.SignerFingerprint = source.OwnerFingerprint
	command.CommandMessageID = "correct@example.test"
	if change, err := spots.Moderate(ctx, q, command); err != nil || !change.Deleted {
		t.Fatalf("verified header owner rejected: %+v, %v", change, err)
	}
}
