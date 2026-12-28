package feature_test

import (
	"encoding/xml"
	"net"
	"net/url"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	"app/database/factories"
	"app/nntp/nntptest"
	"app/tests"
)

func TestFreshScanToClientDownload(t *testing.T) {
	const overview = "1\tMoonlit Harbour|tag\tPoster <fixture@11a00z00.100.0.1700000000.misc.sig>\tTue, 14 Nov 2023 22:13:20 +0000\t<fixture@example.test>\t\t120\t1"
	const posting = "<Posting><Title>Moonlit Harbour</Title><Created>1700000000</Created><Description>Preview</Description><Category>01<Sub>01z00</Sub></Category><NZB><Segment>file@example.test</Segment></NZB></Posting>"
	const nzb = `<nzb><file subject="example"><segments><segment bytes="123" number="1">article@example.test</segment></segments></file></nzb>`
	greeting := nntptest.Step{Reply: []string{"200 Ready\r\n"}}
	addr := nntptest.Listen(t, nil,
		[]nntptest.Step{
			greeting,
			{Command: "GROUP free.pt", Reply: []string{"211 1 1 1 free.pt\r\n"}},
			{Command: "XOVER 1-1", Reply: []string{"224 Overview\r\n" + overview + "\r\n.\r\n"}},
		},
		[]nntptest.Step{
			greeting,
			{Command: "HEAD <fixture@example.test>", Reply: []string{"221 0 <fixture@example.test> Headers\r\nMessage-ID: <fixture@example.test>\r\nX-XML: " + posting + "\r\n.\r\n"}},
		},
		[]nntptest.Step{
			greeting,
			{Command: "BODY <file@example.test>", Reply: []string{"222 0 <file@example.test> Body\r\n" + nzb + "\r\n.\r\n"}},
		},
	)
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	client := tests.Committed(t, laraveltest.Env(map[string]string{
		"NNTP_HOST": host, "NNTP_PORT": port, "NNTP_TLS": "false", "NNTP_GROUP": "free.pt",
		"NNTP_CONNECTIONS": "2", "NNTP_WEB_CONNECTIONS": "1", "NNTP_TIMEOUT": "2", "NNTP_COMPRESS": "false",
		"APP_URL": "https://catalog.example.test",
	}))
	user := client.Create(factories.User.State(factories.Imported))
	client.Command("spot:retrieve --limit=1").AssertSuccessful()
	publicID, err := db.SelectOne[string](client.Context(), "SELECT public_id::text FROM spots WHERE enrichment_state = 'pending'")
	if err != nil {
		t.Fatal(err)
	}
	client.Command("spot:enrich --limit=1").AssertSuccessful()
	client.AssertDatabaseHas("spots", db.Values{"public_id": publicID, "enrichment_state": "enriched"})

	result := client.Get("/api?t=search&q=Harbour&apikey=" + user.APIKey).AssertOK().AssertHeaderMissing("Set-Cookie")
	var feed struct {
		Item struct {
			GUID      string `xml:"guid"`
			Enclosure struct {
				URL string `xml:"url,attr"`
			} `xml:"enclosure"`
		} `xml:"channel>item"`
	}
	if err := xml.Unmarshal([]byte(result.Body), &feed); err != nil {
		t.Fatal(err)
	}
	link, err := url.Parse(feed.Item.Enclosure.URL)
	if err != nil || link.Host != "catalog.example.test" || link.Scheme != "https" || feed.Item.GUID != publicID ||
		link.Query().Get("id") != publicID || link.Query().Get("t") != "get" {
		t.Fatal("RSS enclosure did not preserve the scanned UUID and public origin")
	}
	response := client.Get(link.RequestURI()).AssertOK().AssertHeaderMissing("Set-Cookie")
	if response.Body != nzb {
		t.Fatal("download differed from the supplied NZB")
	}
	client.AssertDatabaseHas("user_downloads", db.Values{"user_id": user.ID})
}
