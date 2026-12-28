package feature_test

import (
	"compress/gzip"
	"encoding/xml"
	"io"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"
	"go.laravel.com/webtest"

	"app/database/factories"
	"app/database/migrations"
	"app/downloads"
	"app/models"
	"app/nntp"
	"app/services"
	"app/spots"
	"app/support/usenet"
	"app/tests"
)

func TestNewznabCapabilities(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"APP_URL": "https://spotengine.example.test"}))
	response := client.Get("/api?t=caps").AssertOK().
		AssertHeader("Content-Type", "text/xml; charset=utf-8").
		AssertHeaderMissing("Set-Cookie")

	var caps struct {
		XMLName xml.Name `xml:"caps"`
		Server  struct {
			URL string `xml:"url,attr"`
		} `xml:"server"`
		Music struct {
			Available string `xml:"available,attr"`
			Params    string `xml:"supportedParams,attr"`
		} `xml:"searching>audio-search"`
		Categories []struct {
			ID       int `xml:"id,attr"`
			Children []struct {
				ID int `xml:"id,attr"`
			} `xml:"subcat"`
		} `xml:"categories>category"`
	}
	if err := xml.Unmarshal([]byte(response.Body), &caps); err != nil {
		t.Fatal(err)
	}
	if caps.Server.URL != "https://spotengine.example.test" || caps.Music.Available != "yes" || caps.Music.Params != "q,artist,album" {
		t.Fatalf("unexpected capabilities %+v", caps)
	}
	var categories []int
	for _, parent := range caps.Categories {
		categories = append(categories, parent.ID)
		for _, child := range parent.Children {
			categories = append(categories, child.ID)
		}
	}
	for _, want := range []int{2000, 2040, 5000, 5030, 5040} {
		if !slices.Contains(categories, want) {
			t.Errorf("missing advertised category %d", want)
		}
	}
}

func TestNewznabXMLAuthenticationAndActionErrors(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User, func(user *models.User) {
		user.APIKey = "SyntheticSpotwebKey0000000000000"
		user.Password = nil
	})
	inactive := client.Create(factories.User, func(user *models.User) { user.Active = false })

	for _, test := range []struct {
		name, query, description string
		status, code             int
	}{
		{"missing key", "t=search", "API key is required", 401, 100},
		{"empty key", "t=search&apikey=", "API key is required", 401, 100},
		{"case mismatch", "t=search&apikey=" + strings.ToLower(user.APIKey), "Incorrect API key", 401, 100},
		{"duplicate", "t=search&apikey=" + user.APIKey + "&apikey=" + user.APIKey, "Incorrect API key", 401, 100},
		{"array", "t=search&apikey=" + user.APIKey + "&apikey%5B%5D=other", "Incorrect API key", 401, 100},
		{"inactive", "t=search&apikey=" + inactive.APIKey, "Incorrect API key", 401, 100},
		{"unknown", "t=unknown", "No such function", 400, 202},
		{"register", "t=register", "Registration via API is not available", 400, 501},
		{"caps shorthand", "t=c", "No such function", 400, 202},
		{"movie shorthand", "t=moviesearch", "No such function", 400, 202},
		{"download shorthand", "t=getnzb", "No such function", 400, 202},
		{"numeric spot ID", "t=details&id=1&apikey=" + user.APIKey, "No such item", 404, 300},
		{"unfiltered movie", "t=movie&apikey=" + user.APIKey, "Movie search requires q, cat, imdbid or tmdbid", 400, 201},
		{"blank movie filters", "t=movie&q=+&cat=&imdbid=&tmdbid=+&limit=5&offset=1&apikey=" + user.APIKey, "Movie search requires q, cat, imdbid or tmdbid", 400, 201},
		{"unfiltered TV", "t=tvsearch&apikey=" + user.APIKey, "TV search requires q, cat, tvdbid, tvmazeid, tmdbid, season or ep", 400, 201},
		{"blank TV filters", "t=tvsearch&q=+&cat=&tvdbid=&tvmazeid=+&tmdbid=&season=+&ep=&limit=5&offset=1&apikey=" + user.APIKey, "TV search requires q, cat, tvdbid, tvmazeid, tmdbid, season or ep", 400, 201},
		{"unfiltered music", "t=music&apikey=" + user.APIKey, "Music search requires q, cat, artist or album", 400, 201},
		{"blank music filters", "t=music&q=+&cat=&artist=+&album=&limit=5&offset=1&apikey=" + user.APIKey, "Music search requires q, cat, artist or album", 400, 201},
		{"short IMDb ID", "t=movie&imdbid=133093&apikey=" + user.APIKey, "Invalid imdbid parameter", 400, 201},
		{"zero IMDb ID", "t=movie&imdbid=tt0000000&apikey=" + user.APIKey, "Invalid imdbid parameter", 400, 201},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := client.Get("/api?" + test.query).AssertStatus(test.status)
			assertNewznabError(t, response, test.code, test.description)
		})
	}
	client.Get(newznabURL("search", user.APIKey, nil)).AssertOK().
		AssertHeaderMissing("Set-Cookie")
	client.Get("/api?t=caps&apikey=invalid").AssertOK()
}

