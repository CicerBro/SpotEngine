package feature_test

import (
	"slices"
	"testing"

	"go.laravel.com/db"

	"app/database/factories"
	"app/retrieval"
	"app/services"
	"app/spots"
	"app/tests"
)

func TestBackfilledPersonalRemovalStillRequiresVerifiedOwnership(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	q := db.From(ctx)
	article := catalogArticle("owner-check")
	command := spots.Moderation{
		CommandMessageID: "personal@example.test", TargetMessageID: article.MessageID,
		SignerFingerprint: "owner", CommandAt: article.PostedAt.AddDate(2, 0, 0), Verified: true, Backfilled: true,
	}
	if _, err := spots.Moderate(ctx, q, command); err != nil {
		t.Fatal(err)
	}
	if change, err := spots.Store(ctx, q, article, spots.Result{State: spots.Pending}); err != nil || !change.Added {
		t.Fatalf("waiting for owner = %+v, %v", change, err)
	}
	client.AssertDatabaseHas("spot_moderations", db.Values{"disposition": "pending", "backfilled": true})
	full := enrichedResult()
	full.Details.OwnerFingerprint = "another-owner"
	full.Details.Verified = true
	if change, err := spots.Apply(ctx, q, findArticle(t, ctx, article.MessageID), full); err != nil || change.Deleted {
		t.Fatalf("wrong owner = %+v, %v", change, err)
	}
	client.AssertDatabaseHas("spot_moderations", db.Values{"disposition": "unauthorized"})
	command.CommandMessageID = "correct@example.test"
	command.SignerFingerprint = full.Details.OwnerFingerprint
	command.Verified = false
	if change, err := spots.Moderate(ctx, q, command); err != nil || change.Deleted {
		t.Fatalf("unverified backfill = %+v, %v", change, err)
	}
	command.Verified = true
	command.Backfilled = false
	if change, err := spots.Moderate(ctx, q, command); err != nil || change.Deleted {
		t.Fatalf("forward removal = %+v, %v", change, err)
	}
	command.Backfilled = true
	if change, err := spots.Moderate(ctx, q, command); err != nil || !change.Deleted {
		t.Fatalf("same command during backfill = %+v, %v", change, err)
	}
	client.AssertDatabaseHas("spot_moderations", db.Values{"command_message_id": command.CommandMessageID, "backfilled": true, "disposition": "applied"})
	client.AssertDatabaseCount("spot_moderations", 2)
}

func TestRecheckGlobalModerationReusesStoredCommandsAndCommitsOnce(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	q := db.From(ctx)
	user := client.Create(factories.User)
	article := catalogArticle("existing")
	stored, err := spots.Store(ctx, q, article, enrichedResult())
	if err != nil {
		t.Fatal(err)
	}
	seedRetrievalSpot(t, ctx, "personal@example.test")
	if _, err := q.ExecContext(ctx, `INSERT INTO user_downloads(user_id,spot_id)
		SELECT $1,id FROM spots WHERE message_id=$2`, user.ID, article.MessageID); err != nil {
		t.Fatal(err)
	}
	_, err = q.ExecContext(ctx, `INSERT INTO spot_moderations
		(command_message_id, target_message_id, signer_id, signer_fingerprint, command_at, trusted_global, disposition, decided_at)
		VALUES ('second@example.test',$1,'mod','global',now(),true,'late',now()),
			('first@example.test',$1,'mod','global',now()-interval '1 hour',true,'late',now()),
			('missing@example.test','unseen@example.test','mod','global',now(),true,'late',now()),
			('owner@example.test','personal@example.test','owner','owner',now(),false,'late',now()),
			('old@example.test','gone@example.test','mod','global',now(),true,'applied',now()),
			('duplicate@example.test','gone@example.test','mod','global',now(),true,'late',now())`, article.MessageID)
	if err != nil {
		t.Fatal(err)
	}
	var evicted []string
	services.From(ctx).Retrieval = retrieval.New(nil, retrieval.Config{Evict: func(publicID string) error {
		client.AssertDatabaseMissing("spots", db.Values{"public_id": publicID})
		evicted = append(evicted, publicID)
		return nil
	}})
	client.Command("spot:recheck-global-moderation").AssertSuccessful().AssertErrorOutputContains("Global commands rechecked (4) | Spots removed (1)")
	client.Command("spot:recheck-global-moderation").AssertSuccessful().AssertErrorOutputContains("Global commands rechecked (0) | Spots removed (0)")
	if !slices.Equal(evicted, []string{stored.PublicID}) {
		t.Fatalf("evictions = %v", evicted)
	}
	client.AssertDatabaseCount("user_downloads", 0)
	client.AssertDatabaseHas("spots", db.Values{"message_id": "personal@example.test"})
	client.AssertDatabaseCount("retrieval_runs", 1)
	client.AssertDatabaseHas("retrieval_runs", db.Values{"deleted": 1})
	for command, outcome := range map[string]string{
		"first": "applied", "second": "already_removed", "missing": "pending",
		"owner": "late", "old": "applied", "duplicate": "already_removed",
	} {
		client.AssertDatabaseHas("spot_moderations", db.Values{"command_message_id": command + "@example.test", "disposition": outcome})
	}
	if change, err := spots.Store(ctx, q, article, enrichedResult()); err != nil || change.Added {
		t.Fatalf("reimport = %+v, %v", change, err)
	}
	if change, err := spots.Store(ctx, q, catalogArticle("unseen"), enrichedResult()); err != nil || !change.Rejected {
		t.Fatalf("missing target arrived = %+v, %v", change, err)
	}
}
