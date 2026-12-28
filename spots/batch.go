package spots

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// The caller holds LockMessages for the whole batch. Leave policy matches to
// Store or Apply so moderation decisions, allowlists and invalidations use the
// same rules as individual writes.
const ordinarySpot = `
	NOT EXISTS (SELECT 1 FROM spot_moderations WHERE target_message_id = src.message_id AND disposition IN ('pending', 'applied'))
	AND NOT EXISTS (SELECT 1 FROM spot_invalidations WHERE message_id = src.message_id AND invalidate_permanently)
	AND NOT EXISTS (SELECT 1 FROM spot_bans WHERE kind = 'blacklist' AND type = 'poster' AND value = src.poster_match)
	AND NOT EXISTS (SELECT 1 FROM spot_bans WHERE kind = 'blacklist' AND type = 'tag' AND value = src.tag_match)
	AND NOT EXISTS (SELECT 1 FROM spot_bans WHERE kind = 'blacklist' AND type = 'poster_key_id' AND value = src.poster_key_id)`

type overviewRow struct {
	MessageID     string    `json:"message_id"`
	PostedAt      time.Time `json:"posted"`
	Title         string    `json:"title"`
	Poster        string    `json:"poster"`
	Tag           string    `json:"tag"`
	Size          int64     `json:"size"`
	Category      string    `json:"category"`
	Subcategories []string  `json:"subcategories"`
	Identifiers   []string  `json:"identifiers"`
	PosterMatch   string    `json:"poster_match"`
	Fingerprint   string    `json:"fingerprint"`
	TagMatch      string    `json:"tag_match"`
}

// InsertLockedOverviews returns only IDs actually inserted by this statement.
func InsertLockedOverviews(ctx context.Context, tx Queryer, sources []Spot) (map[string]bool, error) {
	rows := make([]overviewRow, len(sources))
	for i, source := range sources {
		spot := cleanOverview(source)
		if err := setResult(&spot, Result{State: Pending}, true); err != nil {
			return nil, err
		}
		rows[i] = overviewRow{
			MessageID: spot.MessageID, PostedAt: spot.PostedAt, Title: spot.Title, Fingerprint: spot.OwnerFingerprint,
			Poster: spot.Poster, Tag: spot.Tag, Size: spot.Size, Category: spot.CategoryCode,
			Subcategories: spot.Subcategories, Identifiers: spot.ExternalIdentifiers,
			PosterMatch: strings.ToLower(strings.TrimSpace(spot.Poster)), TagMatch: strings.ToLower(strings.TrimSpace(spot.Tag)),
		}
	}
	return batchChanges(ctx, tx, `INSERT INTO spots (
		message_id, spot_posted_at, title, poster, tag, size, category_code, subcategories, external_identifiers, owner_fingerprint
	)
	SELECT message_id, posted, title, poster, tag, size, category,
		coalesce(subcategories, '[]'::jsonb), coalesce(identifiers, '[]'::jsonb), fingerprint
	FROM ROWS FROM (jsonb_to_recordset($1::jsonb) AS (
		message_id text, posted timestamptz, title text, poster text, tag text, size bigint, category text,
		subcategories jsonb, identifiers jsonb, poster_match text, tag_match text, poster_key_id text, fingerprint text
	)) WITH ORDINALITY AS src
	WHERE `+ordinarySpot+`
	ORDER BY ordinality
	ON CONFLICT (message_id) DO NOTHING RETURNING message_id`, rows)
}

type enrichmentRow struct {
	ID          int64      `json:"id"`
	Version     int64      `json:"version"`
	MessageID   string     `json:"message_id"`
	PosterMatch string     `json:"poster_match"`
	TagMatch    string     `json:"tag_match"`
	PosterKeyID string     `json:"poster_key_id"`
	Description string     `json:"description"`
	Website     string     `json:"website"`
	Fingerprint string     `json:"fingerprint"`
	Identifiers []string   `json:"identifiers"`
	NZB         []string   `json:"nzb"`
	Images      []string   `json:"images"`
	Verified    bool       `json:"verified"`
	At          *time.Time `json:"at"`
}

// ApplyLockedEnrichments leaves stale versions, retries and rejections to the
// individual write path. A stale success may still supersede a concurrent timeout.
func ApplyLockedEnrichments(ctx context.Context, tx Queryer, originals []Spot, results []Result) (map[string]bool, error) {
	rows := make([]enrichmentRow, 0, len(originals))
	for i, spot := range originals {
		result := results[i]
		if result.State != Enriched || result.Reason != "" {
			continue
		}
		version := spot.EnrichmentVersion
		if err := setResult(&spot, result, false); err != nil {
			return nil, err
		}
		if len(spot.NZBSegments) == 0 {
			continue
		}
		rows = append(rows, enrichmentRow{
			ID: spot.ID, Version: version, MessageID: spot.MessageID, PosterKeyID: spot.PosterKeyID,
			PosterMatch: strings.ToLower(strings.TrimSpace(spot.Poster)), TagMatch: strings.ToLower(strings.TrimSpace(spot.Tag)),
			Description: spot.Description, Website: spot.Website, Fingerprint: spot.OwnerFingerprint,
			Identifiers: spot.ExternalIdentifiers, NZB: spot.NZBSegments, Images: spot.ImageSegments,
			Verified: spot.Verified, At: spot.EnrichedAt,
		})
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return batchChanges(ctx, tx, `UPDATE spots AS s SET
		description=src.description, website=src.website, poster_key_id=src.poster_key_id, owner_fingerprint=src.fingerprint,
		external_identifiers=coalesce(src.identifiers, '[]'::jsonb), nzb_segments=src.nzb, image_segments=coalesce(src.images, '[]'::jsonb),
		is_verified=src.verified, enrichment_state='enriched', enrichment_version=s.enrichment_version+1,
		enrichment_attempts=0, enrich_after=NULL, enriched_at=src.at
	FROM jsonb_to_recordset($1::jsonb) AS src(
		id bigint, version bigint, message_id text, poster_match text, tag_match text, poster_key_id text,
		description text, website text, fingerprint text, identifiers jsonb, nzb jsonb, images jsonb,
		verified boolean, at timestamptz
	)
	WHERE s.id=src.id AND s.message_id=src.message_id AND s.enrichment_version=src.version
	AND s.enrichment_state <> 'enriched' AND `+ordinarySpot+` RETURNING s.message_id`, rows)
}

func batchChanges(ctx context.Context, tx Queryer, statement string, values any) (map[string]bool, error) {
	data, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, statement, string(data))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	changed := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		changed[id] = true
	}
	return changed, rows.Err()
}