func TestNewznabResultsUsePublicSpotIDsAndRequestCredentials(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"APP_URL": "https://catalog.example.test"}))
	imported := client.Create(factories.User.State(factories.Imported), func(user *models.User) {
		user.APIKey = "Synthetic&Opaque+SpotwebKey"
	})
	admin := client.Create(factories.User.State(factories.Admin))

	movie := addNewznabSpot(t, client, "R&D <Feature>", "01", []string{"01z00", "01a09"}, nil, 0)
	tvHD := addNewznabSpot(t, client, "Series HD", "01", []string{"01z01", "01a09"}, nil, 1)
	tvSD := addNewznabSpot(t, client, "Series SD", "01", []string{"01z01", "01a00"}, nil, 2)

	for _, user := range []models.User{imported, admin} {
		response := client.WithHeader("Host", "other.example.test").Get(newznabURL("search", user.APIKey, url.Values{
			"cat": {"2040,5030,5040"}, "limit": {"2"}, "offset": {"1"},
		})).AssertOK().AssertHeader("Cache-Control", "no-store")
		feed := readNewznabFeed(t, response)
		if feed.Channel.Page.Total != 3 || feed.Channel.Page.Offset != 1 || len(feed.Channel.Items) != 2 {
			t.Fatalf("unexpected pagination %+v", feed.Channel)
		}
		for index, want := range []struct {
			id, category string
			numeric      []string
		}{
			{tvHD.publicID, "TV", []string{"5000", "5040"}},
			{tvSD.publicID, "TV", []string{"5000", "5030"}},
		} {
			item := feed.Channel.Items[index]
			assertNewznabItem(t, item, want.id, user.APIKey)
			if item.Category != want.category || !slices.Equal(item.categoryIDs(), want.numeric) {
				t.Fatalf("unexpected category %s %v", item.Category, item.categoryIDs())
			}
		}

		details := readNewznabFeed(t, client.Get(newznabURL("details", user.APIKey, url.Values{
			"id": {movie.publicID},
		})).AssertOK())
		if len(details.Channel.Items) != 1 || details.Channel.Page.Total != 1 {
			t.Fatalf("unexpected details response %+v", details.Channel)
		}
		item := details.Channel.Items[0]
		assertNewznabItem(t, item, movie.publicID, user.APIKey)
		if item.Title != "R&D <Feature>" || item.Category != "Movies" || !slices.Equal(item.categoryIDs(), []string{"2000", "2040"}) {
			t.Fatalf("unexpected movie %+v", item)
		}
	}
}

