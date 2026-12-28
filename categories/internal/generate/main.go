package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"io"
	"log"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	spotnetPath = "definitions/spotnet-v1.csv"
	newznabPath = "definitions/newznab-v1.json"
	outputPath  = "catalog_generated.go"
)

type category struct {
	Code, Parent, Name, Slug, Kind, Label string
	Order                                 int
}

type newznabCategory struct {
	ID      int
	Parent  int
	Name    string
	Filters []filter
}

type filter struct {
	Root string
	All  [][]string
	None []string
}

func main() {
	log.SetFlags(0)
	if err := writeCatalog(); err != nil {
		log.Fatal(err)
	}
}

func writeCatalog() error {
	spotnet, err := os.Open(spotnetPath)
	if err != nil {
		return err
	}
	defer spotnet.Close()

	newznab, err := os.Open(newznabPath)
	if err != nil {
		return err
	}
	defer newznab.Close()

	source, err := generate(spotnet, newznab)
	if err != nil {
		return err
	}
	return os.WriteFile(outputPath, source, 0o644)
}

func generate(spotnetInput, newznabInput io.Reader) ([]byte, error) {
	categories, err := readCategories(spotnetInput)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", spotnetPath, err)
	}

	newznab, err := readNewznab(newznabInput, categories)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", newznabPath, err)
	}

	var out bytes.Buffer
	fmt.Fprintf(&out, "// Code generated from %s and %s; DO NOT EDIT.\n\npackage categories\n\n", spotnetPath, newznabPath)
	fmt.Fprintln(&out, "var catalog = []Category{")
	for _, category := range categories {
		fmt.Fprintf(&out, "{Code: %q, ParentCode: %q, Name: %q, Slug: %q, Type: %q, Label: %q, SortOrder: %d},\n",
			category.Code, category.Parent, category.Name, category.Slug, category.Kind, category.Label, category.Order)
	}
	fmt.Fprintln(&out, "}")

	fmt.Fprintln(&out, "var newznabCatalog = []newznabDefinition{")
	for _, category := range newznab {
		fmt.Fprintf(&out, "{id: %d, parent: %d, name: %q, filters: []NewznabFilter{\n",
			category.ID, category.Parent, category.Name)
		for _, filter := range category.Filters {
			fmt.Fprintf(&out, "{Root: %q", filter.Root)
			if len(filter.All) > 0 {
				fmt.Fprint(&out, ", All: [][]string{")
				for _, group := range filter.All {
					fmt.Fprint(&out, "{")
					for _, code := range group {
						fmt.Fprintf(&out, "%q,", code)
					}
					fmt.Fprint(&out, "},")
				}
				fmt.Fprint(&out, "}")
			}
			if len(filter.None) > 0 {
				fmt.Fprintf(&out, ", None: %#v", filter.None)
			}
			fmt.Fprintln(&out, "},")
		}
		fmt.Fprintln(&out, "}},")
	}
	fmt.Fprintln(&out, "}")
	return format.Source(out.Bytes())
}

var (
	rootCode     = regexp.MustCompile(`^[0-9]{2}$`)
	childCode    = regexp.MustCompile(`^[0-9]{2}[a-z][0-9]{2}$`)
	categoryKind = []string{"type", "format", "platform", "source", "language", "bitrate", "genre"}
)

func readCategories(source io.Reader) ([]category, error) {
	reader := csv.NewReader(source)
	rows, err := reader.ReadAll()
	if err != nil {
		return nil, err
	}
	header := []string{"code", "parent", "name", "slug", "type", "sort_order", "short_label"}
	if len(rows) < 2 || !slices.Equal(rows[0], header) {
		return nil, errors.New("expected category rows with the version 1 header")
	}

	categories := make([]category, 0, len(rows)-1)
	byCode := make(map[string]category)
	typeByGroup := make(map[string]string)
	groupByType := make(map[string]string)
	for _, row := range rows[1:] {
		code, parent, name, slug, kind, label := row[0], row[1], row[2], row[3], row[4], row[6]
		order, err := strconv.Atoi(row[5])
		if err != nil || order < 1 || name == "" || slug == "" {
			return nil, fmt.Errorf("invalid name, slug or order for %q", code)
		}
		if _, exists := byCode[code]; exists {
			return nil, fmt.Errorf("duplicate category code %q", code)
		}
		if parent == "" {
			if !rootCode.MatchString(code) || kind != "" {
				return nil, fmt.Errorf("invalid root category %q", code)
			}
		} else {
			if !childCode.MatchString(code) || code[:2] != parent || !slices.Contains(categoryKind, kind) {
				return nil, fmt.Errorf("invalid subcategory %q", code)
			}
			group := code[:3]
			if previous := typeByGroup[group]; previous != "" && previous != kind {
				return nil, fmt.Errorf("facet %q has both %q and %q types", group, previous, kind)
			}
			key := parent + kind
			if previous := groupByType[key]; previous != "" && previous != group {
				return nil, fmt.Errorf("root %q has multiple %q facets", parent, kind)
			}
			typeByGroup[group] = kind
			groupByType[key] = group
		}
		if label == "" {
			label = name
		}
		entry := category{Code: code, Parent: parent, Name: name, Slug: slug, Kind: kind, Label: label, Order: order}
		categories = append(categories, entry)
		byCode[code] = entry
	}

	for _, category := range categories {
		if category.Parent != "" && byCode[category.Parent].Code == "" {
			return nil, fmt.Errorf("unknown parent %q for %q", category.Parent, category.Code)
		}
	}
	return categories, nil
}

