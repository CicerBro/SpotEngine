package categories

import "slices"

type NewznabCategory struct {
	ID       int
	Name     string
	Children []NewznabCategory
}

// NewznabFilter matches a root, at least one code from each All group, and no codes from None.
type NewznabFilter struct {
	Root string
	All  [][]string
	None []string
}

type newznabDefinition struct {
	id      int
	parent  int
	name    string
	filters []NewznabFilter
}

func NewznabCaps() []NewznabCategory {
	categories := make([]NewznabCategory, 0)
	for _, definition := range newznabCatalog {
		if definition.parent == 0 {
			categories = append(categories, newznabCategory(definition))
		}
	}
	return categories
}

func LookupNewznab(id int) (NewznabCategory, bool) {
	for _, definition := range newznabCatalog {
		if definition.id == id {
			return newznabCategory(definition), true
		}
	}
	return NewznabCategory{}, false
}

func NewznabFilters(ids []int) []NewznabFilter {
	filters := make([]NewznabFilter, 0)
	for _, definition := range newznabCatalog {
		if !slices.Contains(ids, definition.id) || (definition.parent != 0 && slices.Contains(ids, definition.parent)) {
			continue
		}
		for _, filter := range definition.filters {
			cloned := NewznabFilter{Root: filter.Root, All: slices.Clone(filter.All), None: slices.Clone(filter.None)}
			for index := range cloned.All {
				cloned.All[index] = slices.Clone(cloned.All[index])
			}
			filters = append(filters, cloned)
		}
	}
	return filters
}

func ClassifyNewznab(root string, subcategories []string) []int {
	var ids []int
	for _, definition := range newznabCatalog {
		for _, filter := range definition.filters {
			if filter.matches(root, subcategories) {
				ids = append(ids, definition.id)
				break
			}
		}
	}
	return ids
}

func newznabCategory(definition newznabDefinition) NewznabCategory {
	category := NewznabCategory{ID: definition.id, Name: definition.name}
	if definition.parent != 0 {
		return category
	}
	for _, child := range newznabCatalog {
		if child.parent == definition.id {
			category.Children = append(category.Children, newznabCategory(child))
		}
	}
	return category
}

func (filter NewznabFilter) matches(root string, subcategories []string) bool {
	if filter.Root != root || containsAny(subcategories, filter.None) {
		return false
	}
	for _, group := range filter.All {
		if !containsAny(subcategories, group) {
			return false
		}
	}
	return true
}

func containsAny(codes, choices []string) bool {
	for _, choice := range choices {
		if slices.Contains(codes, choice) {
			return true
		}
	}
	return false
}
