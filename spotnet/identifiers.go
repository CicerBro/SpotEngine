package spotnet

import (
	"regexp"
	"slices"
	"strings"
)

var identifierPatterns = map[string]*regexp.Regexp{
	"imdb":       regexp.MustCompile(`(?i)(?:tt|imdb[:/])([0-9]{1,18})`),
	"tvmaze":     regexp.MustCompile(`(?i)(?:tvmaze(?:id)?[:-]|tvmaze\.com/shows/)([0-9]{1,18})`),
	"tvdb":       regexp.MustCompile(`(?i)(?:tvdb:(?:series:)?|tvdbid[:-]|(?:the)?tvdb\.com/series/|(?:the)?tvdb\.com/\?tab=series&(?:amp;)?id=)([0-9]{1,18})`),
	"tmdb_movie": regexp.MustCompile(`(?i)(?:(?:themoviedb|tmdb)\.org/movie/|tmdb:movie:|tmdb_movie:)([0-9]{1,18})`),
	"tmdb_tv":    regexp.MustCompile(`(?i)(?:(?:themoviedb|tmdb)\.org/tv/|tmdb:tv:|tmdb_tv:)([0-9]{1,18})`),
	"tmdb":       regexp.MustCompile(`(?i)(?:tmdb:|tmdbid[:-])([0-9]{1,18})`),
}

// NormalizeIdentifier returns a canonical provider:value, or an empty string
// for an unknown provider or invalid identifier.
func NormalizeIdentifier(provider, digits string) string {
	if provider == "imdb" {
		digits = strings.TrimPrefix(strings.ToLower(digits), "tt")
		if len(digits) < 7 {
			return ""
		}
	}
	if identifierPatterns[provider] == nil || len(digits) == 0 || len(digits) > 18 {
		return ""
	}
	for i := range len(digits) {
		if digits[i] < '0' || digits[i] > '9' {
			return ""
		}
	}
	significant := strings.TrimLeft(digits, "0")
	if significant == "" {
		return ""
	}
	if provider == "imdb" {
		return "imdb:tt" + digits
	}
	return provider + ":" + significant
}

// ExtractIdentifiers returns sorted, distinct identifiers explicitly labeled
// in Spotnet metadata.
func ExtractIdentifiers(sources ...string) []string {
	seen := make(map[string]bool)
	var identifiers []string
	for _, source := range sources {
		for provider, pattern := range identifierPatterns {
			for _, match := range pattern.FindAllStringSubmatchIndex(source, -1) {
				start, end := match[0], match[1]
				if (start > 0 && identifierWord(source[start-1])) || (end < len(source) && identifierWord(source[end])) {
					continue
				}
				id := NormalizeIdentifier(provider, source[match[2]:match[3]])
				if id != "" && !seen[id] {
					seen[id] = true
					identifiers = append(identifiers, id)
				}
			}
		}
	}
	slices.Sort(identifiers)
	return identifiers
}

func identifierWord(ch byte) bool {
	return ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '_'
}
