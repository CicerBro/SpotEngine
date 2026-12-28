package spots

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"app/spotnet"
)

type Reason string

const (
	ReasonMissingArticle       Reason = "missing_article"
	ReasonInvalidProof         Reason = "invalid_proof_of_work"
	ReasonMissingXML           Reason = "missing_xml"
	ReasonMalformedXML         Reason = "malformed_xml"
	ReasonUnusableNZB          Reason = "unusable_nzb"
	ReasonOversizedMetadata    Reason = "oversized_metadata"
	ReasonBannedPoster         Reason = "banned_poster"
	ReasonAuthorizedModeration Reason = "authorized_moderation"

	MaxAttempts = 5
)

type Details struct {
	Description      string
	Website          string
	PosterKeyID      string
	OwnerFingerprint string
	NZBSegments      []string
	ImageSegments    []string
	Verified         bool
}

type Result struct {
	State   State
	Reason  Reason
	Details Details
	At      time.Time
}

// Unresolved reports that no provider settled the lookup, so nothing changes.
func (r Result) Unresolved() bool { return r.State == Pending && r.Reason == "" }

type Change struct {
	Added    bool
	Enriched bool
	Rejected bool
	Deleted  bool
	Stale    bool
	Reason   Reason
	PublicID string
}

const lockListPolicy = `WITH policy AS MATERIALIZED (SELECT pg_advisory_xact_lock_shared(1936748403, 1))`

// LockMessages serializes catalog changes even when a target row is missing.
// A batch must lock all its targets in this order before applying any changes.
func LockMessages(ctx context.Context, tx Queryer, messageIDs []string) error {
	if len(messageIDs) == 0 {
		return nil
	}
	for _, id := range messageIDs {
		if !validMessageID(id) {
			return errors.New("invalid catalog message ID")
		}
	}
	_, err := tx.ExecContext(ctx, lockListPolicy+`
		SELECT pg_advisory_xact_lock(1936748404, lock_key) FROM policy CROSS JOIN
		(SELECT DISTINCT hashtext(id) AS lock_key FROM unnest($1::text[]) AS ids(id)) AS keys
		ORDER BY lock_key`,
		messageIDs)
	return err
}

func lockMessage(ctx context.Context, tx Queryer, messageID string) error {
	if !validMessageID(messageID) {
		return errors.New("invalid catalog message ID")
	}
	_, err := tx.ExecContext(ctx, lockListPolicy+`
		SELECT pg_advisory_xact_lock(1936748404, hashtext($1)) FROM policy`, messageID)
	return err
}

func validMessageID(id string) bool {
	normalized, err := spotnet.NormalizeMessageID(id)
	return err == nil && id == normalized
}

// Store inserts an unseen article using the caller's transaction. On replay,
// the caller can reload the existing version and decide whether to apply a result.
func Store(ctx context.Context, tx Queryer, spot Spot, result Result) (Change, error) {
	if err := lockMessage(ctx, tx, spot.MessageID); err != nil {
		return Change{}, err
	}

	_, err := GetByMessageID(ctx, tx, spot.MessageID)
	if err == nil {
		return Change{Stale: true}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Change{}, err
	}

	removed, err := permanentlyRemoved(ctx, tx, spot.MessageID)
	if err != nil || removed {
		return Change{}, err
	}

	spot = cleanOverview(spot)
	if err := setResult(&spot, result, true); err != nil {
		return Change{}, err
	}
	applied, err := evaluateModerations(ctx, tx, spot)
	if err != nil {
		return Change{}, err
	}
	if applied {
		return Change{Rejected: true, Reason: ReasonAuthorizedModeration}, nil
	}

	reason, err := rejectionReason(ctx, tx, spot, result)
	if err != nil {
		return Change{}, err
	}
	if reason != "" {
		added, err := recordInvalidation(ctx, tx, spot.MessageID, reason)
		return Change{Rejected: added, Reason: reason}, err
	}

	var publicID string
	err = tx.QueryRowContext(ctx, `INSERT INTO spots (
		message_id, spot_posted_at, title, poster, tag, size, category_code, subcategories,
		description, website, poster_key_id, owner_fingerprint, external_identifiers, nzb_segments,
		image_segments, is_verified, enrichment_state, enrichment_version, enrichment_attempts, enrich_after, enriched_at
	) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21)
	ON CONFLICT (message_id) DO NOTHING RETURNING public_id::text`, spot.MessageID, spot.PostedAt, spot.Title,
		spot.Poster, spot.Tag, spot.Size, spot.CategoryCode, jsonStrings(spot.Subcategories), spot.Description,
		spot.Website, spot.PosterKeyID, spot.OwnerFingerprint, jsonStrings(spot.ExternalIdentifiers), jsonStrings(spot.NZBSegments),
		jsonStrings(spot.ImageSegments), spot.Verified, spot.EnrichmentState, spot.EnrichmentVersion,
		spot.EnrichmentAttempts, spot.EnrichAfter, spot.EnrichedAt).Scan(&publicID)
	if errors.Is(err, sql.ErrNoRows) {
		return Change{Stale: true}, nil
	}
	if err != nil {
		return Change{}, err
	}
	return Change{Added: true, Enriched: spot.EnrichmentState == Enriched, PublicID: publicID}, nil
}

