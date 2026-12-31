package spotnet

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/unicode"
)

var fixtureTime = time.Date(2026, 2, 20, 12, 0, 0, 0, time.UTC)

func testParser() Parser {
	return Parser{Now: func() time.Time { return fixtureTime }}
}

func TestParseOverview(t *testing.T) {
	p := testParser()
	got, err := p.ParseOverview(
		"=?ISO-8859-1?Q?Caf=e9?= =?UTF-8?B?invalid!?= =?UTF-8?Q?T=C3=A9l=C3=A9?=|tt001234567",
		"Jos\xe9 <name@key@17a11b03c4d44z2a11.110917840.20.1771524587.1.NL.Sig123>",
		"Thu, 19 Feb 2026 12:00:00 +0100 (CET)",
		"<Spot-48271@example.test>",
	)
	if err != nil {
		t.Fatal(err)
	}
	spot := got.Spot
	if spot.MessageID != "Spot-48271@example.test" || spot.Poster != "José" || spot.Title != "Café =?UTF-8?B?invalid!?= Télé" || spot.Tag != "tt001234567" {
		t.Fatalf("unexpected overview metadata: %+v", spot)
	}
	wantSubcategories := []string{"01a11", "01b03", "01c04", "01d44", "01z02"}
	if spot.CategoryCode != "01" || spot.FileSize != 110917840 || !slices.Equal(spot.Subcategories, wantSubcategories) {
		t.Fatalf("unexpected overview categories: %+v", spot)
	}
	if !spot.PostedAt.Equal(time.Date(2026, 2, 19, 11, 0, 0, 0, time.UTC)) || !slices.Equal(spot.Identifiers, []string{"imdb:tt001234567"}) {
		t.Fatalf("unexpected overview date or identifiers: %+v", spot)
	}
	if spot.Verified || len(spot.NZBSegments) > 0 || got.Moderation != nil {
		t.Fatalf("overview unexpectedly enriched: %+v", got)
	}
}

func TestOverviewSkipsNonSpotsAndContinuations(t *testing.T) {
	for _, tt := range []struct {
		subject string
		from    string
	}{
		{"Hello", "Plain Name no-angle-brackets@example.com"},
		{"Hello", "Name <key@1a.0.0.NL>"},
		{"Hello", "Name <key@51a0.0.0.1700000000.0.NL.S>"},
		{"Hello", "Name <key@1xa0.0.0.1700000000.0.NL.S>"},
		{"DISPOSE continuation@spot.net - Title", "Name <key@17a0.0.0.1700000000.0.NL.S>"},
	} {
		if _, err := testParser().ParseOverview(tt.subject, tt.from, "", "msg@example.com"); !errors.Is(err, ErrNotSpot) {
			t.Errorf("ParseOverview(%q, %q) = %v, want ErrNotSpot", tt.subject, tt.from, err)
		}
	}
}

func TestPostingDates(t *testing.T) {
	for _, tt := range []struct {
		date string
		want time.Time
	}{
		{"19 Feb 26 12:15:00 -0500", time.Date(2026, 2, 19, 17, 15, 0, 0, time.UTC)},
		{"Thu, 19 Feb 2026 12:15:00 GMT", time.Date(2026, 2, 19, 12, 15, 0, 0, time.UTC)},
		{"Thursday, 19-Feb-26 12:15:00 CET", time.Date(2026, 2, 19, 11, 15, 0, 0, time.UTC)},
		{"2026-02-19T13:15:00+01:00", time.Date(2026, 2, 19, 12, 15, 0, 0, time.UTC)},
		{"2026-02-19", time.Date(2026, 2, 19, 0, 0, 0, 0, time.UTC)},
		{"bogus date", fixtureTime},
		{"Tue, 24 Feb 2026 12:15:00 +0000", fixtureTime},
	} {
		if got := postingDate(tt.date, fixtureTime); !got.Equal(tt.want) {
			t.Errorf("postingDate(%q) = %v, want %v", tt.date, got, tt.want)
		}
	}
}

