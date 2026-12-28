package search

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"go.laravel.com/db"
)

type mediaRow struct {
	Title   string
	Year    *int
	IMDb    *string `db:"imdb_id"`
	TMDB    *int64  `db:"tmdb_id"`
	TVDB    *int64  `db:"tvdb_id"`
	TVMaze  *int64  `db:"tvmaze_id"`
	Aliases db.JSON[[]string]
}

func matchIdentifiers(ctx context.Context, query *db.Query, root int, groups [][]string) (*db.Query, error) {
	if len(groups) == 0 {
		return query, nil
	}
	for _, group := range groups {
		if len(group) == 0 {
			return query.WhereRaw("FALSE"), nil
		}
	}

	rows, err := lookupMedia(ctx, root, groups)
	if err != nil {
		return nil, fmt.Errorf("resolve media identifiers: %w", err)
	}

	ids, titles := mediaMatches(root, rows)
	if len(ids) == 0 {
		// With no reliable mapping each requested provider must match the post itself.
		for _, group := range groups {
			query = query.WhereRaw("external_identifiers ??| ARRAY[?]::text[]", db.In(group))
		}
		return query, nil
	}

	providers := slices.Sorted(maps.Keys(ids))
	identifiers := slices.Sorted(maps.Values(ids))
	query = query.WhereGroup(func(q *db.Query) *db.Query {
		q = q.WhereRaw("external_identifiers ??| ARRAY[?]::text[]", db.In(identifiers))
		if len(titles) > 0 {
			q = q.OrWhereRaw(titleVector+" @@ to_tsquery('simple', ?)", strings.Join(titles, " | "))
		}
		return q
	})
	// A matching title or another provider must not override a contradictory ID.
	return query.WhereRaw(`NOT EXISTS (
		SELECT FROM jsonb_array_elements_text(external_identifiers) AS entry(value)
		WHERE split_part(value, ':', 1) IN (?) AND value NOT IN (?)
	)`, db.In(providers), db.In(identifiers)), nil
}

func lookupMedia(ctx context.Context, root int, groups [][]string) ([]mediaRow, error) {
	var query *db.Query
	switch root {
	case 2000:
		query = db.Table("movies").Select("title", "year", "imdb_id", "tmdb_id")
	case 5000:
		query = db.Table("tv_shows").Select("title", "imdb_id", "tmdb_id", "tvdb_id", "tvmaze_id").
			SelectRaw(`(SELECT coalesce(jsonb_agg(a.title), '[]'::jsonb)
				FROM tv_show_aliases a WHERE a.tv_show_id = tv_shows.id) AS aliases`)
	default:
		return nil, nil
	}

	// Each group is one parameter. TMDB has both a typed and a generic spot key.
	for _, group := range groups {
		provider, value, _ := strings.Cut(group[0], ":")
		switch provider {
		case "imdb":
			query = query.WhereEq("imdb_id", value)
		case "tmdb_movie", "tmdb_tv", "tmdb":
			query = query.WhereEq("tmdb_id", value)
		case "tvdb", "tvmaze":
			if root != 5000 {
				return nil, nil
			}
			query = query.WhereEq(provider+"_id", value)
		default:
			return nil, nil
		}
	}
	return query.Get[mediaRow](ctx)
}

func mediaMatches(root int, rows []mediaRow) (map[string]string, []string) {
	ids := make(map[string]string)
	var titles []string
	for _, row := range rows {
		// Duplicate source records can supply complementary IDs and aliases.
		for provider, value := range row.identifiers(root) {
			if existing, ok := ids[provider]; ok && existing != value {
				return nil, nil
			}
			ids[provider] = value
		}
		if root == 2000 && row.Year == nil {
			continue
		}
		for _, title := range append([]string{row.Title}, row.Aliases.V...) {
			words := joinWords(stripWildcards.Replace(title), " <-> ")
			if words == "" || (title != row.Title && shortAlias(title)) {
				continue
			}
			if root == 2000 {
				words += " & " + strconv.Itoa(*row.Year)
			}
			titles = append(titles, "("+words+")")
		}
	}
	slices.Sort(titles)
	return ids, slices.Compact(titles)
}

func (row mediaRow) identifiers(root int) map[string]string {
	ids := make(map[string]string)
	if row.IMDb != nil {
		ids["imdb"] = "imdb:" + *row.IMDb
	}
	if row.TMDB != nil {
		provider := "tmdb_movie"
		if root == 5000 {
			provider = "tmdb_tv"
		}
		value := strconv.FormatInt(*row.TMDB, 10)
		ids[provider] = provider + ":" + value
		ids["tmdb"] = "tmdb:" + value
	}
	if row.TVDB != nil {
		ids["tvdb"] = "tvdb:" + strconv.FormatInt(*row.TVDB, 10)
	}
	if row.TVMaze != nil {
		ids["tvmaze"] = "tvmaze:" + strconv.FormatInt(*row.TVMaze, 10)
	}
	return ids
}

func shortAlias(title string) bool {
	letters := 0
	for _, r := range title {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			letters++
		}
	}
	return letters < 3
}
