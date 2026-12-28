package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleSpotnet = `code,parent,name,slug,type,sort_order,short_label
01,,Image,image,,1,
01a04,01,HD Other,hd-other,format,1,HD Oth
01z00,01,Movie,movie,type,1,
`

func TestGenerateKnownCategories(t *testing.T) {
	newznab := `[
		{"id":2000,"name":"Movies","filters":[{"root":"01","all":[["01z00"]]}]},
		{"id":2040,"parent":2000,"name":"HD","filters":[{"root":"01","all":[["01z00"],["01a04"]]}]}
	]`
	source, err := generate(strings.NewReader(sampleSpotnet), strings.NewReader(newznab))
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		`{Code: "01a04", ParentCode: "01", Name: "HD Other", Slug: "hd-other", Type: "format", Label: "HD Oth", SortOrder: 1}`,
		`{id: 2040, parent: 2000, name: "HD", filters: []NewznabFilter{`,
		`{Root: "01", All: [][]string{{"01z00"}, {"01a04"}}}`,
	} {
		if !bytes.Contains(source, []byte(expected)) {
			t.Errorf("generated Go source lacks %q", expected)
		}
	}
}

func TestGenerateRejectsInvalidMappings(t *testing.T) {
	tests := []struct {
		name, input, message string
	}{
		{
			"undefined spot code",
			`[{"id":2000,"name":"Movies","filters":[{"root":"01","all":[["01z99"]]}]}]`,
			`invalid subcategory "01z99"`,
		},
		{
			"contradictory rule",
			`[{"id":2000,"name":"Movies","filters":[{"root":"01","all":[["01z00"]],"none":["01z00"]}]}]`,
			"required subcategories are all excluded",
		},
		{
			"child outside its parent",
			`[
				{"id":2000,"name":"Movies","filters":[{"root":"01","all":[["01z00"]]}]},
				{"id":2040,"parent":2000,"name":"HD","filters":[{"root":"01","all":[["01a04"]]}]}
			]`,
			"can match outside parent",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := generate(strings.NewReader(sampleSpotnet), strings.NewReader(test.input))
			if err == nil || !strings.Contains(err.Error(), test.message) {
				t.Errorf("error = %v; want %q", err, test.message)
			}
		})
	}
}

func TestGenerateMatchesCheckedInCatalog(t *testing.T) {
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("..", "..", path))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	spotnet, newznab := read(spotnetPath), read(newznabPath)
	generated, err := generate(bytes.NewReader(spotnet), bytes.NewReader(newznab))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(generated, read(outputPath)) {
		t.Fatal("generated catalog is stale; run go generate ./categories")
	}
}
