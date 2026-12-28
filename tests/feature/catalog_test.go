package feature_test

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/url"
	"slices"
	"testing"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	"app/database/factories"
	"app/search"
	"app/spots"
	"app/tests"
)

func TestCatalogSearchMatchesTitles(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)
	ctx := client.Context()
	posted := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

	candyland := catalogSpot(t, ctx, "Candyland", "", posted, "01", nil)
	candy := catalogSpot(t, ctx, "Candy", "", posted, "01", nil)
	catalogSpot(t, ctx, "Confection", "Candy and running", posted, "01", nil)
	catalogSpot(t, ctx, "Running Log", "", posted, "01", nil)

	cases := []struct {
		q    string
		want []string
	}{
		{"candy", []string{candy}},
		{"candy*", []string{candy, candyland}},
		{"candy%", []string{candy, candyland}},
		{"run", []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.q, func(t *testing.T) {
			query := url.Values{"q": {tc.q}}
			page := client.ActingAs(&user).Get("/?" + query.Encode()).
				AssertOK().AssertInertia("Spots/Index").
				Prop[[]struct {
				ID string `json:"id"`
			}]("spots.data")
			got := make([]string, len(page))
			for i, item := range page {
				got[i] = item.ID
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("listing spot IDs = %v, want %v", got, tc.want)
			}

			apiQuery := url.Values{"t": {"search"}, "apikey": {user.APIKey}, "q": {tc.q}}
			body := client.Get("/api?" + apiQuery.Encode()).AssertOK().Body
			var rss struct {
				XMLName xml.Name `xml:"rss"`
				Items   []struct {
					GUID string `xml:"guid"`
				} `xml:"channel>item"`
			}
			if err := xml.Unmarshal([]byte(body), &rss); err != nil {
				t.Fatal(err)
			}
			got = make([]string, len(rss.Items))
			for i, item := range rss.Items {
				got[i] = item.GUID
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("Newznab spot GUIDs = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCatalogSearchSplitsJoinedWords(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	posted := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

	titles := map[string]string{}
	for _, title := range []string{
		"The.Harbour.Show.S01E02.1080p.WEB-DL.DD5.1.x264-GROUP",
		"The Harbour Show S01E03 720p",
		"Harbour_Tales_2026-12-27.mkv",
		"Night+Day/Dusk~Dawn <Extended Cut>",
		"Miller's R&B Mix 1.5",
	} {
		titles[catalogSpot(t, ctx, title, "", posted, "01", nil)] = title[:8]
	}
	const dotted, spaced, tales, night, miller = "The.Harb", "The Harb", "Harbour_", "Night+Da", "Miller's"

	for q, want := range map[string][]string{
		"harbour show":            {dotted, spaced},
		"The.Harbour.Show":        {dotted, spaced},
		"harbour s01e02":          {dotted},
		"The Harbour Show S01E0*": {dotted, spaced},
		"the.harb*":               {dotted, spaced},
		"harbour.sh*.s01e02":      {dotted},
		"show.harbour":            {dotted, spaced},
		`"show.harbour"`:          {},
		`"harbour.show"`:          {dotted, spaced},
		"web dl":                  {dotted},
		"web-dl":                  {dotted},
		"x264-group":              {dotted},
		"dd5.1":                   {dotted},
		"1.5":                     {miller},
		`"5.1"`:                   {},
		"harbour -show":           {tales},
		`harbour -"show s01e02"`:  {spaced, tales},
		"harbour -harbour.show":   {tales},
		"tales or s01e03":         {spaced, tales},
		"2026 12 27":              {tales},
		"2026-12-27":              {tales},
		"dusk dawn extended":      {night},
		"night & dusk":            {night},
		`"night & day"`:           {night},
		"miller's r&b":            {miller},
		"& - ! ( '":               {},
		`harbour "`:               {dotted, spaced, tales},
	} {
		page, err := search.Offset(ctx, search.Criteria{Text: q}, 0, 100)
		if err != nil {
			t.Fatalf("search for %q: %v", q, err)
		}
		got := []string{}
		for _, item := range page.Items {
			got = append(got, titles[item.PublicID])
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("search for %q = %v, want %v", q, got, want)
		}
	}
}

func TestCatalogTextSearchUsesItsIndex(t *testing.T) {
	client := tests.New(t)
	scans, err := db.TransactionValue(client.Context(), func(ctx context.Context) (int64, error) {
		if _, err := db.Exec(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
			return 0, err
		}
		if _, err := search.Count(ctx, search.Criteria{Text: "harbour"}, 10); err != nil {
			return 0, err
		}
		return db.SelectOne[int64](ctx, "SELECT pg_stat_get_xact_numscans('spots_title_words_gin'::regclass)")
	})
	if err != nil || scans == 0 {
		t.Fatalf("search made %d scans of the title index: %v", scans, err)
	}
}

func TestCatalogFacetsAndCursor(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)
	ctx := client.Context()
	posted := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

	var want []string
	for i := range 12 {
		format := "01a00"
		if i%2 == 0 {
			format = "01a01"
		}
		id := catalogSpot(t, ctx, fmt.Sprintf("Title %d", i), "", posted, "01", []string{format, "01b00", "01d00"})
		want = append(want, id)
	}
	slices.Reverse(want)
	catalogSpot(t, ctx, "Missing a required facet", "", posted, "01", []string{"01a01", "01d00"})
	catalogSpot(t, ctx, "Different format", "", posted, "01", []string{"01a06", "01b00", "01d00"})
	audio := catalogSpot(t, ctx, "Audio", "", posted, "02", []string{"02a00"})

	query := url.Values{"cat": {"01"}, "subcat": {"01a00", "01a01", "01b00", "01d00"}, "per_page": {"10"}}
	first := client.ActingAs(&user).Get("/?"+query.Encode()).AssertOK().AssertInertia("Spots/Index").
		AssertProp("filters.subcat", []string{"01a00", "01a01", "01b00", "01d00"}).
		AssertPropCount("spots.data", 10)
	for i, id := range want[:10] {
		first.AssertProp(fmt.Sprintf("spots.data.%d.id", i), id)
	}
	next := first.Prop[string]("spots.next_page_url")
	if next == "" {
		t.Fatal("expected a next cursor for spots with equal posting times")
	}
	second := client.ActingAs(&user).Get(next).AssertOK().AssertInertia("Spots/Index").
		AssertPropCount("spots.data", 2).
		AssertProp("spots.next_page_url", nil)
	for i, id := range want[10:] {
		second.AssertProp(fmt.Sprintf("spots.data.%d.id", i), id)
	}

	client.ActingAs(&user).Get("/?cat=02&subcat%5B%5D=02a00").AssertOK().AssertInertia("Spots/Index").
		AssertPropCount("spots.data", 1).
		AssertProp("spots.data.0.id", audio)
	client.ActingAs(&user).Get("/?subcat=01a99").AssertOK().AssertInertia("Spots/Index").
		AssertPropCount("spots.data", 0).
		AssertProp("filters.cat", "01")
	client.ActingAs(&user).Get("/?cat=02&subcat=01a00").AssertBadRequest()
}

func TestCatalogReadWatermarkBelongsToEachUser(t *testing.T) {
	client := tests.New(t)
	first := client.Create(factories.User)
	second := client.Create(factories.User)
	ctx := client.Context()
	posted := date.Now(ctx).Truncate(time.Second).Add(-3 * time.Hour)

	catalogSpot(t, ctx, "Earlier", "", posted, "01", nil)
	catalogSpot(t, ctx, "Latest", "", posted.Add(time.Hour), "01", nil)

	client.ActingAs(&first).Get("/?new=1").AssertOK().AssertInertia("Spots/Index").
		AssertProp("unread_count", 2).
		AssertPropCount("spots.data", 2).
		AssertProp("spots.data.0.is_unread", true)
	client.ActingAs(&first).Post("/spots/mark-read?cat=01&new=1&q=Latest", nil).
		AssertRedirect("/?cat=01&q=Latest")
	client.Refresh(&first)
	if first.ReadWatermark == nil || !first.ReadWatermark.Equal(posted.Add(time.Hour)) {
		t.Fatalf("read watermark = %v, want latest spot", first.ReadWatermark)
	}

	newID := catalogSpot(t, ctx, "New", "", posted.Add(2*time.Hour), "01", nil)
	client.ActingAs(&first).Get("/?new=1").AssertOK().AssertInertia("Spots/Index").
		AssertProp("unread_count", 1).
		AssertPropCount("spots.data", 1).
		AssertProp("spots.data.0.id", newID)
	client.ActingAs(&second).Get("/?new=1").AssertOK().AssertInertia("Spots/Index").
		AssertProp("unread_count", 3).
		AssertPropCount("spots.data", 3)
}

func TestCatalogReadWatermarkIgnoresFutureDates(t *testing.T) {
	client := tests.New(t)
	client.FreezeSecond()
	user := client.Create(factories.User)
	ctx := client.Context()
	now := date.Now(ctx)
	catalogSpot(t, ctx, "Current", "", now.Add(-time.Hour), "01", nil)
	catalogSpot(t, ctx, "Future", "", now.Add(23*time.Hour), "01", nil)
	client.ActingAs(&user).Get("/").AssertOK().AssertInertia("Spots/Index").
		AssertProp("unread_count", 1).
		AssertPropCount("spots.data", 2).
		AssertProp("spots.data.0.is_unread", false)
	client.ActingAs(&user).Post("/spots/mark-read", nil)
	client.Refresh(&user)

	client.Travel(6 * time.Hour)
	arrived := catalogSpot(t, ctx, "Arrived later", "", now.Add(5*time.Hour), "01", nil)
	client.ActingAs(&user).Get("/?new=1").AssertOK().AssertInertia("Spots/Index").
		AssertProp("unread_count", 1).
		AssertPropCount("spots.data", 1).
		AssertProp("spots.data.0.id", arrived)
}

func TestCatalogDetailUsesPublicIDAndSafeProps(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"NNTP_HOST": "", "NNTP_FALLBACK_HOST": ""}))
	user := client.Create(factories.User)
	ctx := client.Context()
	posted := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	description := "[color=green][b]Only [url=https://example.com]&euro; 1[/url][/color][/b]"
	id := catalogSpot(t, ctx, "Detail", description, posted, "01", []string{"01a06", "01d00"})
	path := "/spots/" + id

	client.Get("/").AssertRedirectToRoute("login")
	client.Get(path).AssertRedirectToRoute("login")
	client.Post("/spots/mark-read", nil).AssertRedirectToRoute("login")

	client.ActingAs(&user).Get(path).AssertOK().AssertInertia("Spots/Show").
		AssertProp("spot.title", "Detail").
		AssertProp("spot.enrichment_state", "pending")

	if _, err := db.Exec(ctx, `UPDATE spots SET website = 'javascript:alert(1)', enrichment_state = 'enriched',
		enriched_at = ?, nzb_segments = '["segment@test.invalid"]'::jsonb WHERE public_id = ?`, posted, id); err != nil {
		t.Fatal(err)
	}

	client.ActingAs(&user).Get(path).AssertOK().AssertInertia("Spots/Show").
		AssertProp("spot.id", id).
		AssertProp("spot.title", "Detail").
		AssertProp("spot.badge_label", "Blu-ray").
		AssertProp("spot.genre_label", "Action").
		AssertProp("spot.website", nil).
		AssertPropCount("spot.description", 1).
		AssertProp("spot.description.0.kind", "color").
		AssertProp("spot.description.0.children.0.kind", "bold").
		AssertProp("spot.description.0.children.0.children.1.children.0.text", "€ 1").
		AssertProp("spot.image_url", path+"/image").
		AssertProp("spot.nzb_url", path+"/nzb").
		AssertPropMissing("spot.message_id")

	client.ActingAs(&user).Get("/spots/not-a-uuid").AssertNotFound()
	if _, err := db.Exec(ctx, "DELETE FROM spots WHERE public_id = ?", id); err != nil {
		t.Fatal(err)
	}
	client.ActingAs(&user).Get(path).AssertNotFound()
}

