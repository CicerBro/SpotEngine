package feature_test

import (
	"encoding/xml"
	"fmt"
	"net"
	"net/url"
	"testing"
	"time"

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

func TestEnrichmentPipelinesFiftyHeadsBeforeReadingReplies(t *testing.T) {
	script := []nntptest.Step{greeting()}
	var replies []string
	var ids []string
	for i := 0; i < 51; i++ {
		id := fmt.Sprintf("pipeline-message-%04d@articles.example.test", i)
		ids = append(ids, id)
		step := headReply("HEAD <"+id+">", 0, id, true)
		script = append(script, nntptest.Step{Command: step.Command})
		replies = append(replies, step.Reply...)
		if len(replies) == 50 {
			script = append(script, nntptest.Step{NoCommandFor: 20 * time.Millisecond, Reply: replies})
			replies = nil
		}
	}
	script = append(script, nntptest.Step{Reply: replies})
	host, port, err := net.SplitHostPort(nntptest.Listen(t, nil, script))
	if err != nil {
		t.Fatal(err)
	}
	client := tests.Committed(t, laraveltest.Env(map[string]string{
		"NNTP_HOST": host, "NNTP_PORT": port, "NNTP_TLS": "false", "NNTP_TIMEOUT": "2",
		"NNTP_CONNECTIONS": "2", "NNTP_WEB_CONNECTIONS": "1",
		"NNTP_PIPELINE": "true", "NNTP_PIPELINE_DEPTH": "50", "NNTP_COMPRESS": "false",
	}))
	for i := len(ids) - 1; i >= 0; i-- {
		seedRetrievalSpot(t, client.Context(), ids[i])
	}
	client.Command("spot:enrich --batch-size=51 -v").AssertSuccessful().
		AssertErrorOutputContains("HEAD pipelining on (depth 50)").
		AssertErrorOutputContains("51 enriched")
}

func TestEnrichmentAutoDepthChangesWindowsOnTheSameConnection(t *testing.T) {
	script := []nntptest.Step{greeting()}
	var ids []string
	var replies []string
	for i := range 70 {
		id := fmt.Sprintf("auto-%03d@example.test", i)
		ids = append(ids, id)
		step := headReply("HEAD <"+id+">", 0, id, true)
		script = append(script, nntptest.Step{Command: step.Command})
		replies = append(replies, step.Reply...)
		// One warmup batch, three samples at ten and three samples at five.
		if len(replies) == 10 || i >= 40 && len(replies) == 5 {
			script = append(script, nntptest.Step{NoCommandFor: 10 * time.Millisecond, Reply: replies})
			replies = nil
		}
	}
	host, port, err := net.SplitHostPort(nntptest.Listen(t, nil, script))
	if err != nil {
		t.Fatal(err)
	}
	client := tests.Committed(t, laraveltest.Env(map[string]string{
		"NNTP_HOST": host, "NNTP_PORT": port, "NNTP_TLS": "false", "NNTP_TIMEOUT": "2",
		"NNTP_CONNECTIONS": "2", "NNTP_WEB_CONNECTIONS": "1",
		"NNTP_PIPELINE": "true", "NNTP_PIPELINE_DEPTH": "auto", "NNTP_COMPRESS": "false",
	}))
	for i := len(ids) - 1; i >= 0; i-- {
		seedRetrievalSpot(t, client.Context(), ids[i])
	}
	client.Command("spot:enrich --batch-size=10 -v").AssertSuccessful().
		AssertErrorOutputContains("auto depth 10").
		AssertErrorOutputContains("auto depth 5").
		AssertErrorOutputContains("Selected HEAD depth").
		AssertErrorOutputContains("70 enriched")
}