func readNewznab(source io.Reader, categories []category) ([]newznabCategory, error) {
	decoder := json.NewDecoder(source)
	decoder.DisallowUnknownFields()
	var definitions []newznabCategory
	if err := decoder.Decode(&definitions); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("expected one array of categories")
	}
	if len(definitions) == 0 {
		return nil, errors.New("expected at least one Newznab category")
	}

	byCode := make(map[string]category, len(categories))
	for _, category := range categories {
		byCode[category.Code] = category
	}
	byID := make(map[int]newznabCategory, len(definitions))
	for _, definition := range definitions {
		id := definition.ID
		if id <= 0 || definition.Name == "" || len(definition.Filters) == 0 {
			return nil, fmt.Errorf("invalid Newznab category %d", id)
		}
		if _, exists := byID[id]; exists {
			return nil, fmt.Errorf("duplicate Newznab category %d", id)
		}
		for _, filter := range definition.Filters {
			if err := validateFilter(filter, byCode); err != nil {
				return nil, fmt.Errorf("Newznab category %d: %w", id, err)
			}
		}
		byID[id] = definition
	}

	for _, definition := range definitions {
		if definition.Parent == 0 {
			continue
		}
		parent, exists := byID[definition.Parent]
		if !exists || parent.Parent != 0 || parent.ID != (definition.ID/1000)*1000 {
			return nil, fmt.Errorf("invalid Newznab parent %d for %d", definition.Parent, definition.ID)
		}
		for _, childFilter := range definition.Filters {
			if !slices.ContainsFunc(parent.Filters, func(parentFilter filter) bool {
				return includesFilter(parentFilter, childFilter)
			}) {
				return nil, fmt.Errorf("Newznab category %d can match outside parent %d", definition.ID, definition.Parent)
			}
		}
	}
	slices.SortFunc(definitions, func(a, b newznabCategory) int { return a.ID - b.ID })
	return definitions, nil
}

func validateFilter(filter filter, categories map[string]category) error {
	root := categories[filter.Root]
	if root.Code == "" || root.Parent != "" {
		return fmt.Errorf("invalid Spotnet root %q", filter.Root)
	}
	for _, code := range filter.None {
		if categories[code].Parent != root.Code {
			return fmt.Errorf("invalid exclusion %q for root %q", code, root.Code)
		}
	}
	for _, group := range filter.All {
		if len(group) == 0 {
			return errors.New("empty required subcategory group")
		}
		possible := false
		for _, code := range group {
			if categories[code].Parent != root.Code {
				return fmt.Errorf("invalid subcategory %q for root %q", code, root.Code)
			}
			possible = possible || !slices.Contains(filter.None, code)
		}
		if !possible {
			return fmt.Errorf("required subcategories are all excluded: %s", strings.Join(group, ", "))
		}
	}
	return nil
}

// includesFilter checks that a child rule always satisfies one of its parent's rules.
func includesFilter(parent, child filter) bool {
	if parent.Root != child.Root || !includesAll(child.None, parent.None) {
		return false
	}
	for _, parentGroup := range parent.All {
		if !slices.ContainsFunc(child.All, func(childGroup []string) bool {
			return includesAll(parentGroup, childGroup)
		}) {
			return false
		}
	}
	return true
}

func includesAll(set, subset []string) bool {
	for _, code := range subset {
		if !slices.Contains(set, code) {
			return false
		}
	}
	return true
}