func TestNewznabSpecializedSearches(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)
	wantedTV := addNewznabSpot(t, client, "Chronicle Seizoen 1 Aflevering 2", "01", []string{"01z01", "01a09"},
		[]string{"tvdb:12", "tvmaze:34", "tmdb:56"}, 0)
	thirdEpisode := addNewznabSpot(t, client, "Chronicle S01E03", "01", []string{"01z01", "01a09"}, []string{"tvdb:12", "tvmaze:34", "tmdb:56"}, 1)
	addNewznabSpot(t, client, "Chronicle S01E02", "01", []string{"01z01", "01a09"}, []string{"tvdb:120", "tvmaze:34", "tmdb:56"}, 2)
	wantedMovie := addNewznabSpot(t, client, "Chronicle S01E02 Film", "01", []string{"01z00", "01a09"},
		[]string{"imdb:tt0000123", "tmdb_movie:56"}, 3)
	wantedMusic := addNewznabSpot(t, client, "Orchestra - Chronicle (Live)", "02", []string{"02a00"}, nil, 4)
	addNewznabSpot(t, client, "Orchestra - Chronicle (Live)", "01", []string{"01z00"}, nil, 5)
	addNewznabSpot(t, client, "Orchestra - Sunset (Live)", "02", []string{"02a00"}, nil, 6)

	for _, test := range []struct {
		action string
		query  url.Values
		wantID string
	}{
		{"tvsearch", url.Values{"cat": {"5040"}, "season": {"1"}, "ep": {"2"}, "tvdbid": {"12"}, "tvmazeid": {"34"}, "tmdbid": {"56"}}, wantedTV.publicID},
		{"tvsearch", url.Values{"season": {"1"}, "ep": {"3"}}, thirdEpisode.publicID},
		{"movie", url.Values{"q": {"chronicle"}, "cat": {"2040"}, "imdbid": {"TT0000123"}, "tmdbid": {"56"}}, wantedMovie.publicID},
		{"movie", url.Values{"q": {"film"}}, wantedMovie.publicID},
		{"music", url.Values{"q": {"live"}, "artist": {"orchestra"}, "album": {"chronicle"}}, wantedMusic.publicID},
		{"music", url.Values{"album": {"chronicle"}}, wantedMusic.publicID},
	} {
		t.Run(test.action, func(t *testing.T) {
			feed := readNewznabFeed(t, client.Get(newznabURL(test.action, user.APIKey, test.query)).AssertOK())
			if len(feed.Channel.Items) != 1 || feed.Channel.Items[0].GUID.ID != test.wantID || feed.Channel.Page.Total != 1 {
				t.Fatalf("unexpected %s results %+v", test.action, feed.Channel)
			}
		})
	}

	season := readNewznabFeed(t, client.Get(newznabURL("tvsearch", user.APIKey, url.Values{
		"season": {"1"}, "tvdbid": {"12"},
	})).AssertOK())
	if len(season.Channel.Items) != 2 || season.Channel.Page.Total != 2 ||
		season.Channel.Items[0].GUID.ID != wantedTV.publicID || season.Channel.Items[1].GUID.ID != thirdEpisode.publicID {
		t.Fatalf("unexpected season results %+v", season.Channel)
	}

	earlier := addNewznabSpot(t, client, "Evening News 2026-12-26", "01", []string{"01z01", "01a09"}, nil, 7)
	daily := addNewznabSpot(t, client, "Evening.News.2026.12.27.1080p.WEB-DL", "01", []string{"01z01", "01a09"}, nil, 8)
	dutchDaily := addNewznabSpot(t, client, "Evening News 27-12-2026", "01", []string{"01z01", "01a09"}, nil, 9)
	for ep, want := range map[string][]string{
		"12/27": {daily.publicID, dutchDaily.publicID}, "12/25": {}, "": {earlier.publicID, daily.publicID, dutchDaily.publicID},
	} {
		result := readNewznabFeed(t, client.Get(newznabURL("tvsearch", user.APIKey, url.Values{
			"q": {"Evening News"}, "season": {"2026"}, "ep": {ep},
		})).AssertOK())
		got := []string{}
		for _, item := range result.Channel.Items {
			got = append(got, item.GUID.ID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("daily results for %s = %v, want %v", ep, got, want)
		}
	}

	feed := readNewznabFeed(t, client.Get(newznabURL("movie", user.APIKey, url.Values{"cat": {"5040"}})).AssertOK())
	if feed.Channel.Page.Total != 0 || len(feed.Channel.Items) != 0 {
		t.Fatalf("movie search with a TV subcategory returned %+v", feed.Channel)
	}
}

