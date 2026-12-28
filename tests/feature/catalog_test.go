package feature_test

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/url"
	"slices"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	"app/database/factories"
	"app/search"
	"app/tests"
)

func TestCatalogSearchFieldsAndWildcards(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)
	ctx := client.Context()
	posted := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

	candyland := catalogSpot(t, ctx, "Candyland", "", posted, "01", nil)
	candy := catalogSpot(t, ctx, "Candy", "", posted, "01", nil)
	confection := catalogSpot(t, ctx, "Confection", "Candy and running", posted, "01", nil)
	running := catalogSpot(t, ctx, "Running Log", "", posted, "01", nil)

	cases := []struct {
		field search.Field
		q     string
		want  []string
	}{
		{search.Title, "candy", []string{candy}},
		{search.Title, "candy*", []string{candy, candyland}},
		{search.Title, "candy%", []string{candy, candyland}},
		{search.Title, "run", []string{}},
		{search.Description, "run", []string{confection}},
		{search.Both, "run", []string{running, confection}},
		{search.Both, "candy*", []string{confection, candy, candyland}},
		{search.Both, "candy%", []string{confection, candy, candyland}},
	}
	for _, tc := range cases {
		t.Run(string(tc.field)+"/"+tc.q, func(t *testing.T) {
			query := url.Values{"q": {tc.q}, "search_in": {string(tc.field)}}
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

			apiQuery := url.Values{"t": {"search"}, "apikey": {user.APIKey}, "field": {string(tc.field)}, "q": {tc.q}}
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
	posted := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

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
