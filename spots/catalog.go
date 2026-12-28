package spots

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.laravel.com/date"
	"go.laravel.com/db"
)

type Queryer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type State string

const (
	Pending   State = "pending"
	Enriched  State = "enriched"
	Retryable State = "retryable"
	Failed    State = "failed"
)

type Spot struct {
	ID                  int64
	PublicID            string
	MessageID           string
	PostedAt            time.Time
	Title               string
	Poster              string
	Tag                 string
	Size                int64
	CategoryCode        string
	Subcategories       []string
	Description         string
	Website             string
	PosterKeyID         string
	OwnerFingerprint    string // Verified XML signer or, as fallback, verified key 7 header signer.
	ExternalIdentifiers []string
	NZBSegments         []string
	ImageSegments       []string
	Verified            bool // Only a signed XML payload can confer allowlist privileges.
	EnrichmentState     State
	EnrichmentVersion   int64
	EnrichmentAttempts  int
	EnrichAfter         *time.Time
	EnrichedAt          *time.Time
}

func (s Spot) SourceMatches(other Spot) bool {
	s, other = cleanOverview(s), cleanOverview(other)
	return s.MessageID == other.MessageID && s.PostedAt.Equal(other.PostedAt) &&
		s.Title == other.Title && s.Poster == other.Poster && s.Tag == other.Tag &&
		s.Size == other.Size && s.CategoryCode == other.CategoryCode && slices.Equal(s.Subcategories, other.Subcategories)
}

const spotColumns = `id, public_id::text, message_id, spot_posted_at, title, poster, tag, size, category_code,
	subcategories, description, website, poster_key_id, owner_fingerprint, external_identifiers,
	nzb_segments, image_segments, is_verified, enrichment_state, enrichment_version, enrichment_attempts,
	enrich_after, enriched_at`

func GetByMessageID(ctx context.Context, q Queryer, messageID string) (Spot, error) {
	return scanSpot(q.QueryRowContext(ctx, `SELECT `+spotColumns+` FROM spots WHERE message_id = $1`, messageID))
}

func GetByMessageIDs(ctx context.Context, q Queryer, messageIDs []string) (map[string]Spot, error) {
	spots := make(map[string]Spot, len(messageIDs))
	if len(messageIDs) == 0 {
		return spots, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT `+spotColumns+` FROM spots WHERE message_id = ANY($1::text[])`, messageIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		spot, err := scanSpot(rows)
		if err != nil {
			return nil, err
		}
		spots[spot.MessageID] = spot
	}
	return spots, rows.Err()
}

func ByPublicID(ctx context.Context, q Queryer, publicID string) (Spot, error) {
	id, err := uuid.Parse(publicID)
	if err != nil || id.String() != publicID {
		return Spot{}, sql.ErrNoRows
	}
	return scanSpot(q.QueryRowContext(ctx, `SELECT `+spotColumns+` FROM spots WHERE public_id = $1`, publicID))
}

func ByID(ctx context.Context, q Queryer, id int64) (Spot, error) {
	return scanSpot(q.QueryRowContext(ctx, `SELECT `+spotColumns+` FROM spots WHERE id = $1`, id))
}

type Candidates struct {
	Now            time.Time
	PendingLimit   int
	RetryLimit     int
	FailedLimit    int
	ExcludeIDs     []int64
	ModerationOnly bool
}

// CountEligible keeps each state on its partial index. Only a moderation run
// has to look up the rows themselves.
func CountEligible(ctx context.Context, q Queryer, failed, moderationOnly bool, now time.Time) (ready, due int64, err error) {
	scope := ""
	if moderationOnly {
		scope = " AND message_id IN (SELECT target_message_id FROM spot_moderations WHERE disposition = 'pending')"
	}
	err = q.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM spots WHERE enrichment_state = 'pending'`+scope+`) +
		CASE WHEN $1 THEN (SELECT count(*) FROM spots WHERE enrichment_state = 'failed'`+scope+`) ELSE 0 END,
		(SELECT count(*) FROM spots WHERE enrichment_state = 'retryable' AND enrich_after <= $2`+scope+`)`,
		failed, now).Scan(&ready, &due)
	return ready, due, err
}

