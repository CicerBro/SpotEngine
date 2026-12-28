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
	if criteria.UnreadOnly && criteria.Watermark != nil {
		query = query.WhereGt("spot_posted_at", *criteria.Watermark)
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
	query = matchText(query, criteria.Field, criteria.Text)
	for _, term := range criteria.AdditionalText {
		query = matchText(query, criteria.Field, term)
	}
	if len(criteria.TextVariants) > 0 {
		query = query.WhereGroup(func(group *db.Query) *db.Query {
			for _, term := range criteria.TextVariants {
				if term = searchText(term); term == "" {
					continue
				}
				if len(strings.Fields(term)) > 1 && !strings.ContainsAny(term, "*%") {
					term = `"` + strings.ReplaceAll(term, `"`, " ") + `"`
				}
				group = group.OrWhereGroup(func(variant *db.Query) *db.Query {
					return matchText(variant, Title, term)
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

const (
	titleVector       = "to_tsvector('simple', title)"
	descriptionVector = "to_tsvector('english', description)"
	combinedVector    = "to_tsvector('english', title || ' ' || description)"
)

var stripWildcards = strings.NewReplacer("*", "", "%", "")

func matchText(query *db.Query, field Field, text string) *db.Query {
	term := searchText(text)
	if term == "" {
		return query
	}
	switch field {
	case Description:
		return query.WhereRaw(descriptionVector+" @@ websearch_to_tsquery('english', ?)", stripWildcards.Replace(term))
	case Both:
		if !strings.ContainsAny(term, "*%") {
			return query.WhereRaw(combinedVector+" @@ websearch_to_tsquery('english', ?)", term)
		}
		return query.WhereGroup(func(group *db.Query) *db.Query {
			return matchTitle(group, term).OrWhereRaw(
				descriptionVector+" @@ websearch_to_tsquery('english', ?)", stripWildcards.Replace(term),
			)
		})
	default:
		return matchTitle(query, term)
	}
}

func matchTitle(query *db.Query, term string) *db.Query {
	if !strings.ContainsAny(term, "*%") {
		return query.WhereRaw(titleVector+" @@ websearch_to_tsquery('simple', ?)", term)
	}
	prefix := wildcardQuery(term)
	if prefix == "" {
		return query.WhereRaw("FALSE")
	}

	return query.WhereRaw(titleVector+" @@ to_tsquery('simple', ?)", prefix)
}

func searchText(text string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(text, " "), "\x00", " "))
}

func wildcardQuery(term string) string {
	var query strings.Builder
	operator := " & "
	for _, word := range strings.Fields(strings.ReplaceAll(term, `"`, " ")) {
		if strings.EqualFold(word, "or") {
			operator = " | "
			continue
		}
		base, negative := strings.CutPrefix(word, "-")
		prefix := strings.HasSuffix(base, "*") || strings.HasSuffix(base, "%")
		clean := strings.Map(func(r rune) rune {
			if strings.ContainsRune("*%&|!:<>()'\\", r) {
				return -1
			}
			return r
		}, base)
		if clean == "" {
			operator = " & "
			continue
		}
		if query.Len() > 0 {
			query.WriteString(operator)
		}
		if negative {
			query.WriteByte('!')
		}
		query.WriteByte('\'')
		query.WriteString(clean)
		query.WriteByte('\'')
		if prefix {
			query.WriteString(":*")
		}
		operator = " & "
	}

	return query.String()
}