func TestNewznabMovieSearchAfterIMDbMigration(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	user := client.Create(factories.User)
	movie := addNewznabSpot(t, client, "Movie TT0133093", "01", []string{"01z00"},
		[]string{"imdb:133093", "imdb:42", "tmdb_movie:603"}, 0)
	other := addNewznabSpot(t, client, "Other tt00133093", "01", []string{"01z00"}, nil, 1)
	if _, err := db.Table("spots").WhereEq("id", movie.dbID).Update(ctx, db.Values{
		"tag":         "tt0000123",
		"description": "imdb:0133093 tt12345678 tt0000000 tt1234567x",
		"website":     "https://www.imdb.com/title/tt0000042/",
	}); err != nil {
		t.Fatal(err)
	}
	for _, migration := range migrations.All {
		if migration.Name == "2026_12_28_150700_reextract_imdb_identifiers" {
			if err := migration.Run(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	stored, err := spots.ByPublicID(ctx, db.From(ctx), movie.publicID)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"imdb:tt0000042", "imdb:tt0000123", "imdb:tt0133093", "imdb:tt12345678", "tmdb_movie:603"}
	if !slices.Equal(stored.ExternalIdentifiers, want) {
		t.Fatalf("migrated identifiers = %v, want %v", stored.ExternalIdentifiers, want)
	}
	for id, expected := range map[string]string{"0133093": movie.publicID, "tt0133093": movie.publicID, "tt00133093": other.publicID} {
		feed := readNewznabFeed(t, client.Get(newznabURL("movie", user.APIKey, url.Values{"imdbid": {id}})).AssertOK())
		if len(feed.Channel.Items) != 1 || feed.Channel.Items[0].GUID.ID != expected {
			t.Fatalf("movie search for %s returned %+v", id, feed.Channel.Items)
		}
	}
}

func TestNewznabDoesNotUseBrowserSession(t *testing.T) {
	client := tests.New(t)
	const password = "Synthetic browser passphrase 01"
	digest, err := hash.Make(client.Context(), password)
	if err != nil {
		t.Fatal(err)
	}
	user := client.Create(factories.User, func(user *models.User) { user.Password = &digest })
	client.Post("/login", url.Values{"identity": {user.Username}, "password": {password}}).AssertRedirect("/")

	response := client.Get("/api?t=search").AssertUnauthorized()
	assertNewznabError(t, response, 100, "API key is required")
	client.Get(newznabURL("search", user.APIKey, nil)).AssertOK().
		AssertHeaderMissing("Set-Cookie")
}

func TestNewznabGeneratedLinksDeliverNZBsAndRecordEachUser(t *testing.T) {
	client := tests.New(t)
	imported := client.Create(factories.User.State(factories.Imported))
	other := client.Create(factories.User)
	spot := addNewznabSpot(t, client, "Example Release", "01", []string{"01z00"}, nil, 0)
	const segment = "segment@example.test"
	const nzbXML = `<nzb><file><segments><segment bytes="1" number="1">entry@example.test</segment></segments></file></nzb>`
	_, err := db.Table("spots").WhereEq("id", spot.dbID).Update(client.Context(), db.Values{
		"enrichment_state": "enriched",
		"enriched_at":      time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC),
		"nzb_segments":     db.JSON[[]string]{V: []string{segment}},
	})
	if err != nil {
		t.Fatal(err)
	}

	server := tests.ServeBodies(t, map[string]string{segment: nzbXML})
	manager := usenet.New(db.From(client.Context()).Pool(), usenet.Config{
		Primary:        usenet.Provider{NNTP: nntp.Config{Address: server.Address}},
		Connections:    4,
		WebConnections: 2,
	})
	t.Cleanup(manager.Close)
	services.From(client.Context()).Downloads = downloads.New(downloads.Config{Root: t.TempDir()}, manager, nil)

	var lastPath string
	for _, test := range []struct {
		user           models.User
		acceptEncoding string
	}{
		{imported, "gzip"},
		{other, "gzip;q=0"},
	} {
		feed := readNewznabFeed(t, client.Get(newznabURL("search", test.user.APIKey, nil)).AssertOK())
		if len(feed.Channel.Items) != 1 || feed.Channel.Items[0].GUID.ID != spot.publicID {
			t.Fatal("expected release in search results")
		}
		link, err := url.Parse(feed.Channel.Items[0].Enclosure.URL)
		if err != nil {
			t.Fatal(err)
		}
		lastPath = link.RequestURI()

		response := client.WithHeader("Accept-Encoding", test.acceptEncoding).Get(lastPath).AssertOK().
			AssertHeader("Content-Type", "application/x-nzb").
			AssertHeader("Cache-Control", "private, no-store, no-transform").
			AssertHeader("Vary", "Accept-Encoding")
		body := response.Body
		if test.acceptEncoding == "gzip" {
			response.AssertHeader("Content-Encoding", "gzip")
			reader, err := gzip.NewReader(strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			plain, err := io.ReadAll(reader)
			reader.Close()
			if err != nil {
				t.Fatal(err)
			}
			body = string(plain)
		} else {
			response.AssertHeaderMissing("Content-Encoding")
		}
		if strings.TrimSpace(body) != nzbXML {
			t.Fatalf("unexpected NZB data %q", body)
		}

		client.AssertDatabaseHas("user_downloads", db.Values{"spot_id": spot.dbID, "user_id": test.user.ID})
	}
	if !slices.Equal(server.Requests(), []string{segment}) {
		t.Fatalf("expected one provider fetch, got %v", server.Requests())
	}
	if _, err := db.Table("spots").WhereEq("id", spot.dbID).Delete(client.Context()); err != nil {
		t.Fatal(err)
	}

	response := client.Get(lastPath).AssertNotFound()
	assertNewznabError(t, response, 300, "No such item")
	response = client.Get(newznabURL("details", imported.APIKey, url.Values{"id": {spot.publicID}})).AssertNotFound()
	assertNewznabError(t, response, 300, "No such item")
	client.AssertDatabaseMissing("user_downloads", db.Values{"spot_id": spot.dbID})
}

func TestNewznabRateLimitsGuestsByIPAndUsersByID(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"NEWZNAB_RATE_LIMIT_PER_MINUTE": "2"}))
	user := client.Create(factories.User)
	other := client.Create(factories.User)
	client.Freeze()

	guest := client.WithIP("203.0.113.1")
	guest.Get("/api?t=search&apikey=invalid").AssertUnauthorized()
	guest.Get("/api?t=caps").AssertOK()
	limited := guest.Get("/api?t=caps").AssertTooManyRequests().
		AssertHeaderPresent("Retry-After").AssertHeader("X-RateLimit-Remaining", "0")
	assertNewznabError(t, limited, 500, "API rate limit exceeded")
	client.WithIP("203.0.113.2").Get("/api?t=caps").AssertOK()

	path := newznabURL("search", user.APIKey, nil)
	guest.Get(path).AssertOK()
	client.WithIP("203.0.113.2").Get(path).AssertOK()
	limited = client.WithIP("203.0.113.3").Get(path).AssertTooManyRequests()
	assertNewznabError(t, limited, 500, "API rate limit exceeded")
	guest.Get(newznabURL("search", other.APIKey, nil)).AssertOK()

	client.Travel(time.Minute)
	guest.Get(path).AssertOK()
}

