package categories

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
)

//go:generate go run ./internal/generate

const (
	Image        = "01"
	Audio        = "02"
	Games        = "03"
	Applications = "04"
)

type Category struct {
	Code       string `json:"code"`
	ParentCode string `json:"parentCode"`
	Name       string `json:"name"`
	Slug       string `json:"slug"`
	Type       string `json:"type"`
	Label      string `json:"label"`
	SortOrder  int    `json:"sortOrder"`
}

type Root struct {
	Category Category `json:"category"`
	Facets   []Facet  `json:"facets"`
}

type Facet struct {
	Group   string     `json:"group"`
	Type    string     `json:"type"`
	Name    string     `json:"name"`
	Choices []Category `json:"choices"`
}

var catalogByCode = func() map[string]Category {
	byCode := make(map[string]Category, len(catalog))
	for _, category := range catalog {
		byCode[category.Code] = category
	}
	return byCode
}()

var (
	facetCode        = regexp.MustCompile(`^([0-9]{2}[a-z])[0-9]+$`)
	canonicalSubcode = regexp.MustCompile(`^0[1-4][a-dz][0-9]{2}$`)
	displaySubcode   = regexp.MustCompile(`^([0-9]{2})?([a-z])([0-9]{1,2})$`)
)

func All() []Category {
	return slices.Clone(catalog)
}

func Lookup(code string) (Category, bool) {
	category, found := catalogByCode[code]
	return category, found
}

// SubcategoryRoot recognizes canonical filter codes even when the catalog has no label for them.
func SubcategoryRoot(code string) (string, bool) {
	if !canonicalSubcode.MatchString(code) {
		return "", false
	}
	return code[:2], true
}

func Tree() []Root {
	facetTypes := []struct{ kind, name string }{
		{"type", "Type"},
		{"format", "Format"},
		{"platform", "Platform"},
		{"source", "Source"},
		{"language", "Language"},
		{"bitrate", "Bitrate"},
		{"genre", "Genre"},
	}
	choicesByRoot := make(map[string]map[string][]Category)
	for _, category := range catalog {
		if category.ParentCode == "" || category.Name == "-" {
			continue
		}
		choicesByType := choicesByRoot[category.ParentCode]
		if choicesByType == nil {
			choicesByType = make(map[string][]Category)
			choicesByRoot[category.ParentCode] = choicesByType
		}
		choicesByType[category.Type] = append(choicesByType[category.Type], category)
	}

	var roots []Root
	for _, category := range catalog {
		if category.ParentCode != "" {
			continue
		}
		root := Root{Category: category}
		for _, facetType := range facetTypes {
			choices := choicesByRoot[category.Code][facetType.kind]
			if len(choices) == 0 {
				continue
			}
			slices.SortFunc(choices, func(left, right Category) int {
				return cmp.Or(cmp.Compare(left.SortOrder, right.SortOrder), cmp.Compare(left.Name, right.Name))
			})
			root.Facets = append(root.Facets, Facet{
				Group: choices[0].Code[:3], Type: facetType.kind, Name: facetType.name, Choices: choices,
			})
		}
		roots = append(roots, root)
	}
	slices.SortFunc(roots, func(left, right Root) int {
		return cmp.Compare(left.Category.SortOrder, right.Category.SortOrder)
	})
	return roots
}

func GroupFacets(codes []string) [][]string {
	byGroup := make(map[string][]string)
	for _, code := range codes {
		group := "other"
		if match := facetCode.FindStringSubmatch(code); match != nil {
			group = match[1]
		}
		byGroup[group] = append(byGroup[group], code)
	}

	keys := make([]string, 0, len(byGroup))
	for group := range byGroup {
		keys = append(keys, group)
	}
	slices.Sort(keys)

	groups := make([][]string, 0, len(keys))
	for _, group := range keys {
		values := byGroup[group]
		slices.Sort(values)
		groups = append(groups, slices.Compact(values))
	}
	return groups
}

func Resolve(root, code string) (Category, bool) {
	root = strings.TrimSpace(root)
	if len(root) == 1 {
		root = "0" + root
	}
	match := displaySubcode.FindStringSubmatch(strings.ToLower(strings.TrimSpace(code)))
	if match == nil || (match[1] != "" && match[1] != root) {
		return Category{}, false
	}

	number := match[3]
	if len(number) == 1 {
		number = "0" + number
	}
	return Lookup(root + match[2] + number)
}

func Badge(root string, codes []string) (Category, bool) {
	preferred := []string{"format", "type", "platform"}
	if root == Games || root == Applications {
		preferred = []string{"platform", "format", "type"}
	}
	for _, kind := range preferred {
		for _, code := range codes {
			category, ok := Resolve(root, code)
			if ok && category.Type == kind && category.Name != "-" {
				return category, true
			}
		}
	}
	return Category{}, false
}

func Genres(root string, codes []string) []Category {
	genres := make([]Category, 0)
	seen := make(map[string]bool)
	for _, code := range codes {
		category, ok := Resolve(root, code)
		if ok && category.Type == "genre" && category.Name != "-" && !seen[category.Code] {
			genres = append(genres, category)
			seen[category.Code] = true
		}
	}
	return genres
}
