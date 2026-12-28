package search

import (
	"strings"

	"go.laravel.com/db"

	"app/categories"
)

func filtered(criteria Criteria) *db.Query {
	query := visible()
	if criteria.CategoryCode != "" {
		query = query.WhereEq("category_code", criteria.CategoryCode)
	}
	if criteria.Poster != "" {
		query = query.WhereEq("poster", searchText(criteria.Poster))
	}
	if criteria.Tag != "" {
		query = query.WhereEq("tag", searchText(criteria.Tag))
	}
	if unread := criteria.Unread; unread != nil {
		query = query.WhereLe("spot_posted_at", unread.Now)
		if unread.After != nil {
			query = query.WhereGt("spot_posted_at", *unread.After)
		}
	}
	query = matchFacets(query, categories.GroupFacets(criteria.Subcategories))
	if criteria.NewznabRoot != 0 {
		query = matchNewznab(query, []int{criteria.NewznabRoot})
	}
	if len(criteria.NewznabCategories) > 0 {
		query = matchNewznab(query, criteria.NewznabCategories)
	}
	if len(criteria.Identifiers) > 0 {
		query = query.WhereRaw("external_identifiers @> ?::jsonb", db.NewJSON(criteria.Identifiers))
	}
	for _, identifiers := range criteria.IdentifierGroups {
		if len(identifiers) == 0 {
			return query.WhereRaw("FALSE")
		}
		query = query.WhereRaw("external_identifiers ??| ARRAY[?]::text[]", db.In(identifiers))
	}
	for _, text := range append([]string{criteria.Text}, criteria.AdditionalText...) {
		if term := searchText(text); term != "" {
			query = matchTitle(query, term)
		}
	}
	if len(criteria.TextVariants) > 0 {
		query = query.WhereGroup(func(group *db.Query) *db.Query {
			for _, term := range criteria.TextVariants {
				group = group.OrWhereGroup(func(variant *db.Query) *db.Query {
					return matchTitle(variant, `"`+term+`"`)
				})
			}
			return group
		})
	}

	return query
}

func matchFacets(query *db.Query, groups [][]string) *db.Query {
	var required []string
	for _, group := range groups {
		switch len(group) {
		case 0:
			return query.WhereRaw("FALSE")
		case 1:
			required = append(required, group[0])
		default:
			query = query.WhereRaw("subcategories ??| ARRAY[?]::text[]", db.In(group))
		}
	}
	if len(required) > 0 {
		query = query.WhereRaw("subcategories @> ?::jsonb", db.NewJSON(required))
	}

	return query
}

func matchNewznab(query *db.Query, ids []int) *db.Query {
	filters := categories.NewznabFilters(ids)
	if len(filters) == 0 {
		return query.WhereRaw("FALSE")
	}

	return query.WhereGroup(func(group *db.Query) *db.Query {
		for _, filter := range filters {
			if filter.Root == "" && len(filter.All) == 0 && len(filter.None) == 0 {
				return group.OrWhereRaw("TRUE")
			}
			group = group.OrWhereGroup(func(branch *db.Query) *db.Query {
				if filter.Root != "" {
					branch = branch.WhereEq("category_code", filter.Root)
				}
				branch = matchFacets(branch, filter.All)
				if len(filter.None) > 0 {
					branch = branch.WhereRaw("NOT (subcategories ??| ARRAY[?]::text[])", db.In(filter.None))
				}
				return branch
			})
		}
		return group
	})
}

func matchTitle(query *db.Query, term string) *db.Query {
	words := textQuery(term)
	if words == "" {
		return query.WhereRaw("FALSE")
	}

	return query.WhereRaw(titleVector+" @@ to_tsquery('simple', ?)", words)
}

func searchText(text string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(text, " "), "\x00", " "))
}
