package feature_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"app/database/factories"
	"app/downloads"
	"app/nntp"
	"app/nntp/nntptest"
	"app/services"
	"app/support/usenet"
	"app/tests"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
)

const mediaFixtureNZB = `<?xml version="1.0"?><nzb><file><segments><segment bytes="1" number="1">entry@example.test</segment></segments></file></nzb>`

func TestBrowserNZBEncodingsFallbackAndDeletion(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)
	ctx := client.Context()
	ids := []string{"nzb1@example.test", "nzb2@example.test"}
	const split = 54
	primary := tests.ServeBodies(t, map[string]string{ids[0]: mediaFixtureNZB[:split]})
	fallback := tests.ServeBodies(t, map[string]string{ids[0]: mediaFixtureNZB[:split], ids[1]: mediaFixtureNZB[split:]})
	service, _, root := installTestDownloads(t, client, primary, fallback)
	id, public := mediaSpot(t, ctx, "NZB encodings", ids, nil)
	url := "/spots/" + public + "/nzb"

	client.Get(url).AssertRedirectToRoute("login")
	encoded := client.ActingAs(&user).WithHeader("Accept-Encoding", "gzip").Get(url).
		AssertOK().
		AssertHeader("Vary", "Accept-Encoding").
		AssertHeader("Cache-Control", "private, no-store, no-transform").
		AssertHeader("Content-Type", "application/x-nzb").
		AssertHeader("Content-Encoding", "gzip").
		AssertHeaderContains("Content-Disposition", ".nzb")
	cachedPath := singleMediaFile(t, root, "nzb", public, ".nzb.gz")
	cached, err := os.ReadFile(cachedPath)
	if err != nil {
		t.Fatal(err)
	}
	if encoded.Body != string(cached) {
		t.Fatal("gzip response differed from the stored bytes")
	}
	encoded.AssertHeader("Content-Length", strconv.Itoa(len(cached)))
	reader, err := gzip.NewReader(bytes.NewReader(cached))
	if err != nil {
		t.Fatal(err)
	}
	xml, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil || string(xml) != mediaFixtureNZB {
		t.Fatalf("cached XML = %q, err = %v", xml, err)
	}

	for _, encoding := range []string{"", "gzip;q=0", "gzip;q=0.25, identity;q=1"} {
		response := client.ActingAs(&user).WithHeader("Accept-Encoding", encoding).Get(url).
			AssertOK().AssertHeaderMissing("Content-Encoding").AssertHeaderMissing("Content-Length").
			AssertHeader("Cache-Control", "private, no-store, no-transform").
			AssertHeader("Vary", "Accept-Encoding")
		if response.Body != mediaFixtureNZB {
			t.Fatalf("unexpected identity response for %q: %q", encoding, response.Body)
		}
	}
	client.ActingAs(&user).WithHeader("Accept-Encoding", "gzip;q=0, identity;q=0").Get(url).
		AssertStatus(http.StatusNotAcceptable).AssertHeader("Vary", "Accept-Encoding")
	client.AssertDatabaseCount("user_downloads", 1)
	client.AssertDatabaseHas("user_downloads", db.Values{"spot_id": id, "user_id": user.ID})
	if !slices.Equal(primary.Requests(), ids) || !slices.Equal(fallback.Requests(), ids) {
		t.Fatalf("expected one ordered provider attempt each, got %v and %v", primary.Requests(), fallback.Requests())
	}

	// Alter the gzip CRC without changing its stored length. Identity decoding
	// can detect the failure before sending any XML and replace the entry.
	cached[len(cached)-8] ^= 1
	if err := os.WriteFile(cachedPath, cached, 0600); err != nil {
		t.Fatal(err)
	}
	if got := client.ActingAs(&user).Get(url).AssertOK().Body; got != mediaFixtureNZB {
		t.Fatalf("recovered XML = %q", got)
	}
	if requests := fallback.Requests(); !slices.Equal(requests, append(slices.Clone(ids), ids...)) {
		t.Fatalf("damaged cache did not trigger a retry: %v", requests)
	}

	if _, err := db.Exec(ctx, "DELETE FROM spots WHERE id = ?", id); err != nil {
		t.Fatal(err)
	}
	client.AssertDatabaseCount("user_downloads", 0)
	// Simulate missed post-commit eviction by deliberately leaving the file.
	client.ActingAs(&user).WithHeader("Accept-Encoding", "gzip").Get(url).AssertNotFound()
	result, err := service.PruneCache(ctx)
	if err != nil || result.NZB != 1 {
		t.Fatalf("orphan cache prune = %+v, %v", result, err)
	}
	if _, err := os.Stat(cachedPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan file still present: %v", err)
	}
}

