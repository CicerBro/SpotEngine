package search

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.laravel.com/db"
	"go.laravel.com/pagination"
)

type Criteria struct {
	Text              string
	AdditionalText    []string
	TextVariants      []string
	CategoryCode      string
	Subcategories     []string
	NewznabRoot       int
	NewznabCategories []int
	Identifiers       []string
	IdentifierGroups  [][]string
	Poster            string
	Tag               string
	Unread            *Unread
}

type Unread struct {
	UserID     int64
	After, Now time.Time
}

const reportCountSQL = `(SELECT count(*) FROM spot_report_refs WHERE target_message_id = spots.message_id) AS report_count`

const unreadSQL = `spot_posted_at > ? AND spot_posted_at <= ?
 AND NOT EXISTS (SELECT 1 FROM spot_reads WHERE user_id = ? AND spot_id = spots.id)`

type Item struct {
	ReportCount   int64
	IsUnread      bool
	PublicID      string
	Title         string
	Poster        string
	Tag           string
	PostedAt      time.Time
	Size          int64
	CategoryCode  string
	Subcategories []string
	Identifiers   []string
	HasNZB        bool
}

type DetailItem struct {
	Item
	Description     string
	Website         string
	PosterKeyID     string
	Verified        bool
	EnrichmentState string
}

type Page struct {
	Items []Item
	Total int64
}

func Cursor(ctx context.Context, criteria Criteria, unread Unread, page pagination.Page) (*pagination.CursorPaginator[Item], error) {
	query, err := filtered(ctx, criteria)
	if err != nil {
		return nil, err
	}
	query = listing(query).SelectRaw(reportCountSQL)
	if criteria.Unread != nil {
		query = query.SelectRaw("TRUE AS is_unread")
	} else {
		query = query.SelectRaw("("+unreadSQL+") AS is_unread", unread.After, unread.Now, unread.UserID)
	}
	result, err := ordered(query).CursorPaginate[listingRow](ctx, page)
	if err != nil {
		return nil, fmt.Errorf("list spots: %w", err)
	}

	return result.Map(listingRow.item), nil
}

// Offset raises work_mem because PostgreSQL otherwise parses every matching
// title again when a common word has more matches than fit in memory.
func Offset(ctx context.Context, criteria Criteria, offset, limit int) (Page, error) {
	return db.TransactionValue(ctx, func(ctx context.Context) (Page, error) {
		if _, err := db.Exec(ctx, "SET LOCAL work_mem = '64MB'"); err != nil {
			return Page{}, fmt.Errorf("set search memory: %w", err)
		}
		return offsetPage(ctx, criteria, offset, limit)
	})
}

func offsetPage(ctx context.Context, criteria Criteria, offset, limit int) (Page, error) {
	query, err := filtered(ctx, criteria)
	if err != nil {
		return Page{}, err
	}
	total, err := query.Count(ctx)
	if err != nil {
		return Page{}, fmt.Errorf("count spots: %w", err)
	}

	page := Page{Total: int64(total), Items: []Item{}}
	offset = max(offset, 0)
	if limit <= 0 || offset >= total {
		return page, nil
	}

	rows, err := ordered(listing(query).Select("external_identifiers")).
		Offset(offset).Limit(min(limit, 100)).Get[listingRow](ctx)
	if err != nil {
		return Page{}, fmt.Errorf("search spots: %w", err)
	}
	for _, row := range rows {
		page.Items = append(page.Items, row.item())
	}

	return page, nil
}

// Count stops at the limit.
func Count(ctx context.Context, criteria Criteria, limit int) (int64, error) {
	query, err := filtered(ctx, criteria)
	if err != nil {
		return 0, err
	}
	count, err := db.TableSub(query.Select("id").Limit(limit), "matches").Count(ctx)
	if err != nil {
		return 0, fmt.Errorf("count spots: %w", err)
	}

	return int64(count), nil
}

func Detail(ctx context.Context, publicID string) (DetailItem, error) {
	id, err := uuid.Parse(publicID)
	if err != nil || id.Version() != 7 || id.String() != publicID {
		return DetailItem{}, sql.ErrNoRows
	}

	row, err := listing(visible()).SelectRaw(reportCountSQL).Select(
		"external_identifiers", "description", "website", "poster_key_id", "is_verified", "enrichment_state",
	).WhereEq("public_id", publicID).First[detailRow](ctx)
	if err != nil {
		return DetailItem{}, fmt.Errorf("find spot: %w", err)
	}

	return DetailItem{
		Item: row.item(), Description: row.Description, Website: row.Website,
		PosterKeyID: row.PosterKeyID, Verified: row.Verified, EnrichmentState: row.EnrichmentState,
	}, nil
}

type listingRow struct {
	ReportCount   int64 `db:"report_count"`
	IsUnread      bool  `db:"is_unread"`
	ID            int64
	PublicID      string `db:"public_id"`
	Title         string
	Poster        string
	Tag           string
	PostedAt      time.Time `db:"spot_posted_at"`
	Size          int64
	CategoryCode  string
	Subcategories db.JSON[[]string]
	Identifiers   db.JSON[[]string] `db:"external_identifiers"`
	HasNZB        bool              `db:"has_nzb"`
}

func (row listingRow) item() Item {
	return Item{
		ReportCount: row.ReportCount, IsUnread: row.IsUnread, PublicID: row.PublicID, Title: row.Title, Poster: row.Poster, Tag: row.Tag,
		PostedAt: row.PostedAt, Size: row.Size, CategoryCode: row.CategoryCode,
		Subcategories: row.Subcategories.V, Identifiers: row.Identifiers.V, HasNZB: row.HasNZB,
	}
}

type detailRow struct {
	listingRow
	Description     string
	Website         string
	PosterKeyID     string `db:"poster_key_id"`
	Verified        bool   `db:"is_verified"`
	EnrichmentState string
}

func visible() *db.Query {
	return db.Table("spots")
}

func listing(query *db.Query) *db.Query {
	return query.Select("id", "public_id", "title", "poster", "tag", "spot_posted_at", "size", "category_code", "subcategories").
		SelectRaw("(enrichment_state <> 'enriched' OR nzb_segments <> '[]'::jsonb) AS has_nzb")
}

func ordered(query *db.Query) *db.Query {
	return query.OrderByDesc("spot_posted_at").OrderByDesc("id")
}
