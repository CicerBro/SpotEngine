package feature_test

import (
	"net/url"
	"slices"
	"testing"

	"go.laravel.com/db"

	"app/database/factories"
	"app/tests"
)

func TestMediaIdentifiersAreUniqueWhenKnown(t *testing.T) {
	for _, test := range []struct {
		table, column string
		id            any
	}{
		{"movies", "imdb_id", "tt0133093"},
		{"movies", "tmdb_id", 603},
		{"tv_shows", "imdb_id", "tt0903747"},
		{"tv_shows", "tmdb_id", 1396},
		{"tv_shows", "tvdb_id", 81189},
		{"tv_shows", "tvmaze_id", 169},
	} {
		t.Run(test.table+"."+test.column, func(t *testing.T) {
			ctx := tests.New(t).Context()
			err := db.Table(test.table).Insert(ctx,
				db.Values{"title": "First", test.column: nil},
				db.Values{"title": "Second", test.column: nil},
				db.Values{"title": "Original", test.column: test.id},
			)
			if err != nil {
				t.Fatal(err)
			}
			err = db.Table(test.table).Insert(ctx, db.Values{"title": "Duplicate", test.column: test.id})
			if !db.IsUniqueViolation(err) {
				t.Fatalf("expected a unique violation, got %v", err)
			}
		})
	}
}

func TestNewznabResolvesMoviesAtSearchTime(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)
	categories := []string{"01z00", "01a09"}
	imdb := addNewznabSpot(t, client, "Alternate name", "01", categories, []string{"imdb:tt0133093"}, 0)
	tmdb := addNewznabSpot(t, client, "Other name", "01", categories, []string{"tmdb_movie:603"}, 1)
	title := addNewznabSpot(t, client, "The.Matrix.1999.1080p", "01", categories, nil, 2)
	both := addNewznabSpot(t, client, "The Matrix (1999)", "01", categories, []string{"tmdb:603"}, 3)
	addNewznabSpot(t, client, "The Matrix 2021", "01", categories, nil, 4)
	addNewznabSpot(t, client, "The Wrong Matrix 1999", "01", categories, nil, 5)
	addNewznabSpot(t, client, "The Matrix 1999", "01", categories, []string{"imdb:tt9999999"}, 6)
	addNewznabSpot(t, client, "The Matrix 1999", "01", categories, []string{"tmdb:604", "imdb:tt0133093"}, 7)
	addNewznabSpot(t, client, "The Matrix 1999", "01", []string{"01z01"}, nil, 8)

	if _, err := db.Exec(client.Context(), `INSERT INTO movies (title, year, imdb_id, tmdb_id)
		VALUES ('The Matrix', 1999, 'tt0133093', 603), ('Other name', NULL, 'tt0123456', 604)`); err != nil {
		t.Fatal(err)
	}
	for _, params := range []url.Values{
		{"tmdbid": {"603"}}, {"imdbid": {"0133093"}}, {"imdbid": {"tt0133093"}, "tmdbid": {"603"}},
	} {
		feed := readNewznabFeed(t, client.Get(newznabURL("movie", user.APIKey, params)).AssertOK())
		assertMediaResults(t, feed, 4, imdb, tmdb, title, both)
	}
	page := readNewznabFeed(t, client.Get(newznabURL("movie", user.APIKey, url.Values{
		"tmdbid": {"603"}, "limit": {"1"}, "offset": {"2"},
	})).AssertOK())
	assertMediaResults(t, page, 4, title)
	filtered := readNewznabFeed(t, client.Get(newznabURL("movie", user.APIKey, url.Values{
		"tmdbid": {"603"}, "q": {"1080p"}, "cat": {"2040"},
	})).AssertOK())
	assertMediaResults(t, filtered, 1, title)
	for _, params := range []url.Values{
		{"imdbid": {"tt0123456"}}, {"imdbid": {"tt0133093"}, "tmdbid": {"605"}}, {"tmdbid": {"603"}, "cat": {"2050"}},
	} {
		feed := readNewznabFeed(t, client.Get(newznabURL("movie", user.APIKey, params)).AssertOK())
		assertMediaResults(t, feed, 0)
	}
}

