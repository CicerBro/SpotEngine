package newznab_test

import (
	"slices"
	"testing"

	"app/newznab"
)

func TestNewznabRequestTranslation(t *testing.T) {
	limit := 200
	options, err := (newznab.Parameters{
		Query:  "  Show  ",
		Cat:    "5030, 5040, 5030",
		Season: "01", Episode: "2",
		TVDBID: "000012", TVmazeID: "34", TMDBID: "56",
		Limit: &limit, Offset: 3,
	}).SearchOptions(newznab.TVSearch)
	if err != nil {
		t.Fatal(err)
	}
	if options.Text != "Show" || options.CategoryRoot != 5000 ||
		options.Offset != 3 || options.Limit != 100 || !slices.Equal(options.Categories, []int{5030, 5040}) {
		t.Fatalf("unexpected search options %+v", options)
	}
	wantIdentifiers := [][]string{{"tvdb:12"}, {"tvmaze:34"}, {"tmdb_tv:56", "tmdb:56"}}
	if !slices.EqualFunc(options.IdentifierGroups, wantIdentifiers, slices.Equal[[]string]) {
		t.Fatalf("identifier groups = %v, want %v", options.IdentifierGroups, wantIdentifiers)
	}
	for _, variant := range []string{
		"S01E02", "S1E2", "Season 1 Episode 2", "Seizoen 1 Aflevering 2",
		"Staffel 1 Folge 2", "Saison 1 Épisode 2", "Temporada 1 Episodio 2", "Temporada 1 Episódio 2",
	} {
		if !slices.Contains(options.TextVariants, variant) {
			t.Errorf("missing variant %q in %v", variant, options.TextVariants)
		}
	}
}

func TestNewznabDailyShowsSearchByDate(t *testing.T) {
	for _, tc := range []struct {
		season, episode string
		want            []string
	}{
		{"2026", "12/27", []string{"2026 12 27", "20261227", "27 12 2026"}},
		{"2026", "1/5", []string{"2026 01 05"}},
		{"2026", "", []string{"2026*", "S2026"}},
	} {
		options, err := (newznab.Parameters{Query: "Show", Season: tc.season, Episode: tc.episode}).SearchOptions(newznab.TVSearch)
		if err != nil {
			t.Fatal(err)
		}
		for _, variant := range tc.want {
			if !slices.Contains(options.TextVariants, variant) {
				t.Errorf("season %q ep %q is missing %q in %v", tc.season, tc.episode, variant, options.TextVariants)
			}
		}
	}
}

func TestNewznabRejectsInvalidSearchParameters(t *testing.T) {
	for name, params := range map[string]newznab.Parameters{
		"cat":    {Cat: "5030,no"},
		"season": {Season: "-1"},
		"ep":     {Episode: "x"},
		"day":    {Season: "2026", Episode: "13/27"},
		"year":   {Episode: "12/27"},
		"tvdb":   {TVDBID: "0"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := params.SearchOptions(newznab.TVSearch); err == nil {
				t.Fatal("expected invalid parameter error")
			}
		})
	}
}
