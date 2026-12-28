package categories

import (
	"reflect"
	"slices"
	"testing"
)

func TestCatalogLabelsAndDisplayFallback(t *testing.T) {
	tests := []struct {
		root, input, code, name, label string
	}{
		{Image, "01a9", "01a09", "x264", "x264"},
		{Image, " A2 ", "01a02", "MPG", "MPEG"},
		{Audio, "02a08", "02a08", "FLAC", "FLAC"},
		{Games, "a12", "03a12", "PlayStation 3", "PS3"},
		{Applications, "04a04", "04a04", "Windows Phone", "Win Ph"},
	}
	for _, test := range tests {
		category, found := Resolve(test.root, test.input)
		if !found || category.Code != test.code || category.Name != test.name || category.Label != test.label {
			t.Errorf("Resolve(%q, %q) = %+v, %v", test.root, test.input, category, found)
		}
	}
	if _, found := Resolve(Image, "03a12"); found {
		t.Error("Resolve accepted a category belonging to a different root")
	}
	if _, found := Resolve(Image, "a99"); found {
		t.Error("Resolve accepted an unknown category")
	}

	badge, found := Badge(Image, []string{"01z01", "01a09"})
	if !found || badge.Code != "01a09" {
		t.Errorf("Image badge = %+v, %v; want format", badge, found)
	}
	badge, found = Badge(Games, []string{"03b00", "03a00"})
	if !found || badge.Code != "03a00" || badge.Label != "Win" {
		t.Errorf("Games badge = %+v, %v; want abbreviated platform", badge, found)
	}

	genres := Genres(Image, []string{"01d01", "d1", "01d00", "01d27", "01a09"})
	if len(genres) != 2 || genres[0].Name != "Adventure" || genres[1].Name != "Action" {
		t.Errorf("Genres = %+v; want Adventure and Action in spot order", genres)
	}
}

func TestCatalogTreeOmitsReservedChoices(t *testing.T) {
	tree := Tree()
	var roots []string
	var imageGroups []string
	for _, root := range tree {
		roots = append(roots, root.Category.Code)
		for _, facet := range root.Facets {
			if root.Category.Code == Image {
				imageGroups = append(imageGroups, facet.Group)
			}
			for _, choice := range facet.Choices {
				if choice.Name == "-" || choice.Type != facet.Type || choice.Code[:3] != facet.Group {
					t.Errorf("invalid choice %+v inside facet %+v", choice, facet)
				}
			}
		}
	}
	if expected := []string{Image, Audio, Games, Applications}; !slices.Equal(roots, expected) {
		t.Errorf("roots = %v; want %v", roots, expected)
	}
	if expected := []string{"01z", "01a", "01b", "01c", "01d"}; !slices.Equal(imageGroups, expected) {
		t.Errorf("image facets = %v; want %v", imageGroups, expected)
	}
	placeholder, found := Lookup("01b05")
	if !found || placeholder.Name != "-" {
		t.Errorf("placeholder = %+v, %v; want its reserved definition", placeholder, found)
	}
}

func TestGroupFacetsByRootAndLetter(t *testing.T) {
	codes := []string{"02a08", "01z01", "01a09", "01a04", "01a09", "02a00"}
	expected := [][]string{{"01a04", "01a09"}, {"01z01"}, {"02a00", "02a08"}}
	if groups := GroupFacets(codes); !reflect.DeepEqual(groups, expected) {
		t.Errorf("groups = %v; want %v", groups, expected)
	}
}

func TestCanonicalSubcategoryFiltersPermitUnlabeledCodes(t *testing.T) {
	if _, found := Lookup("01a99"); found {
		t.Fatal("expected 01a99 to be absent from the display catalog")
	}
	if root, ok := SubcategoryRoot("01a99"); !ok || root != Image {
		t.Errorf("SubcategoryRoot(01a99) = %q, %v; want Image", root, ok)
	}
	for _, invalid := range []string{"01a9", "a99", "01e99", "05a00", "01"} {
		if _, ok := SubcategoryRoot(invalid); ok {
			t.Errorf("SubcategoryRoot accepted %q", invalid)
		}
	}
}

