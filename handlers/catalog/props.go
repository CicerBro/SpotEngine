package catalog

import (
	"net/url"
	"strings"
	"time"

	"app/bbcode"
	"app/categories"
	"app/search"
)

type spotRow struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	Poster        string    `json:"poster"`
	Tag           string    `json:"tag"`
	PostedAt      time.Time `json:"posted_at"`
	Size          int64     `json:"size"`
	CategoryCode  string    `json:"category_code"`
	CategoryLabel string    `json:"category_label"`
	BadgeLabel    string    `json:"badge_label"`
	GenreLabel    string    `json:"genre_label"`
	Subcategories []string  `json:"subcategories"`
	HasNZB        bool      `json:"has_nzb"`
	IsUnread      bool      `json:"is_unread"`
	DetailURL     string    `json:"detail_url"`
	PreviewURL    string    `json:"preview_url"`
	NZBURL        *string   `json:"nzb_url"`
}

type spotDetail struct {
	spotRow
	Description       []bbcode.Node `json:"description"`
	Website           *string       `json:"website"`
	ImageURL          string        `json:"image_url"`
	PosterKeyID       string        `json:"poster_key_id"`
	Verified          bool          `json:"verified"`
	SubcategoryLabels []string      `json:"subcategory_labels"`
	EnrichmentState   string        `json:"enrichment_state"`
}

func makeSpotRow(item search.Item, watermark *time.Time) spotRow {
	path := "/spots/" + item.PublicID
	row := spotRow{
		ID: item.PublicID, Title: item.Title, Poster: item.Poster, Tag: item.Tag, PostedAt: item.PostedAt,
		Size: item.Size, CategoryCode: item.CategoryCode, CategoryLabel: item.CategoryCode,
		Subcategories: item.Subcategories, HasNZB: item.HasNZB, IsUnread: item.IsUnread(watermark),
		DetailURL: path, PreviewURL: path + "/image",
	}
	if root, ok := categories.Lookup(item.CategoryCode); ok {
		row.CategoryLabel = root.Name
	}
	if badge, ok := categories.Badge(item.CategoryCode, item.Subcategories); ok {
		row.BadgeLabel = badge.Label
	}
	var genres []string
	for _, genre := range categories.Genres(item.CategoryCode, item.Subcategories) {
		genres = append(genres, genre.Name)
	}
	row.GenreLabel = strings.Join(genres, " · ")
	if item.HasNZB {
		nzbURL := path + "/nzb"
		row.NZBURL = &nzbURL
	}

	return row
}

func subcategoryLabels(item search.DetailItem) []string {
	labels := make([]string, 0, len(item.Subcategories))
	for _, code := range item.Subcategories {
		category, ok := categories.Resolve(item.CategoryCode, code)
		if !ok {
			labels = append(labels, code)
		} else if category.Name != "-" {
			labels = append(labels, category.Name)
		}
	}

	return labels
}

func websiteURL(value string) *string {
	link, err := url.Parse(strings.TrimSpace(value))
	if err != nil || link.Hostname() == "" || link.User != nil || (link.Scheme != "https" && link.Scheme != "http") {
		return nil
	}
	href := link.String()
	return &href
}

type sidebarRoot struct {
	Code   string         `json:"code"`
	Name   string         `json:"name"`
	Facets []sidebarFacet `json:"facets"`
}

type sidebarFacet struct {
	Group   string          `json:"group"`
	Type    string          `json:"type"`
	Name    string          `json:"name"`
	Choices []sidebarChoice `json:"choices"`
}

type sidebarChoice struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

func sidebar() []sidebarRoot {
	tree := categories.Tree()
	roots := make([]sidebarRoot, len(tree))
	for i, root := range tree {
		facets := make([]sidebarFacet, len(root.Facets))
		for j, facet := range root.Facets {
			choices := make([]sidebarChoice, len(facet.Choices))
			for k, choice := range facet.Choices {
				choices[k] = sidebarChoice{Code: choice.Code, Name: choice.Name}
			}
			facets[j] = sidebarFacet{Group: facet.Group, Type: facet.Type, Name: facet.Name, Choices: choices}
		}
		roots[i] = sidebarRoot{Code: root.Category.Code, Name: root.Category.Name, Facets: facets}
	}

	return roots
}