type newznabSpot struct {
	dbID     int64
	publicID string
}

func addNewznabSpot(t *testing.T, client *laraveltest.Client, title, root string, categories, identifiers []string, minutesOld int) newznabSpot {
	t.Helper()
	id := uuid.Must(uuid.NewV7()).String()
	if identifiers == nil {
		identifiers = []string{}
	}
	dbID, err := db.Table("spots").InsertGetID(client.Context(), db.Values{
		"public_id":            id,
		"message_id":           id + "@example.test",
		"spot_posted_at":       time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC).Add(-time.Duration(minutesOld) * time.Minute),
		"title":                title,
		"poster":               "Poster & friend",
		"size":                 123,
		"category_code":        root,
		"subcategories":        db.JSON[[]string]{V: categories},
		"external_identifiers": db.JSON[[]string]{V: identifiers},
	})
	if err != nil {
		t.Fatal(err)
	}
	return newznabSpot{dbID, id}
}

func newznabURL(action, key string, values url.Values) string {
	if values == nil {
		values = make(url.Values)
	}
	values.Set("t", action)
	if key != "" {
		values.Set("apikey", key)
	}
	return "/api?" + values.Encode()
}

func assertNewznabError(t *testing.T, response *webtest.Response, code int, description string) {
	t.Helper()
	response.AssertHeader("Content-Type", "text/xml; charset=utf-8").
		AssertHeader("Cache-Control", "no-store").
		AssertHeaderMissing("Set-Cookie")
	var got struct {
		XMLName     xml.Name `xml:"error"`
		Code        int      `xml:"code,attr"`
		Description string   `xml:"description,attr"`
	}
	if err := xml.Unmarshal([]byte(response.Body), &got); err != nil {
		t.Fatalf("invalid error XML %q: %v", response.Body, err)
	}
	if got.Code != code || got.Description != description {
		t.Fatalf("got error %d %q, want %d %q", got.Code, got.Description, code, description)
	}
}

