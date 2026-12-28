package newznab

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"app/spotnet"
)

type Action string

const (
	Caps     Action = "caps"
	Search   Action = "search"
	TVSearch Action = "tvsearch"
	Movie    Action = "movie"
	Music    Action = "music"
	Details  Action = "details"
	Get      Action = "get"

	DefaultLimit = 50
	MaxLimit     = 100
)

type Parameters struct {
	Query  string `json:"q"`
	Cat    string `json:"cat"`
	ID     string `json:"id"`
	Limit  *int   `json:"limit"`
	Offset int    `json:"offset"`

	Season   string `json:"season"`
	Episode  string `json:"ep"`
	TVDBID   string `json:"tvdbid"`
	TVmazeID string `json:"tvmazeid"`
	IMDbID   string `json:"imdbid"`
	TMDBID   string `json:"tmdbid"`

	Artist string `json:"artist"`
	Album  string `json:"album"`
}

type SearchOptions struct {
	Text             string
	AdditionalText   []string
	TextVariants     []string
	CategoryRoot     int
	Categories       []int
	IdentifierGroups [][]string
	Offset           int
	Limit            int
}

func (p Parameters) SearchOptions(action Action) (SearchOptions, error) {
	options := SearchOptions{
		Text:   strings.TrimSpace(p.Query),
		Offset: max(0, p.Offset),
		Limit:  DefaultLimit,
	}
	if p.Limit != nil {
		options.Limit = min(MaxLimit, max(1, *p.Limit))
	}

	if categoryList := strings.TrimSpace(p.Cat); categoryList != "" {
		seen := make(map[int]struct{})
		for category := range strings.SplitSeq(categoryList, ",") {
			id, err := strconv.Atoi(strings.TrimSpace(category))
			if err != nil || id < 1 {
				return SearchOptions{}, fmt.Errorf("Invalid cat parameter")
			}
			if _, alreadySeen := seen[id]; !alreadySeen {
				seen[id] = struct{}{}
				options.Categories = append(options.Categories, id)
			}
		}
	}

	var identifiers []identifierInput
	switch action {
	case Movie:
		options.CategoryRoot = 2000
		identifiers = []identifierInput{
			{parameter: "imdbid", value: p.IMDbID, providers: []string{"imdb"}},
			{parameter: "tmdbid", value: p.TMDBID, providers: []string{"tmdb_movie", "tmdb"}},
		}
	case TVSearch:
		options.CategoryRoot = 5000
		identifiers = []identifierInput{
			{parameter: "tvdbid", value: p.TVDBID, providers: []string{"tvdb"}},
			{parameter: "tvmazeid", value: p.TVmazeID, providers: []string{"tvmaze"}},
			{parameter: "tmdbid", value: p.TMDBID, providers: []string{"tmdb_tv", "tmdb"}},
		}

		var err error
		options.TextVariants, err = tvVariants(p.Season, p.Episode)
		if err != nil {
			return SearchOptions{}, err
		}
	case Music:
		options.CategoryRoot = 3000
		for _, term := range []string{p.Artist, p.Album} {
			if term = strings.TrimSpace(term); term != "" {
				options.AdditionalText = append(options.AdditionalText, term)
			}
		}
	}

	for _, identifier := range identifiers {
		if strings.TrimSpace(identifier.value) == "" {
			continue
		}
		group, err := identifier.normalized()
		if err != nil {
			return SearchOptions{}, err
		}
		options.IdentifierGroups = append(options.IdentifierGroups, group)
	}
	if !options.hasFilters() {
		switch action {
		case Movie:
			return SearchOptions{}, fmt.Errorf("Movie search requires q, cat, imdbid or tmdbid")
		case TVSearch:
			return SearchOptions{}, fmt.Errorf("TV search requires q, cat, tvdbid, tvmazeid, tmdbid, season or ep")
		case Music:
			return SearchOptions{}, fmt.Errorf("Music search requires q, cat, artist or album")
		}
	}
	return options, nil
}

func (o SearchOptions) hasFilters() bool {
	return o.Text != "" || len(o.Categories) > 0 || len(o.IdentifierGroups) > 0 ||
		len(o.TextVariants) > 0 || len(o.AdditionalText) > 0
}

type identifierInput struct {
	parameter string
	value     string
	providers []string
}

func (i identifierInput) normalized() ([]string, error) {
	input := strings.TrimSpace(i.value)
	group := make([]string, 0, len(i.providers))
	for _, provider := range i.providers {
		value := spotnet.NormalizeIdentifier(provider, input)
		if value == "" {
			return nil, fmt.Errorf("Invalid %s parameter", i.parameter)
		}
		group = append(group, value)
	}
	return group, nil
}

// Sonarr searches daily shows by year and "month/day" instead of episode number.
func dailyVariants(yearInput, dayInput string) ([]string, error) {
	aired, err := time.Parse("2006/1/2", strings.TrimSpace(yearInput)+"/"+strings.TrimSpace(dayInput))
	if err != nil {
		return nil, fmt.Errorf("Invalid ep parameter")
	}
	var variants []string
	for _, layout := range []string{"2006 01 02", "20060102", "02 01 2006"} {
		variants = append(variants, aired.Format(layout))
	}
	return variants, nil
}

func tvVariants(seasonInput, episodeInput string) ([]string, error) {
	if strings.Contains(episodeInput, "/") {
		return dailyVariants(seasonInput, episodeInput)
	}
	season, err := tvNumber("season", seasonInput)
	if err != nil {
		return nil, err
	}
	episode, err := tvNumber("ep", episodeInput)
	if err != nil {
		return nil, err
	}
	if season == nil && episode == nil {
		return nil, nil
	}

	var variants []string
	switch {
	case season != nil && episode != nil:
		variants = []string{
			fmt.Sprintf("S%02dE%02d", *season, *episode),
			fmt.Sprintf("S%dE%d", *season, *episode),
			fmt.Sprintf("S%02dE%d", *season, *episode),
			fmt.Sprintf("S%dE%02d", *season, *episode),
		}
	case season != nil:
		variants = []string{
			fmt.Sprintf("S%02d", *season), fmt.Sprintf("S%d", *season),
			fmt.Sprintf("S%02dE*", *season), fmt.Sprintf("S%dE*", *season),
		}
		if *season >= 1900 {
			variants = append(variants, fmt.Sprintf("%d*", *season))
		}
	default:
		variants = []string{fmt.Sprintf("E%02d", *episode), fmt.Sprintf("E%d", *episode)}
	}

	for _, label := range [...]struct{ season, episode string }{
		{"Season", "Episode"},
		{"Seizoen", "Aflevering"},
		{"Staffel", "Folge"},
		{"Saison", "Épisode"},
		{"Saison", "Episode"},
		{"Temporada", "Episodio"},
		{"Temporada", "Episódio"},
	} {
		var parts []string
		if season != nil {
			parts = append(parts, fmt.Sprintf("%s %d", label.season, *season))
		}
		if episode != nil {
			parts = append(parts, fmt.Sprintf("%s %d", label.episode, *episode))
		}
		variants = append(variants, strings.Join(parts, " "))
	}

	unique := make([]string, 0, len(variants))
	for _, variant := range variants {
		if !slices.Contains(unique, variant) {
			unique = append(unique, variant)
		}
	}
	return unique, nil
}

func tvNumber(parameter, value string) (*uint64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	number, err := strconv.ParseUint(value, 10, 32)
	if err != nil {
		return nil, fmt.Errorf("Invalid %s parameter", parameter)
	}
	return &number, nil
}