func TestParseHEADMetadata(t *testing.T) {
	p := testParser()
	spot, err := p.ParseHEAD(headLines(
		"Message-ID: <test@example.net>",
		"From: =?UTF-8?Q?Jos=C3=A9?= <poster@test>",
		"Date: Thu, 19 Feb 2026 10:00:00 +0000",
		"X-XML: <Spotnet><Posting>",
		"X-XML: <Title>Multipart preview</Title><Description><![CDATA[TVDB:0012 and tt0000035 & a show]]></Description>",
		"\t<Category>01<Sub>a5</Sub><Sub>01a05</Sub><Sub>z1b2</Sub><Sub>z2d03</Sub><Sub>0</Sub></Category>",
		" <Website>https://themoviedb.org/movie/45-preview</Website><Tag>Test</Tag><Size>1048576</Size>",
		" <Image><Segment>&lt;first-part@spot.net&gt;</Segment><Segment>second-part@spot.net</Segment><Segment>injection&#13;@spot.net</Segment></Image>",
		" <NZB><Segment>0</Segment><Segment>&lt;nzb1@spot.net&gt;</Segment><Segment>nzb2@spot.net</Segment></NZB>",
		" </Posting></Spotnet>",
		"X-XML-Signature: fixture",
		"X-User-Key: <RSAKeyValue><Modulus>rKflaUf7aBQ6pFGm34N-ssf1klvSsk9RmCLQClebgdFfo8lXr1l7NKuty77wo4qsn</Modulus><Exponent>AQAB</Exponent></RSAKeyValue>",
	))
	if err != nil {
		t.Fatal(err)
	}
	if spot.Title != "Multipart preview" || spot.Poster != "José <poster@test>" || spot.Description != "TVDB:0012 and tt0000035 & a show" || spot.Tag != "Test" || spot.FileSize != 1048576 {
		t.Fatalf("unexpected parsed metadata: %+v", spot)
	}
	if spot.MessageID != "test@example.net" || spot.PosterKeyID != "ziCA" || spot.Verified || spot.OwnerFingerprint != "" || spot.XMLSignature != "fixture" {
		t.Fatalf("unexpected parsed identity: %+v", spot)
	}
	if !slices.Equal(spot.Subcategories, []string{"01a05", "02b02", "03d03"}) ||
		!slices.Equal(spot.ImageSegments, []string{"first-part@spot.net", "second-part@spot.net"}) ||
		!slices.Equal(spot.NZBSegments, []string{"nzb1@spot.net", "nzb2@spot.net"}) ||
		!slices.Equal(spot.Identifiers, []string{"imdb:tt0000035", "tmdb_movie:45", "tvdb:12"}) {
		t.Fatalf("unexpected parsed lists: %+v", spot)
	}
}

func TestParseHEADLegacyCharsets(t *testing.T) {
	utf16, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().String(
		`<?xml version="1.0" encoding="UTF-16"?><Posting><Title>Café</Title><NZB><Segment>nzb@news</Segment></NZB></Posting>`,
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		xml  string
		want string
	}{
		{"ISO-8859-1", "<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><Posting><Title>Caf\xe9</Title><NZB><Segment>nzb@news</Segment></NZB></Posting>", "Café"},
		{"Windows-1252", "<?xml version=\"1.0\" encoding=\"Windows-1252\"?><Posting><Title>\x80</Title><NZB><Segment>nzb@news</Segment></NZB></Posting>", "€"},
		{"UTF-16 with BOM", utf16, "Café"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := testParser().ParseHEAD(headLines("X-XML: " + tt.xml))
			if err != nil || got.Title != tt.want {
				t.Fatalf("ParseHEAD(...) = %q, %v, want %q", got.Title, err, tt.want)
			}
		})
	}
}

