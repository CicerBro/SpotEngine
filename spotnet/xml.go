package spotnet

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"

	"golang.org/x/text/encoding/unicode"
)

const maxXMLDepth = 64

type postingXML struct {
	Title       *string
	Poster      *string
	Description string
	Tag         string
	Website     string
	Size        string
	Created     string
	Category    struct {
		Code string   `xml:",chardata"`
		Subs []string `xml:"Sub"`
	}
	Image struct {
		Segments []string `xml:"Segment"`
	}
	NZB struct {
		Segments []string `xml:"Segment"`
	}
}

func (p Parser) parsePosting(payload string, headers map[string]string) (Spot, error) {
	var doc struct {
		postingXML
		Posting *postingXML
	}
	if err := readXMLDocument(payload, &doc, positiveOr(p.MaxSegments, defaultSegments)); err != nil {
		if errors.Is(err, ErrLimit) {
			return Spot{}, err
		}
		return Spot{}, fmt.Errorf("%w: %v", ErrMalformedXML, err)
	}
	posting := doc.Posting
	if posting == nil {
		posting = &doc.postingXML
	}
	if posting.Title == nil {
		return Spot{}, fmt.Errorf("%w: missing Title", ErrMalformedXML)
	}
	nzb := usableSegments(posting.NZB.Segments)
	if len(nzb) == 0 {
		return Spot{}, ErrUnusableNZB
	}

	category := "01"
	if value := strings.TrimSpace(posting.Category.Code); len(value) >= 2 && value[0] == '0' && value[1] >= '1' && value[1] <= '4' {
		category = value[:2]
	}
	poster := "Unknown"
	if value, ok := headers["from"]; ok {
		poster = headerText(value)
	}
	if posting.Poster != nil {
		poster = *posting.Poster
	}
	now := p.now()
	date := unixPostingTime(posting.Created)
	if date.IsZero() || date.After(now.Add(maxFutureOffset)) {
		date = postingDate(headers["date"], now)
	}
	title := shorten(*posting.Title, 500)
	tag := shorten(posting.Tag, 255)
	website := safeWebsite(posting.Website)
	return Spot{
		Poster:        shorten(poster, 255),
		Title:         title,
		Description:   posting.Description,
		Tag:           tag,
		Website:       website,
		CategoryCode:  category,
		Subcategories: normalizeSubcategories(category, posting.Category.Subs),
		FileSize:      nonnegativeInt(posting.Size),
		PostedAt:      date,
		ImageSegments: usableSegments(posting.Image.Segments),
		NZBSegments:   nzb,
		Identifiers:   ExtractIdentifiers(title, posting.Description, tag, website),
	}, nil
}

func usableSegments(raw []string) []string {
	var segments []string
	for _, value := range raw {
		if segment, err := NormalizeMessageID(value); err == nil {
			segments = append(segments, segment)
		}
	}
	return segments
}

func safeWebsite(value string) string {
	value = strings.TrimSpace(value)
	if strings.ContainsRune(value, '\\') || strings.IndexFunc(value, func(r rune) bool { return r <= 0x20 || r == 0x7f }) >= 0 {
		return ""
	}
	website, err := url.Parse(value)
	if err != nil || website.Hostname() == "" || (website.Scheme != "http" && website.Scheme != "https") {
		return ""
	}
	return shorten(value, 255)
}

func readXMLDocument(value string, dst any, maxSegments int) error {
	value = strings.Trim(value, " \t\r\n")
	var utf16BOM bool
	if strings.HasPrefix(value, "\xff\xfe") || strings.HasPrefix(value, "\xfe\xff") {
		decoded, err := unicode.UTF16(unicode.BigEndian, unicode.ExpectBOM).NewDecoder().String(value)
		if err != nil {
			return err
		}
		value = decoded
		utf16BOM = true
	}
	decoder := xml.NewDecoder(strings.NewReader(strings.TrimPrefix(value, "\uFEFF")))
	decoder.CharsetReader = func(label string, input io.Reader) (io.Reader, error) {
		if utf16BOM {
			switch strings.ToLower(label) {
			case "utf-16", "utf-16be", "utf-16le":
				return input, nil
			default:
				return nil, errors.New("XML character encoding conflicts with UTF-16 BOM")
			}
		}
		return charsetReader(label, input)
	}

	bounded := xml.NewTokenDecoder(&xmlTokens{source: decoder, remainingSegments: maxSegments})
	seenRoot := false
	for {
		token, err := bounded.Token()
		if err == io.EOF && seenRoot {
			return nil
		}
		if err != nil {
			return err
		}
		switch token := token.(type) {
		case xml.StartElement:
			if seenRoot {
				return errors.New("multiple XML roots")
			}
			seenRoot = true
			if err := bounded.DecodeElement(dst, &token); err != nil {
				return err
			}
		case xml.CharData:
			if strings.Trim(string(token), " \t\r\n") != "" {
				return errors.New("text outside XML root")
			}
		}
	}
}

type xmlTokens struct {
	source            *xml.Decoder
	depth             int
	remainingSegments int
}

func (tokens *xmlTokens) Token() (xml.Token, error) {
	token, err := tokens.source.Token()
	if err != nil {
		return nil, err
	}
	switch token := token.(type) {
	case xml.StartElement:
		tokens.depth++
		if tokens.depth > maxXMLDepth {
			return nil, ErrLimit
		}
		if token.Name.Local == "Segment" {
			if tokens.remainingSegments == 0 {
				return nil, ErrLimit
			}
			tokens.remainingSegments--
		}
	case xml.EndElement:
		tokens.depth--
	case xml.Directive:
		return nil, errors.New("XML directives are unsupported")
	}
	return token, nil
}