// Apply conditionally uses the result from a lookup taken before network I/O.
func Apply(ctx context.Context, tx Queryer, original Spot, result Result) (Change, error) {
	if err := lockMessage(ctx, tx, original.MessageID); err != nil {
		return Change{}, err
	}

	current, err := ByID(ctx, tx, original.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return Change{Stale: true}, nil
	}
	if err != nil {
		return Change{}, err
	}
	recheck := result.Unresolved()
	if current.MessageID != original.MessageID || current.EnrichmentVersion != original.EnrichmentVersion ||
		(current.EnrichmentState == Enriched && !recheck) {
		return Change{Stale: true}, nil
	}

	if err := setResult(&current, result, false); err != nil {
		return Change{}, err
	}
	applied, err := evaluateModerations(ctx, tx, current)
	if err != nil {
		return Change{}, err
	}
	if applied {
		return deleteSpot(ctx, tx, current, original.EnrichmentVersion, ReasonAuthorizedModeration)
	}

	reason, err := rejectionReason(ctx, tx, current, result)
	if err != nil {
		return Change{}, err
	}
	if reason != "" {
		return deleteSpot(ctx, tx, current, original.EnrichmentVersion, reason)
	}
	if recheck {
		return Change{}, nil
	}

	updated, err := tx.ExecContext(ctx, `UPDATE spots SET
		description=$1, website=$2, poster_key_id=$3, owner_fingerprint=$4, external_identifiers=$5,
		nzb_segments=$6, image_segments=$7, is_verified=$8, enrichment_state=$9,
		enrichment_version=$10, enrichment_attempts=$11, enrich_after=$12, enriched_at=$13
		WHERE id=$14 AND enrichment_version=$15`, current.Description, current.Website, current.PosterKeyID,
		current.OwnerFingerprint, jsonStrings(current.ExternalIdentifiers), jsonStrings(current.NZBSegments),
		jsonStrings(current.ImageSegments), current.Verified, current.EnrichmentState, current.EnrichmentVersion,
		current.EnrichmentAttempts, current.EnrichAfter, current.EnrichedAt, original.ID, original.EnrichmentVersion)
	if err != nil {
		return Change{}, err
	}
	n, err := updated.RowsAffected()
	if err != nil || n == 0 {
		return Change{Stale: n == 0}, err
	}
	return Change{Enriched: current.EnrichmentState == Enriched, PublicID: current.PublicID}, nil
}

// RefreshOverview only changes an unfinished row whose source version still matches.
func RefreshOverview(ctx context.Context, tx Queryer, original, fresh Spot) (Spot, error) {
	if original.MessageID != fresh.MessageID {
		return Spot{}, errors.New("catalog source refresh changed the message ID")
	}
	if err := lockMessage(ctx, tx, original.MessageID); err != nil {
		return Spot{}, err
	}
	current, err := ByID(ctx, tx, original.ID)
	if err != nil {
		return Spot{}, err
	}
	if current.MessageID != original.MessageID || current.EnrichmentVersion != original.EnrichmentVersion || current.EnrichmentState == Enriched {
		return Spot{}, sql.ErrNoRows
	}
	if current.SourceMatches(fresh) {
		return current, nil
	}

	fresh = cleanOverview(fresh)
	identifiers := spotnet.ExtractIdentifiers(fresh.Title, fresh.Tag, current.Description, current.Website)
	return scanSpot(tx.QueryRowContext(ctx, `UPDATE spots SET
		spot_posted_at=$1, title=$2, poster=$3, tag=$4, size=$5, category_code=$6, subcategories=$7,
		external_identifiers=$8, owner_fingerprint=$11, enrichment_version=enrichment_version+1
		WHERE id=$9 AND enrichment_version=$10 RETURNING `+spotColumns, fresh.PostedAt, fresh.Title, fresh.Poster,
		fresh.Tag, fresh.Size, fresh.CategoryCode, jsonStrings(fresh.Subcategories), jsonStrings(identifiers),
		original.ID, original.EnrichmentVersion, fresh.OwnerFingerprint))
}