func TestSpotwebStringCategoryCode(t *testing.T) {
	category, found := Lookup("03z00")
	if !found || category.ParentCode != Games || category.Name != "everything" || category.Type != "type" {
		t.Errorf("Spotweb games type = %+v, %v; want 03z00 everything", category, found)
	}
}

func TestNewznabUsesSameRulesForFilteringAndClassification(t *testing.T) {
	var advertised []int
	for _, parent := range NewznabCaps() {
		advertised = append(advertised, parent.ID)
		if len(NewznabFilters([]int{parent.ID})) == 0 {
			t.Errorf("advertised parent %d has no filters", parent.ID)
		}
		for _, child := range parent.Children {
			advertised = append(advertised, child.ID)
			if len(NewznabFilters([]int{child.ID})) == 0 {
				t.Errorf("advertised child %d has no filters", child.ID)
			}
		}
	}

	tests := []struct {
		name, root string
		codes      []string
		expected   []int
	}{
		{"HD movie", Image, []string{"01z00", "01a09"}, []int{2000, 2040}},
		{"Blu-ray movie", Image, []string{"01z00", "01a06"}, []int{2000, 2040, 2050}},
		{"HD series", Image, []string{"01z01", "01a09"}, []int{5000, 5040}},
		{"SD series", Image, []string{"01z01", "01a00"}, []int{5000, 5030}},
		{"TV without a format", Image, []string{"01z01"}, []int{5000, 5050}},
		{"foreign anime", Image, []string{"01z01", "01d29", "01c15"}, []int{5000, 5020, 5070}},
		{"English with other dubbed audio", Image, []string{"01z01", "01c10", "01c15"}, []int{5000, 5050}},
		{"book", Image, []string{"01z02", "01a05"}, []int{7000, 7020}},
		{"picture", Image, []string{"01z04", "01a12"}, []int{7000, 7010}},
		{"series subtype with a different root", Audio, []string{"02a08", "01z01"}, []int{3000, 3040}},
		{"console game", Games, []string{"03a10"}, []int{1000, 1010}},
		{"desktop game", Games, []string{"03a00"}, []int{4000, 4050}},
		{"mobile app", Applications, []string{"04a07"}, []int{4000, 4040}},
		{"adult DVD", Image, []string{"01z03", "01a03"}, []int{6000, 6010}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			classified := ClassifyNewznab(test.root, test.codes)
			if !slices.Equal(classified, test.expected) {
				t.Fatalf("classified as %v; want %v", classified, test.expected)
			}
			for _, id := range advertised {
				filters := NewznabFilters([]int{id})
				matches := slices.ContainsFunc(filters, func(filter NewznabFilter) bool {
					return filter.matches(test.root, test.codes)
				})
				if matches != slices.Contains(test.expected, id) {
					t.Errorf("category %d filter match = %v; classification = %v", id, matches, classified)
				}
			}
		})
	}
}

func TestNewznabCategorySelectionIsAnOR(t *testing.T) {
	byAny := NewznabFilters([]int{5040, 5030, 5040})
	if len(byAny) != 2 {
		t.Fatalf("TV/SD and TV/HD yielded %d filters; want 2", len(byAny))
	}

	for _, subcategories := range [][]string{{"01z01", "01a00"}, {"01z01", "01a09"}} {
		if !slices.ContainsFunc(byAny, func(filter NewznabFilter) bool {
			return filter.matches(Image, subcategories)
		}) {
			t.Errorf("combined filters failed to match %v", subcategories)
		}
	}
	if filters := NewznabFilters([]int{5030, 5000, 5040}); len(filters) != 1 {
		t.Errorf("TV parent and children yielded %d filters; want 1", len(filters))
	}
	if filters := NewznabFilters([]int{9990}); len(filters) != 0 {
		t.Errorf("unknown categories yielded %d filters", len(filters))
	}
}