func NewestEnriched(ctx context.Context, q Queryer, limit int) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT message_id FROM spots WHERE enrichment_state = 'enriched'
		ORDER BY spot_posted_at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func EnrichmentCandidates(ctx context.Context, q Queryer, candidates Candidates) ([]Spot, error) {
	if candidates.Now.IsZero() {
		candidates.Now = time.Now()
	}
	if candidates.ExcludeIDs == nil {
		candidates.ExcludeIDs = []int64{}
	}

	// Keep the newest-first index scan bounded even when the catalog has millions of pending rows.
	rows, err := q.QueryContext(ctx, `WITH targets AS MATERIALIZED (
			SELECT id, enrichment_state, spot_posted_at, enrich_after FROM spots
			WHERE message_id IN (SELECT target_message_id FROM spot_moderations WHERE disposition='pending')
			AND enrichment_state <> 'enriched' AND id <> ALL($1::bigint[])
		), chosen AS (
			(SELECT id, 1 AS queue, spot_posted_at AS sort_time, true AS priority FROM targets
				WHERE enrichment_state='pending' ORDER BY spot_posted_at DESC, id DESC LIMIT $2)
			UNION ALL
			(SELECT id, 2, enrich_after, true FROM targets
				WHERE enrichment_state='retryable' AND enrich_after <= $3 ORDER BY enrich_after, id LIMIT $4)
			UNION ALL
			(SELECT id, 3, spot_posted_at, true FROM targets
				WHERE enrichment_state='failed' ORDER BY spot_posted_at, id LIMIT $5)
		), batches AS (
			SELECT * FROM chosen
			UNION ALL
			(SELECT id, 1, spot_posted_at, false FROM spots
				WHERE NOT $6 AND enrichment_state='pending' AND id <> ALL($1::bigint[])
				AND id NOT IN (SELECT id FROM targets)
				ORDER BY spot_posted_at DESC, id DESC LIMIT $2 - (SELECT count(*) FROM chosen WHERE queue=1))
			UNION ALL
			(SELECT id, 2, enrich_after, false FROM spots
				WHERE NOT $6 AND enrichment_state='retryable' AND enrich_after <= $3 AND id <> ALL($1::bigint[])
				AND id NOT IN (SELECT id FROM targets)
				ORDER BY enrich_after, id LIMIT $4 - (SELECT count(*) FROM chosen WHERE queue=2))
			UNION ALL
			(SELECT id, 3, spot_posted_at, false FROM spots
				WHERE NOT $6 AND enrichment_state='failed' AND id <> ALL($1::bigint[])
				AND id NOT IN (SELECT id FROM targets)
				ORDER BY spot_posted_at, id LIMIT $5 - (SELECT count(*) FROM chosen WHERE queue=3))
		)
		SELECT `+spotColumns+` FROM spots JOIN batches USING (id)
		ORDER BY priority DESC, queue, CASE WHEN queue = 1 THEN sort_time END DESC, sort_time,
			CASE WHEN queue = 1 THEN id END DESC, id`, candidates.ExcludeIDs, max(0, candidates.PendingLimit),
		candidates.Now, max(0, candidates.RetryLimit), max(0, candidates.FailedLimit), candidates.ModerationOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []Spot
	for rows.Next() {
		spot, err := scanSpot(rows)
		if err != nil {
			return nil, err
		}
		results = append(results, spot)
	}
	return results, rows.Err()
}

const ReadWindow = 30 * 24 * time.Hour

func MarkRead(ctx context.Context, userID int64, publicID string) error {
	now := date.Now(ctx)
	_, err := db.Exec(ctx, `INSERT INTO spot_reads (user_id, spot_id, spot_posted_at)
		SELECT users.id, spots.id, spots.spot_posted_at FROM users CROSS JOIN spots
		WHERE users.id = ? AND spots.public_id = ?
		AND spots.spot_posted_at > GREATEST(users.read_watermark, ?::timestamptz)
		AND spots.spot_posted_at <= ?
		ON CONFLICT DO NOTHING`, userID, publicID, now.Add(-ReadWindow), now)
	return err
}

func PruneReads(ctx context.Context) error {
	_, err := db.Exec(ctx, "DELETE FROM spot_reads WHERE spot_posted_at <= ?", date.Now(ctx).Add(-ReadWindow))
	return err
}

// MarkAllRead ignores posting dates in the future. They would also mark the
// spots that arrive in the meantime as read.
func MarkAllRead(ctx context.Context, userID int64) error {
	_, err := db.From(ctx).ExecContext(ctx, `UPDATE users
		SET read_watermark = GREATEST(read_watermark, (SELECT max(spot_posted_at) FROM spots WHERE spot_posted_at <= $2))
		WHERE id = $1`, userID, date.Now(ctx))
	return err
}

func scanSpot(row interface{ Scan(...any) error }) (Spot, error) {
	var spot Spot
	var subcategories, identifiers, nzbSegments, imageSegments []byte
	err := row.Scan(&spot.ID, &spot.PublicID, &spot.MessageID, &spot.PostedAt, &spot.Title, &spot.Poster, &spot.Tag,
		&spot.Size, &spot.CategoryCode, &subcategories, &spot.Description, &spot.Website, &spot.PosterKeyID,
		&spot.OwnerFingerprint, &identifiers, &nzbSegments, &imageSegments, &spot.Verified, &spot.EnrichmentState,
		&spot.EnrichmentVersion, &spot.EnrichmentAttempts, &spot.EnrichAfter, &spot.EnrichedAt)
	if err != nil {
		return Spot{}, err
	}

	for _, field := range []struct {
		data []byte
		list *[]string
	}{
		{subcategories, &spot.Subcategories}, {identifiers, &spot.ExternalIdentifiers},
		{nzbSegments, &spot.NZBSegments}, {imageSegments, &spot.ImageSegments},
	} {
		if err := json.Unmarshal(field.data, field.list); err != nil {
			return Spot{}, fmt.Errorf("decode catalog spot arrays: %w", err)
		}
	}
	return spot, nil
}
