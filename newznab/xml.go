package newznab

import (
	"encoding/xml"
	"net/url"
	"strconv"
	"strings"
	"time"

	"app/categories"
)

const nzbMediaType = "application/x-nzb"

func Capabilities(baseURL string) ([]byte, error) {
	caps := capabilities{
		Server:       server{"0.1", "SpotEngine", "Spotnet Web Client", strings.TrimRight(baseURL, "/"), "newznab"},
		Limits:       limits{MaxLimit, DefaultLimit},
		Registration: registration{"no", "no"},
		Searching: searching{
			Search: searchCapability{"yes", "q"},
			TV:     searchCapability{"yes", "q,tvdbid,tmdbid,tvmazeid,season,ep"},
			Movie:  searchCapability{"yes", "q,imdbid,tmdbid"},
			Music:  searchCapability{"yes", "q,artist,album"},
		},
	}
	for _, entry := range categories.NewznabCaps() {
		root := capsCategory{ID: entry.ID, Name: entry.Name}
		for _, child := range entry.Children {
			root.Children = append(root.Children, capsCategory{ID: child.ID, Name: child.Name})
		}
		caps.Categories = append(caps.Categories, root)
	}
	return marshalDocument(caps)
}

type Hit struct {
	ID            string
	Title         string
	Poster        string
	CategoryCode  string
	Subcategories []string
	PostedAt      time.Time
	Size          int64
}

func RSS(baseURL, apiKey string, hits []Hit, offset int, total int64) ([]byte, error) {
	baseURL = strings.TrimRight(baseURL, "/")
	feed := rss{
		Version: "2.0",
		Newznab: "http://www.newznab.com/DTD/2010/feeds/attributes/",
		Channel: channel{
			Title:       "SpotEngine",
			Description: "SpotEngine Spotnet Client",
			Link:        baseURL,
			Response:    resultPage{Offset: offset, Total: total},
			Items:       make([]item, 0, len(hits)),
		},
	}
	for _, hit := range hits {
		link := baseURL + "/api?" + url.Values{
			"t":      {string(Get)},
			"id":     {hit.ID},
			"apikey": {apiKey},
		}.Encode()
		poster := hit.Poster
		if poster == "" {
			poster = "Unknown"
		}
		entry := item{
			Title:       hit.Title,
			GUID:        guid{ID: hit.ID, IsPermaLink: false},
			Link:        link,
			PublishedAt: hit.PostedAt.UTC().Format(time.RFC1123Z),
			Category:    "Unknown",
			Enclosure:   enclosure{URL: link, Length: hit.Size, Type: nzbMediaType},
		}
		categoryIDs := categories.ClassifyNewznab(hit.CategoryCode, hit.Subcategories)
		if len(categoryIDs) > 0 {
			if category, ok := categories.LookupNewznab(categoryIDs[0]); ok {
				entry.Category = category.Name
			}
		}
		for _, id := range categoryIDs {
			entry.Attributes = append(entry.Attributes, attribute{"category", strconv.Itoa(id)})
		}
		entry.Attributes = append(entry.Attributes, attribute{"size", strconv.FormatInt(hit.Size, 10)}, attribute{"poster", poster})
		feed.Channel.Items = append(feed.Channel.Items, entry)
	}
	return marshalDocument(feed)
}

func Error(code int, description string) ([]byte, error) {
	return marshalDocument(errorMessage{Code: code, Description: description})
}

func marshalDocument(value any) ([]byte, error) {
	body, err := xml.Marshal(value)
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), body...), nil
}

type capabilities struct {
	XMLName      xml.Name       `xml:"caps"`
	Server       server         `xml:"server"`
	Limits       limits         `xml:"limits"`
	Registration registration   `xml:"registration"`
	Searching    searching      `xml:"searching"`
	Categories   []capsCategory `xml:"categories>category"`
}

type server struct {
	Version   string `xml:"version,attr"`
	Title     string `xml:"title,attr"`
	Strapline string `xml:"strapline,attr"`
	URL       string `xml:"url,attr"`
	Type      string `xml:"type,attr"`
}

type limits struct {
	Max     int `xml:"max,attr"`
	Default int `xml:"default,attr"`
}

type registration struct {
	Available string `xml:"available,attr"`
	Open      string `xml:"open,attr"`
}

type searching struct {
	Search searchCapability `xml:"search"`
	TV     searchCapability `xml:"tv-search"`
	Movie  searchCapability `xml:"movie-search"`
	Music  searchCapability `xml:"audio-search"`
}

type searchCapability struct {
	Available       string `xml:"available,attr"`
	SupportedParams string `xml:"supportedParams,attr"`
}

type capsCategory struct {
	ID       int            `xml:"id,attr"`
	Name     string         `xml:"name,attr"`
	Children []capsCategory `xml:"subcat"`
}

type rss struct {
	XMLName xml.Name `xml:"rss"`
	Version string   `xml:"version,attr"`
	Newznab string   `xml:"xmlns:newznab,attr"`
	Channel channel  `xml:"channel"`
}

type channel struct {
	Title       string     `xml:"title"`
	Description string     `xml:"description"`
	Link        string     `xml:"link"`
	Response    resultPage `xml:"newznab:response"`
	Items       []item     `xml:"item"`
}

type resultPage struct {
	Offset int   `xml:"offset,attr"`
	Total  int64 `xml:"total,attr"`
}

type item struct {
	Title       string      `xml:"title"`
	GUID        guid        `xml:"guid"`
	Link        string      `xml:"link"`
	PublishedAt string      `xml:"pubDate"`
	Category    string      `xml:"category"`
	Enclosure   enclosure   `xml:"enclosure"`
	Attributes  []attribute `xml:"newznab:attr"`
}

type guid struct {
	ID          string `xml:",chardata"`
	IsPermaLink bool   `xml:"isPermaLink,attr"`
}

type enclosure struct {
	URL    string `xml:"url,attr"`
	Length int64  `xml:"length,attr"`
	Type   string `xml:"type,attr"`
}

type attribute struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

type errorMessage struct {
	XMLName     xml.Name `xml:"error"`
	Code        int      `xml:"code,attr"`
	Description string   `xml:"description,attr"`
}