func TestHEADValidation(t *testing.T) {
	const valid = "<Posting><Title>Test</Title><NZB><Segment>nzb@news</Segment></NZB></Posting>"
	p := testParser()
	tests := []struct {
		name   string
		lines  [][]byte
		config func(*Parser)
		want   error
	}{
		{"missing XML", headLines("From: Test"), nil, ErrMissingXML},
		{"broken XML", headLines("X-XML: <<<not-valid-xml>>>"), nil, ErrMalformedXML},
		{"missing title", headLines("X-XML: <Posting/>"), nil, ErrMalformedXML},
		{"empty NZB", headLines("X-XML: <Posting><Title>Test</Title><NZB><Segment>0</Segment></NZB></Posting>"), nil, ErrUnusableNZB},
		{"malformed NZB reference", headLines("X-XML: <Posting><Title>Test</Title><NZB><Segment>line&#10;break@news</Segment></NZB></Posting>"), nil, ErrUnusableNZB},
		{"undefined entity", headLines("X-XML: <Posting><Title>&external;</Title></Posting>"), nil, ErrMalformedXML},
		{"directive", headLines("X-XML: <!DOCTYPE Posting>" + valid), nil, ErrMalformedXML},
		{"second root", headLines("X-XML: " + valid + "<Posting/>"), nil, ErrMalformedXML},
		{"trailing data", headLines("X-XML: " + valid + "extra"), nil, ErrMalformedXML},
		{"unknown charset", headLines("X-XML: <?xml version=\"1.0\" encoding=\"made-up\"?>" + valid), nil, ErrMalformedXML},
		{"invalid UTF-8 no declaration", headLines("X-XML: <Posting><Title>\xff</Title></Posting>"), nil, ErrMalformedXML},
		{"header bytes", headLines("Subject: unused!", "X-XML: "+valid), func(p *Parser) { p.MaxHeaderBytes = 90 }, ErrLimit},
		{"header lines", headLines("Subject: unused!", "X-XML: "+valid), func(p *Parser) { p.MaxHeaderLines = 1 }, ErrLimit},
		{"XML depth", headLines("X-XML: " + strings.Repeat("<a>", maxXMLDepth) + valid + strings.Repeat("</a>", maxXMLDepth)), nil, ErrLimit},
		{"segment count", headLines("X-XML: <Posting><Title>Test</Title><Image><Segment>0</Segment></Image><NZB><Segment>nzb@news</Segment></NZB></Posting>"), func(p *Parser) { p.MaxSegments = 1 }, ErrLimit},
		{"wrong message ID", headLines("Message-ID: <x@news> <y@news>", "X-XML: "+valid), nil, ErrInvalidMessageID},
		{"ambiguous message ID", headLines("Message-ID: x@news", "Message-ID: y@news", "X-XML: "+valid), nil, ErrInvalidMessageID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parser := p
			if tt.config != nil {
				tt.config(&parser)
			}
			if _, err := parser.ParseHEAD(tt.lines); !errors.Is(err, tt.want) {
				t.Fatalf("ParseHEAD(...) = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestHEADMetadataLimits(t *testing.T) {
	p := testParser()
	poster := strings.Repeat("é", 256)
	title := strings.Repeat("界", 501)
	tag := strings.Repeat("ü", 256)
	website := "https://example.com/" + strings.Repeat("a", 600)
	spot, err := p.ParseHEAD(headLines("From: "+poster, "X-XML: <Posting><Title>"+title+"</Title><Tag>"+tag+"</Tag><Website>"+website+"</Website><NZB><Segment>nzb@news</Segment></NZB></Posting>"))
	if err != nil {
		t.Fatal(err)
	}
	if utf8.RuneCountInString(spot.Title) != 500 || utf8.RuneCountInString(spot.Poster) != 255 || utf8.RuneCountInString(spot.Tag) != 255 || len(spot.Website) != 255 {
		t.Fatalf("field lengths: title=%d poster=%d tag=%d website=%d", utf8.RuneCountInString(spot.Title), utf8.RuneCountInString(spot.Poster), utf8.RuneCountInString(spot.Tag), len(spot.Website))
	}
	spot, err = p.ParseHEAD(headLines("X-XML: <Posting><Title>x</Title><Description>" + strings.Repeat("é", maxDescriptionRunes+1) + "</Description><NZB><Segment>nzb@news</Segment></NZB></Posting>"))
	if err != nil || utf8.RuneCountInString(spot.Description) != maxDescriptionRunes {
		t.Fatalf("description length = %d, %v", utf8.RuneCountInString(spot.Description), err)
	}
}

func TestExtractIdentifiers(t *testing.T) {
	got := ExtractIdentifiers(
		"TT001234567 imdb:1234567 tvdbid-42 TVMAZE:00123 https://themoviedb.org/movie/45-name tmdb:tv:45 tmdbid:45",
		"tt12345678,https://thetvdb.com/?tab=series&amp;id=12",
		"xtt1234567 tt1234567x tvmaze:123x imdb:0000000 tt133093 tt1234567890123456789 _tvdb:99 tmdb:00123x",
	)
	want := []string{"imdb:tt001234567", "imdb:tt1234567", "imdb:tt12345678", "tmdb:45", "tmdb_movie:45", "tmdb_tv:45", "tvdb:12", "tvdb:42", "tvmaze:123"}
	if !slices.Equal(got, want) {
		t.Fatalf("ExtractIdentifiers(...) = %v, want %v", got, want)
	}
}

func FuzzHEAD(f *testing.F) {
	f.Add([]byte("X-XML: <Posting><Title>Test</Title><NZB><Segment>nzb@news</Segment></NZB></Posting>"))
	f.Add([]byte("X-XML: <!DOCTYPE spot>\n\t<spot/>"))
	f.Add([]byte("X-XML: =?UTF-8?Q?=ff?="))
	p := testParser()
	p.MaxHeaderBytes = 8192
	f.Fuzz(func(t *testing.T, raw []byte) {
		spot, err := p.ParseHEAD(bytes.Split(raw, []byte{'\n'}))
		if err == nil && (len(spot.NZBSegments) == 0 || !utf8.ValidString(spot.Title)) {
			t.Fatalf("successful HEAD lacks usable metadata: %+v", spot)
		}
	})
}

func FuzzOverview(f *testing.F) {
	f.Add("Title | tag", "Poster <key@17a11b4.10.0.1700000000.0.NL.S>", "Fri, 20 Feb 2026 09:00:00 +0000", "<msg@spot.net>")
	f.Add("=?UTF-8?B?xx?=", "???", "", "")
	p := testParser()
	p.MaxHeaderBytes = 8192
	f.Fuzz(func(t *testing.T, subject, from, date, messageID string) {
		overview, err := p.ParseOverview(subject, from, date, messageID)
		if err == nil && overview.Moderation == nil && (overview.Spot.Title == "" || !utf8.ValidString(overview.Spot.Title)) {
			t.Fatalf("successful overview lacks usable metadata: %+v", overview)
		}
	})
}

func headLines(lines ...string) [][]byte {
	out := make([][]byte, len(lines))
	for i, line := range lines {
		out[i] = []byte(line)
	}
	return out
}

func TestParseReport(t *testing.T) {
	for _, subject := range []string{
		"REPORT <Spot-1@example.test> The original title",
		"report   <Spot-1@example.test> Title",
		"=?UTF-8?Q?REPORT_=3CSpot-1@example.test=3E_Title?=",
	} {
		id, target, ok := ParseReport(subject, "<Report@example.test>")
		if !ok || id != "Report@example.test" || target != "Spot-1@example.test" {
			t.Errorf("ParseReport(%q) = %q, %q, %t", subject, id, target, ok)
		}
	}
	for _, subject := range []string{
		"Re: REPORT <spot@example.test> Title", "DISPOSE <spot@example.test> Title",
		"REPORT <invalid> Title", "REPORT spot@example.test Title", "REPORT <spot@example.test>",
		"REPORT <self@example.test> Title", "REPORT <spot@example.test> Title\r\nInjected",
	} {
		if _, _, ok := ParseReport(subject, "self@example.test"); ok {
			t.Errorf("accepted %q", subject)
		}
	}
	if _, _, ok := ParseReport("REPORT <spot@example.test> Title", "<invalid>"); ok {
		t.Error("accepted invalid report message ID")
	}
}