func TestBrowserImageCacheAndPlaceholder(t *testing.T) {
	for _, tc := range []struct {
		name, days, cacheControl string
	}{
		{"default", "", "private, max-age=2592000, must-revalidate"},
		{"one week", "7", "private, max-age=604800, must-revalidate"},
		{"disabled", "0", "private, no-store"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := tests.New(t, laraveltest.Env(map[string]string{"CACHE_IMAGE_BROWSER_DAYS": tc.days}))
			checkBrowserImageCache(t, client, tc.cacheControl)
		})
	}
}

func checkBrowserImageCache(t *testing.T, client *laraveltest.Client, cacheControl string) {
	t.Helper()
	ctx := client.Context()
	user := client.Create(factories.User)

	id := "image@example.test"
	var imageData bytes.Buffer
	if err := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	primary := tests.ServeBodies(t, map[string]string{
		id: "Content-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString(imageData.Bytes()),
	})
	service, _, root := installTestDownloads(t, client, primary, nil)
	_, public := mediaSpot(t, ctx, "Cover", []string{"nzb@example.test"}, []string{id})
	_, noImage := mediaSpot(t, ctx, "No cover", []string{"nzb@example.test"}, nil)

	url := "/spots/" + public + "/image"
	client.Get(url).AssertRedirectToRoute("login")
	var body string
	for range 2 {
		response := client.ActingAs(&user).Get(url).AssertOK().AssertHeader("Content-Type", "image/png").
			AssertHeader("Cache-Control", cacheControl)
		got, err := png.Decode(strings.NewReader(response.Body))
		if err != nil || got.Bounds().Size() != image.Pt(2, 2) {
			t.Fatalf("expected a 2x2 PNG, %v", err)
		}
		if body != "" && response.Body != body {
			t.Fatal("cache hit changed the image bytes")
		}
		body = response.Body
	}
	cachedPath := singleMediaFile(t, root, "images", public, ".png")
	stored, err := os.ReadFile(cachedPath)
	if err != nil || string(stored) != body {
		t.Fatalf("image was not cached natively: %v", err)
	}
	if got := primary.Requests(); !slices.Equal(got, []string{id}) {
		t.Fatalf("image provider requests = %v", got)
	}

	client.ActingAs(&user).Get("/spots/"+noImage+"/image").AssertOK().
		AssertHeader("Content-Type", "image/svg+xml").AssertHeader("Cache-Control", "private, no-store").
		AssertSee("No image available")

	if err := service.Evict(public); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cachedPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("evicted image still present: %v", err)
	}
}