func TestCatalogIndividualReadsExpireByPostingTime(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"NNTP_HOST": "", "NNTP_FALLBACK_HOST": ""}))
	client.FreezeSecond()
	first := client.Create(factories.User)
	second := client.Create(factories.User)
	ctx := client.Context()
	now := date.Now(ctx)
	posted := now.Add(-30*24*time.Hour + time.Hour)
	id := catalogSpot(t, ctx, "Opened", "", posted, "01", nil)
	other := catalogSpot(t, ctx, "Same timestamp", "", posted, "01", nil)
	old := catalogSpot(t, ctx, "Old", "", posted.Add(-time.Hour), "01", nil)
	fresh := catalogSpot(t, ctx, "Fresh", "", now, "01", nil)

	for _, spot := range []string{id, id, old, fresh} {
		client.ActingAs(&first).Get("/spots/"+spot).AssertOK().AssertInertia("Spots/Show").
			AssertProp("spot.is_unread", false)
	}
	client.ActingAs(&first).Get("/").AssertOK().AssertInertia("Spots/Index").
		AssertProp("unread_count", 1).
		AssertProp("spots.data.0.is_unread", false).
		AssertProp("spots.data.1.is_unread", true).
		AssertProp("spots.data.2.is_unread", false).
		AssertProp("spots.data.3.is_unread", false)
	client.ActingAs(&first).Get("/?new=1").AssertOK().AssertInertia("Spots/Index").
		AssertPropCount("spots.data", 1).
		AssertProp("spots.data.0.id", other)
	client.ActingAs(&second).Get("/?new=1").AssertOK().AssertInertia("Spots/Index").
		AssertProp("unread_count", 3)
	if n, err := db.SelectOne[int](ctx, "SELECT count(*) FROM spot_reads"); err != nil || n != 2 {
		t.Fatalf("reads = %d, err = %v", n, err)
	}

	client.Travel(time.Hour)
	client.ActingAs(&second).Get("/?new=1").AssertOK().AssertInertia("Spots/Index").
		AssertProp("unread_count", 1)
	if err := spots.PruneReads(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := db.SelectOne[int](ctx, "SELECT count(*) FROM spot_reads"); err != nil || n != 1 {
		t.Fatalf("remaining reads = %d, err = %v", n, err)
	}
	client.ActingAs(&first).Get("/?new=1").AssertOK().AssertInertia("Spots/Index").
		AssertProp("unread_count", 0)
}

func catalogSpot(t *testing.T, ctx context.Context, title, description string, posted time.Time, category string, subcategories []string) string {
	t.Helper()
	id, err := db.SelectOne[string](ctx, `INSERT INTO spots (message_id, title, description, spot_posted_at, category_code, subcategories)
		VALUES (?, ?, ?, ?, ?, ?::jsonb) RETURNING public_id::text`,
		title+"@test.invalid", title, description, posted, category, db.NewJSON(subcategories))
	if err != nil {
		t.Fatal(err)
	}

	return id
}