func setResult(spot *Spot, result Result, inserting bool) error {
	if inserting {
		spot.Description = ""
		spot.Website = ""
		spot.PosterKeyID = ""
		spot.NZBSegments = nil
		spot.ImageSegments = nil
		spot.Verified = false
		spot.EnrichmentState = Pending
		spot.EnrichmentVersion = 0
		spot.EnrichmentAttempts = 0
		spot.EnrichAfter = nil
		spot.EnrichedAt = nil
	}

	at := result.At
	if at.IsZero() {
		at = time.Now()
	}
	at = at.UTC().Truncate(time.Microsecond)

	switch {
	case result.Reason != "":
		return nil
	case result.State == Enriched:
		details := result.Details
		spot.Description = cleanText(details.Description)
		spot.Website = cleanText(details.Website)
		spot.PosterKeyID = strings.TrimSpace(cleanText(details.PosterKeyID))
		if details.Verified {
			spot.OwnerFingerprint = cleanText(details.OwnerFingerprint)
		}
		spot.NZBSegments = spotnet.UsableSegments(details.NZBSegments)
		spot.ImageSegments = spotnet.UsableSegments(details.ImageSegments)
		spot.Verified = details.Verified
		spot.EnrichmentState = Enriched
		spot.EnrichmentVersion++
		spot.EnrichmentAttempts = 0
		spot.EnrichAfter = nil
		spot.EnrichedAt = &at
	case result.State == Retryable:
		spot.EnrichmentState = Retryable
		spot.EnrichmentVersion++
		spot.EnrichmentAttempts = min(MaxAttempts, spot.EnrichmentAttempts+1)
		spot.EnrichAfter = nil
		if spot.EnrichmentAttempts == MaxAttempts {
			spot.EnrichmentState = Failed
		} else {
			next := at.Add((5 * time.Minute) << (spot.EnrichmentAttempts - 1))
			spot.EnrichAfter = &next
		}
	case result.State == Pending || (inserting && result.State == ""):
	default:
		return errors.New("invalid catalog enrichment result")
	}
	spot.ExternalIdentifiers = spotnet.ExtractIdentifiers(spot.Title, spot.Tag, spot.Description, spot.Website)
	return nil
}

func rejectionReason(ctx context.Context, tx Queryer, spot Spot, result Result) (Reason, error) {
	switch result.Reason {
	case ReasonMissingArticle, ReasonMissingXML, ReasonMalformedXML, ReasonUnusableNZB, ReasonOversizedMetadata:
		return result.Reason, nil
	case "":
	default:
		return "", errors.New("unknown catalog rejection reason")
	}
	if result.State == Enriched && len(spot.NZBSegments) == 0 {
		return ReasonUnusableNZB, nil
	}
	banned, err := isBanned(ctx, tx, spot)
	if banned {
		return ReasonBannedPoster, err
	}
	return "", err
}

func permanentlyRemoved(ctx context.Context, tx Queryer, messageID string) (bool, error) {
	var removed bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM spot_invalidations
		WHERE message_id = $1 AND invalidate_permanently) OR EXISTS (SELECT 1 FROM spot_moderations
		WHERE target_message_id = $1 AND disposition = 'applied')`, messageID).Scan(&removed)
	return removed, err
}

func recordInvalidation(ctx context.Context, tx Queryer, messageID string, reason Reason) (bool, error) {
	result, err := tx.ExecContext(ctx, `INSERT INTO spot_invalidations (message_id, reason, invalidate_permanently)
		VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, messageID, reason, reason != ReasonBannedPoster)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func deleteSpot(ctx context.Context, tx Queryer, spot Spot, version int64, reason Reason) (Change, error) {
	var publicID string
	err := tx.QueryRowContext(ctx, `DELETE FROM spots WHERE id=$1 AND message_id=$2 AND enrichment_version=$3
		RETURNING public_id::text`, spot.ID, spot.MessageID, version).Scan(&publicID)
	if errors.Is(err, sql.ErrNoRows) {
		if reason == ReasonAuthorizedModeration {
			return Change{}, errors.New("catalog version changed while applying moderation")
		}
		return Change{Stale: true}, nil
	}
	if err != nil {
		return Change{}, err
	}
	if reason != ReasonAuthorizedModeration {
		if _, err := recordInvalidation(ctx, tx, spot.MessageID, reason); err != nil {
			return Change{}, err
		}
	}
	return Change{Deleted: true, Reason: reason, PublicID: publicID}, nil
}

func cleanOverview(spot Spot) Spot {
	spot.PostedAt = spot.PostedAt.UTC().Truncate(time.Microsecond)
	spot.Poster = cleanText(spot.Poster)
	spot.Title = cleanText(spot.Title)
	spot.Tag = cleanText(spot.Tag)
	spot.Size = max(0, spot.Size)
	spot.Subcategories = slices.Clone(spot.Subcategories)
	slices.Sort(spot.Subcategories)
	spot.Subcategories = slices.Compact(spot.Subcategories)
	return spot
}

func cleanText(value string) string {
	return strings.ToValidUTF8(strings.ReplaceAll(value, "\x00", ""), "\uFFFD")
}

func jsonStrings(list []string) string {
	if len(list) == 0 {
		return "[]"
	}
	encoded, _ := json.Marshal(list)
	return string(encoded)
}