func TestSmallCoverIsOptimizedWithoutResizing(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	user := client.Create(factories.User)
	src := image.NewRGBA(image.Rect(0, 0, 32, 16))
	var original, optimized bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.NoCompression}
	if err := encoder.Encode(&original, src); err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(&optimized, src); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "cover.png"), optimized.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	const script = `#!/bin/sh
for path do :; done
echo run >> "${0%/*}/runs"
/bin/cat "${0%/*}/cover.png" > "$path"
`
	if err := os.WriteFile(filepath.Join(dir, "optipng"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	const id = "small@example.test"
	server := tests.ServeBodies(t, map[string]string{
		id: "Content-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString(original.Bytes()),
	})
	_, _, root := installTestDownloads(t, client, server, nil)
	_, public := mediaSpot(t, ctx, "Small cover", []string{"nzb@example.test"}, []string{id})
	url := "/spots/" + public + "/image"
	for i := range 2 {
		for range 2 {
			got := client.ActingAs(&user).Get(url).AssertOK().AssertHeader("Content-Type", "image/png")
			if got.Body != optimized.String() {
				t.Fatal("expected the smaller 32x16 PNG")
			}
		}
		path := singleMediaFile(t, root, "images", public, ".png")
		stored, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(stored, optimized.Bytes()) {
			t.Fatal("optimized PNG was not cached")
		}
		if i == 0 {
			// Simulate a cache entry from before small covers were optimized.
			if err := os.WriteFile(path, original.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	runs, err := os.ReadFile(filepath.Join(dir, "runs"))
	if err != nil || string(runs) != "run\nrun\n" || len(server.Requests()) != 1 {
		t.Fatalf("optimizer runs %q, provider requests %v, %v", runs, server.Requests(), err)
	}
}

func TestLargeCoverIsResizedOnDownloadAndCacheHit(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	user := client.Create(factories.User)
	var original bytes.Buffer
	if err := png.Encode(&original, image.NewRGBA(image.Rect(0, 0, 600, 1200))); err != nil {
		t.Fatal(err)
	}
	const id = "large@example.test"
	server := tests.ServeBodies(t, map[string]string{
		id: "Content-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString(original.Bytes()),
	})
	service, _, root := installTestDownloads(t, client, server, nil)
	_, public := mediaSpot(t, ctx, "Large cover", []string{"nzb@example.test"}, []string{id})
	url := "/spots/" + public + "/image"
	checkCover := func() string {
		t.Helper()
		response := client.ActingAs(&user).Get(url).AssertOK().AssertHeader("Content-Type", "image/png")
		path := singleMediaFile(t, root, "images", public, ".png")
		stored, err := os.ReadFile(path)
		if err != nil || string(stored) != response.Body || len(stored) >= original.Len() {
			t.Fatalf("expected the smaller cached file to match the response, %v", err)
		}
		got, err := png.Decode(bytes.NewReader(stored))
		if err != nil || got.Bounds().Size() != image.Pt(400, 800) {
			t.Fatalf("expected a 400x800 PNG, %v", err)
		}
		return path
	}
	path := checkCover()
	for _, prune := range []bool{false, true} {
		if err := os.WriteFile(path, original.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		modified := date.Now(ctx).Add(-time.Hour).Truncate(time.Second)
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
		if prune {
			result, err := service.PruneCache(ctx)
			if err != nil || result.Images != 0 {
				t.Fatalf("pruning a valid cover: %+v, %v", result, err)
			}
			info, err := os.Stat(path)
			if err != nil || info.Size() >= int64(original.Len()) {
				t.Fatal("pruning did not resize the old cover")
			}
		}
		checkCover()
		info, err := os.Stat(path)
		if err != nil || !info.ModTime().Equal(modified) {
			t.Fatal("resizing reset the cache retention period")
		}
	}
	if got := server.Requests(); !slices.Equal(got, []string{id}) {
		t.Fatalf("unexpected cover requests: %v", got)
	}
}

func TestDownloadFailureAndHistoryRetention(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	user := client.Create(factories.User)
	primary := tests.ServeBodies(t, map[string]string{"good@example.test": mediaFixtureNZB})
	service, _, _ := installTestDownloads(t, client, primary, nil)
	old, public := mediaSpot(t, ctx, "Old download", []string{"good@example.test"}, nil)
	recent, _ := mediaSpot(t, ctx, "Recent download", []string{"good@example.test"}, nil)
	_, unavailable := mediaSpot(t, ctx, "Available later", []string{"missing@example.test"}, nil)

	client.ActingAs(&user).Get("/spots/" + public + "/nzb").AssertOK()
	_, err := db.Exec(ctx, "UPDATE user_downloads SET downloaded_at = ? WHERE spot_id = ?", date.Now(ctx).Add(-40*24*time.Hour), old)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, "INSERT INTO user_downloads (spot_id, user_id, downloaded_at) VALUES (?, ?, ?)", recent, user.ID, date.Now(ctx))
	if err != nil {
		t.Fatal(err)
	}

	client.ActingAs(&user).Get("/spots/" + unavailable + "/nzb").AssertStatus(http.StatusServiceUnavailable)
	client.AssertDatabaseCount("user_downloads", 2)
	client.AssertDatabaseHas("download_failures", db.Values{"attempts": 1})
	deleted, err := service.PruneHistory(ctx)
	if err != nil || deleted != 1 {
		t.Fatalf("pruned history = %d, %v", deleted, err)
	}
	client.AssertDatabaseMissing("user_downloads", db.Values{"spot_id": old})
	client.AssertDatabaseHas("user_downloads", db.Values{"spot_id": recent, "user_id": user.ID})
}

func TestPrecacheSkipsAlreadyRunningCommand(t *testing.T) {
	client := tests.New(t)
	primary := tests.ServeBodies(t, nil)
	service, manager, _ := installTestDownloads(t, client, primary, nil)
	lock, err := manager.AcquireCommand(client.Context(), usenet.Precache)
	if err != nil {
		t.Fatal(err)
	}

	_, err = service.Precache(client.Context(), downloads.PrecacheOptions{})
	if !errors.Is(err, usenet.ErrBusy) || len(primary.Requests()) != 0 {
		t.Fatalf("busy precache returned %v after provider requests %v", err, primary.Requests())
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Precache(client.Context(), downloads.PrecacheOptions{}); err != nil {
		t.Fatal(err)
	}
}

func installTestDownloads(t *testing.T, client *laraveltest.Client, primary, fallback *tests.BodyServer) (*downloads.Service, *usenet.Manager, string) {
	t.Helper()
	root := t.TempDir()
	provider := func(server *tests.BodyServer) usenet.Provider {
		if server == nil {
			return usenet.Provider{}
		}
		return usenet.Provider{NNTP: nntp.Config{
			Address: server.Address, ConnectTimeout: time.Second, ReadTimeout: time.Second, WriteTimeout: time.Second,
		}}
	}
	manager := usenet.New(db.From(client.Context()).Pool(), usenet.Config{
		Primary: provider(primary), Fallback: provider(fallback), Connections: 4, WebConnections: 2,
	})
	t.Cleanup(manager.Close)
	service := downloads.New(downloads.Config{Root: root, HistoryRetention: 30 * 24 * time.Hour}, manager, nil)
	services.From(client.Context()).Downloads = service
	return service, manager, root
}

func mediaSpot(t *testing.T, ctx context.Context, title string, nzb, images []string) (int64, string) {
	t.Helper()
	var id int64
	var public string
	err := db.From(ctx).QueryRowContext(ctx, `
		INSERT INTO spots (
			message_id, title, spot_posted_at, category_code, nzb_segments, image_segments, enrichment_state, enriched_at
		) VALUES ($1, $2, now(), '01', $3::jsonb, $4::jsonb, 'enriched', now())
		RETURNING id, public_id::text`,
		strings.ReplaceAll(title, " ", "-")+"@example.test", title,
		db.NewJSON(append([]string{}, nzb...)), db.NewJSON(append([]string{}, images...)),
	).Scan(&id, &public)
	if err != nil {
		t.Fatal(err)
	}
	return id, public
}

func singleMediaFile(t *testing.T, root, directory, publicID, extension string) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root, directory, "?", "?", "*"))
	want := filepath.Join(root, directory, publicID[34:35], publicID[35:], publicID+extension)
	if err != nil || len(files) != 1 || files[0] != want {
		t.Fatalf("expected only %s, got %v, %v", want, files, err)
	}
	return want
}

func TestPrecacheUsesSpotUUIDAndNativeJPEG(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	var cover bytes.Buffer
	if err := jpeg.Encode(&cover, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	server := tests.ServeBodies(t, map[string]string{
		"cover@example.test": "Content-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString(cover.Bytes()),
		"nzb@example.test":   mediaFixtureNZB,
	})
	service, _, root := installTestDownloads(t, client, server, nil)
	_, public := mediaSpot(t, ctx, "JPEG", []string{"nzb@example.test"}, []string{"cover@example.test"})
	counts, err := service.Precache(ctx, downloads.PrecacheOptions{})
	if err != nil || counts.Images.Cached != 1 || counts.NZB.Cached != 1 {
		t.Fatalf("precache = %+v, %v", counts, err)
	}
	jpg := singleMediaFile(t, root, "images", public, ".jpg")
	nzb := singleMediaFile(t, root, "nzb", public, ".nzb.gz")
	got, err := service.Image(ctx, public)
	if err != nil || got.ContentType != "image/jpeg" || len(server.Requests()) != 2 {
		t.Fatalf("cached JPEG = %s, requests = %v, err = %v", got.ContentType, server.Requests(), err)
	}
	small, err := jpeg.DecodeConfig(bytes.NewReader(got.Data))
	if err != nil || small.Width != 2 || small.Height != 2 {
		t.Fatalf("expected a 2x2 cached JPEG, %v", err)
	}
	cover.Reset()
	if err := jpeg.Encode(&cover, image.NewRGBA(image.Rect(0, 0, 1200, 600)), nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jpg, cover.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Precache(ctx, downloads.PrecacheOptions{Type: "images"}); err != nil {
		t.Fatal(err)
	}
	stored, err := os.ReadFile(jpg)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(stored))
	if err != nil || cfg.Width != 800 || cfg.Height != 400 || len(server.Requests()) != 2 {
		t.Fatalf("expected precache to resize the existing JPEG locally, got %dx%d, %v", cfg.Width, cfg.Height, err)
	}

	if err := service.Evict(public); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{jpg, nzb} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("evicted file %q still present: %v", path, err)
		}
	}
}

func TestPrecacheCoalescesWithConcurrentDownloads(t *testing.T) {
	client := tests.Committed(t)
	ctx := client.Context()
	id := "concurrent@example.test"
	primary := tests.ServeBodies(t, map[string]string{id: mediaFixtureNZB})
	service, manager, root := installTestDownloads(t, client, primary, nil)
	_, public := mediaSpot(t, ctx, "Concurrent media", []string{id}, nil)

	// A second service simulates another process sharing only the cache volume.
	other := downloads.New(downloads.Config{Root: root}, manager, nil)
	done := make(chan error, 5)
	start := make(chan struct{})
	for i := range cap(done) {
		go func() {
			<-start
			if i == 0 {
				counts, err := service.Precache(ctx, downloads.PrecacheOptions{Type: "nzb", BatchSize: 1})
				if err == nil && counts.NZB.Cached+counts.NZB.Skipped != 1 {
					err = errors.New("precache did not consider the spot")
				}
				done <- err
				return
			}
			delivery, err := other.Download(ctx, public, 0, "gzip")
			if err == nil {
				delivery.Close()
			}
			done <- err
		}()
	}
	close(start)
	for range cap(done) {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if got := primary.Requests(); !slices.Equal(got, []string{id}) {
		t.Fatalf("concurrent cache misses fetched %v, want one BODY", got)
	}
	singleMediaFile(t, root, "nzb", public, ".nzb.gz")
}

func TestCachePruneChecksGzipIntegrityAndAge(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	ids := []string{"prune-bad@example.test", "prune-old@example.test"}
	primary := tests.ServeBodies(t, map[string]string{ids[0]: mediaFixtureNZB, ids[1]: mediaFixtureNZB})
	_, manager, root := installTestDownloads(t, client, primary, nil)
	service := downloads.New(downloads.Config{Root: root, NZBRetention: 24 * time.Hour}, manager, nil)
	paths := make([]string, 0, len(ids))

	for i, id := range ids {
		_, public := mediaSpot(t, ctx, "Prune "+strconv.Itoa(i), []string{id}, nil)
		delivery, err := service.Download(ctx, public, 0, "gzip")
		if err != nil {
			t.Fatal(err)
		}
		delivery.Close()
		paths = append(paths, filepath.Join(root, "nzb", public[34:35], public[35:], public+".nzb.gz"))
	}

	compressed, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	compressed[len(compressed)-8] ^= 1
	if err := os.WriteFile(paths[0], compressed, 0600); err != nil {
		t.Fatal(err)
	}
	age := date.Now(ctx).Add(-48 * time.Hour)
	if err := os.Chtimes(paths[1], age, age); err != nil {
		t.Fatal(err)
	}
	result, err := service.PruneCache(ctx)
	if err != nil || result.NZB != 2 {
		t.Fatalf("pruned NZB count = %d, err = %v", result.NZB, err)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("prune left cache file %q: %v", path, err)
		}
	}
}

func bodyReply(id, body string) string {
	return "222 0 <" + id + "> Body\r\n" + body + "\r\n.\r\n"
}

func TestDownloadReplacesAConnectionTheProviderClosed(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)
	body := func(id string) nntptest.Step {
		return nntptest.Step{Command: "BODY <" + id + ">", Reply: []string{bodyReply(id, mediaFixtureNZB)}}
	}
	// Each connection closes after one reply, while the pool still considers it usable.
	address := nntptest.Listen(t, nil,
		[]nntptest.Step{greeting(), body("one@example.test")},
		[]nntptest.Step{greeting(), body("two@example.test")},
	)
	installTestDownloads(t, client, &tests.BodyServer{Address: address}, nil)
	for _, name := range []string{"one", "two"} {
		_, public := mediaSpot(t, client.Context(), name, []string{name + "@example.test"}, nil)
		client.ActingAs(&user).Get("/spots/" + public + "/nzb").AssertOK()
	}
}