func TestNewznabResolvesShowsAndAliasesBeforeEpisodeFiltering(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)
	ctx := client.Context()
	show, err := db.Table("tv_shows").InsertGetID(ctx, db.Values{
		"title": "Breaking Bad", "imdb_id": "tt0903747", "tmdb_id": 1396, "tvdb_id": 81189, "tvmaze_id": 169,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO tv_show_aliases (tv_show_id, title)
		VALUES (?, 'Heisenberg Show'), (?, 'BB'), (?, 'Day or Night')`, show, show, show); err != nil {
		t.Fatal(err)
	}

	tv := []string{"01z01", "01a09"}
	title := addNewznabSpot(t, client, "Breaking.Bad.S01E02", "01", tv, nil, 0)
	alias := addNewznabSpot(t, client, "Heisenberg Show Seizoen 1 Aflevering 2", "01", tv, nil, 1)
	imdb := addNewznabSpot(t, client, "Other title S01E02", "01", tv, []string{"imdb:tt0903747"}, 2)
	tmdb := addNewznabSpot(t, client, "Other title S01E02", "01", tv, []string{"tmdb_tv:1396"}, 3)
	literal := addNewznabSpot(t, client, "Day.or.Night.S01E02", "01", tv, nil, 4)
	addNewznabSpot(t, client, "Breaking Bad S01E03", "01", tv, []string{"tvdb:81189"}, 5)
	addNewznabSpot(t, client, "Heisenberg Show S01E02", "01", tv, []string{"tvmaze:999"}, 6)
	addNewznabSpot(t, client, "BB S01E02", "01", tv, nil, 7)
	addNewznabSpot(t, client, "Night S01E02", "01", tv, nil, 8)
	addNewznabSpot(t, client, "Anything S01E02", "01", tv, []string{"tmdb_movie:1396"}, 9)
	addNewznabSpot(t, client, "Breaking Bad S01E02", "01", []string{"01z00"}, nil, 10)
	for _, params := range []url.Values{
		{"tvdbid": {"81189"}}, {"tvmazeid": {"169"}}, {"tmdbid": {"1396"}},
		{"tvdbid": {"81189"}, "tvmazeid": {"169"}, "tmdbid": {"1396"}},
	} {
		params.Set("season", "1")
		params.Set("ep", "2")
		feed := readNewznabFeed(t, client.Get(newznabURL("tvsearch", user.APIKey, params)).AssertOK())
		assertMediaResults(t, feed, 5, title, alias, imdb, tmdb, literal)
	}
}

func TestNewznabExpandsMovieSearchAsMetadataBecomesAvailable(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)
	ctx := client.Context()
	movie := []string{"01z00"}
	direct := addNewznabSpot(t, client, "Original", "01", movie, []string{"tmdb:603"}, 0)
	linked := addNewznabSpot(t, client, "Alternate", "01", movie, []string{"imdb:tt0133093"}, 1)
	title := addNewznabSpot(t, client, "The.Matrix.1999", "01", movie, nil, 2)
	find := func() newznabFeed {
		t.Helper()
		return readNewznabFeed(t, client.Get(newznabURL("movie", user.APIKey, url.Values{"tmdbid": {"603"}})).AssertOK())
	}
	assertMediaResults(t, find(), 1, direct)
	if _, err := db.Exec(ctx, `INSERT INTO movies (title, imdb_id, tmdb_id) VALUES ('The Matrix', 'tt0133093', 603)`); err != nil {
		t.Fatal(err)
	}
	assertMediaResults(t, find(), 2, direct, linked)
	if _, err := db.Exec(ctx, `UPDATE movies SET year = 1999 WHERE tmdb_id = 603`); err != nil {
		t.Fatal(err)
	}
	assertMediaResults(t, find(), 3, direct, linked, title)
}

func assertMediaResults(t *testing.T, feed newznabFeed, total int64, want ...newznabSpot) {
	t.Helper()
	var got, ids []string
	for _, item := range feed.Channel.Items {
		got = append(got, item.GUID.ID)
	}
	for _, spot := range want {
		ids = append(ids, spot.publicID)
	}
	if feed.Channel.Page.Total != total || !slices.Equal(got, ids) {
		t.Fatalf("got %d matches %v, want %d matches %v", feed.Channel.Page.Total, got, total, ids)
	}
}