type newznabFeed struct {
	XMLName xml.Name `xml:"rss"`
	Channel struct {
		Page struct {
			Offset int   `xml:"offset,attr"`
			Total  int64 `xml:"total,attr"`
		} `xml:"http://www.newznab.com/DTD/2010/feeds/attributes/ response"`
		Items []newznabItem `xml:"item"`
	} `xml:"channel"`
}

type newznabItem struct {
	Title    string `xml:"title"`
	Category string `xml:"category"`
	Link     string `xml:"link"`
	GUID     struct {
		ID          string `xml:",chardata"`
		IsPermaLink string `xml:"isPermaLink,attr"`
	} `xml:"guid"`
	Enclosure struct {
		URL    string `xml:"url,attr"`
		Type   string `xml:"type,attr"`
		Length int64  `xml:"length,attr"`
	} `xml:"enclosure"`
	Attributes []struct {
		Name  string `xml:"name,attr"`
		Value string `xml:"value,attr"`
	} `xml:"http://www.newznab.com/DTD/2010/feeds/attributes/ attr"`
}

func (item newznabItem) categoryIDs() []string {
	var ids []string
	for _, attr := range item.Attributes {
		if attr.Name == "category" {
			ids = append(ids, attr.Value)
		}
	}
	return ids
}

func readNewznabFeed(t *testing.T, response *webtest.Response) newznabFeed {
	t.Helper()
	var feed newznabFeed
	if err := xml.Unmarshal([]byte(response.Body), &feed); err != nil {
		t.Fatalf("invalid RSS %q: %v", response.Body, err)
	}
	return feed
}

func assertNewznabItem(t *testing.T, item newznabItem, id, key string) {
	t.Helper()
	link, err := url.Parse(item.Link)
	if err != nil {
		t.Fatal(err)
	}
	if item.GUID.ID != id || item.GUID.IsPermaLink != "false" ||
		link.Scheme != "https" || link.Host != "catalog.example.test" || link.Path != "/api" ||
		link.Query().Get("id") != id || link.Query().Get("t") != "get" || !slices.Equal(link.Query()["apikey"], []string{key}) ||
		item.Enclosure.URL != item.Link || item.Enclosure.Type != "application/x-nzb" || item.Enclosure.Length != 123 {
		t.Fatal("RSS item did not contain the expected public ID, private URL, and enclosure")
	}
}