func TestImageFailuresCoolDownAndDamagedFilesAreReplaced(t *testing.T) {
	client := tests.New(t)
	client.Freeze()
	ctx := client.Context()
	user := client.Create(factories.User)
	var imageData bytes.Buffer
	if err := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	const id = "cover@example.test"
	var available atomic.Bool
	var requests atomic.Int64
	address := nntptest.Serve(t, func(command string) string {
		if !strings.HasPrefix(command, "BODY ") {
			return ""
		}
		requests.Add(1)
		if !available.Load() {
			return "430 No such article\r\n"
		}
		return bodyReply(id, "Content-Transfer-Encoding: base64\r\n\r\n"+base64.StdEncoding.EncodeToString(imageData.Bytes()))
	})
	_, _, root := installTestDownloads(t, client, &tests.BodyServer{Address: address}, nil)
	_, public := mediaSpot(t, ctx, "Cover", []string{"nzb@example.test"}, []string{id})
	url := "/spots/" + public + "/image"

	for range 3 {
		client.ActingAs(&user).Get(url).AssertOK().AssertHeader("Content-Type", "image/svg+xml")
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("unavailable image was requested %d times", got)
	}
	available.Store(true)
	client.Travel(5 * time.Minute)
	healthy := client.ActingAs(&user).Get(url).AssertOK().AssertHeader("Content-Type", "image/png")

	path := singleMediaFile(t, root, "images", public, ".png")
	damaged := bytes.Clone(imageData.Bytes())
	damaged[len(damaged)/2] ^= 1
	if err := os.WriteFile(path, damaged, 0600); err != nil {
		t.Fatal(err)
	}
	if got := client.ActingAs(&user).Get(url).AssertOK(); got.Body != healthy.Body {
		t.Fatal("damaged image was served from the cache")
	}
	if got := requests.Load(); got != 3 {
		t.Fatalf("image requests = %d, want 3", got)
	}
}
