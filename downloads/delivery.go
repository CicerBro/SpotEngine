package downloads

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"app/support/usenet"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/web"
)

type Delivery struct {
	ctx       context.Context
	service   *Service
	entry     *cacheEntry
	expanded  *expandedNZB
	prefix    []byte
	publicID  string
	userID    int64
	spotID    int64
	filename  string
	closeOnce sync.Once
}

func (s *Service) Download(ctx context.Context, publicID string, userID int64, acceptEncoding string) (_ *Delivery, err error) {
	gzip, err := negotiateEncoding(acceptEncoding)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil && !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			countFailure(ctx)
		}
	}()

	spot, err := s.lookup(ctx, publicID)
	if err != nil {
		return nil, err
	}
	source := s.source(usenet.Web)
	defer source.close()

	delivery := &Delivery{
		ctx: ctx, service: s, publicID: spot.PublicID, spotID: spot.ID, userID: userID,
		filename: attachmentName(spot.Title),
	}
	var prepare func(*cacheEntry) error
	if !gzip {
		prepare = delivery.prepareIdentity
	}
	entry, _, err := s.openMedia(ctx, spot, nzbKind, source.fetch, prepare)
	if err != nil {
		if errors.Is(err, ErrUnavailable) {
			if visibility := s.checkVisible(ctx, spot, nzbKind); visibility != nil {
				return nil, visibility
			}
		}
		return nil, err
	}
	delivery.entry = entry
	if err := s.checkVisible(ctx, spot, nzbKind); err != nil {
		delivery.Close()
		return nil, err
	}
	if request, ok := ctx.(*web.Request); ok {
		request.AfterResponse(delivery.Close)
	}
	return delivery, nil
}

// Respond downloads the NZB for the user or reports why it could not.
func (s *Service) Respond(r *web.Request, publicID string, userID int64) *web.Response {
	delivery, err := s.Download(r, publicID, userID, strings.Join(r.Header.Values("Accept-Encoding"), ","))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return web.Abort(http.StatusNotFound)
	case errors.Is(err, ErrNotAcceptable):
		return web.Abort(http.StatusNotAcceptable).WithHeader("Vary", "Accept-Encoding")
	case errors.Is(err, ErrUnavailable):
		return web.Abort(http.StatusServiceUnavailable)
	case err != nil:
		return web.Fail(err)
	}
	return delivery.Response()
}

func (d *Delivery) prepareIdentity(entry *cacheEntry) error {
	reader, err := openExpanded(entry)
	if err != nil {
		return err
	}
	// Delay headers until the first block decodes so a damaged entry can still
	// be fetched again. The rest of the response decompresses on demand.
	prefix, err := io.ReadAll(io.LimitReader(reader, 32<<10))
	if err != nil {
		_ = reader.gzip.Close()
		return err
	}
	d.expanded, d.prefix = reader, prefix
	return nil
}

func (d *Delivery) Close() {
	d.closeOnce.Do(func() {
		if d.expanded != nil {
			_ = d.expanded.gzip.Close()
		}
		_ = d.entry.file.Close()
	})
}

func (d *Delivery) Response() *web.Response {
	response := web.StreamDownload(d.filename, d.stream).
		WithHeader("Content-Type", "application/x-nzb").
		WithHeader("Vary", "Accept-Encoding").
		WithHeader("Cache-Control", "private, no-store, no-transform").
		WithHeader("X-Content-Type-Options", "nosniff")
	if d.expanded == nil {
		response.WithHeader("Content-Encoding", "gzip").
			WithHeader("Content-Length", strconv.FormatInt(d.entry.info.Size(), 10))
	}
	return response
}

func (d *Delivery) stream(out io.Writer) error {
	defer d.Close()
	var err error
	if d.expanded != nil {
		_, err = io.Copy(out, io.MultiReader(bytes.NewReader(d.prefix), d.expanded))
	} else {
		_, err = io.CopyN(out, d.entry.file, d.entry.info.Size())
		if errors.Is(err, io.EOF) {
			err = errCorrupt
		}
	}
	if err != nil {
		if errors.Is(err, errCorrupt) {
			d.evictDamaged()
			if d.ctx.Err() == nil {
				countFailure(d.ctx)
			}
			return errCorrupt
		}
		if d.ctx.Err() == nil {
			countFailure(d.ctx)
		}
		return fmt.Errorf("stream NZB: %w", err)
	}

	if d.userID > 0 && d.ctx.Err() == nil {
		if err := recordDownload(d.ctx, d.userID, d.spotID); err != nil {
			slog.ErrorContext(d.ctx, "Could not record completed NZB download")
			countFailure(d.ctx)
		}
	}
	return nil
}

func (d *Delivery) evictDamaged() {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(d.ctx), time.Second)
	defer cancel()
	path := d.entry.file.Name()
	unlock, err := d.service.cache.lock(ctx, d.publicID, true)
	if err != nil {
		return
	}
	defer unlock()
	info, err := os.Lstat(path)
	if err == nil && os.SameFile(info, d.entry.info) {
		_ = removeFile(path)
	}
}

func recordDownload(ctx context.Context, userID, spotID int64) error {
	_, err := db.Exec(ctx, `
		INSERT INTO user_downloads (user_id, spot_id, downloaded_at)
		SELECT ?, id, ? FROM spots WHERE id = ? FOR KEY SHARE
		ON CONFLICT (user_id, spot_id) DO UPDATE
		SET downloaded_at = GREATEST(user_downloads.downloaded_at, EXCLUDED.downloaded_at)
	`, userID, date.Now(ctx), spotID)
	return err
}

func countFailure(ctx context.Context) {
	_, err := db.Exec(ctx, `
		INSERT INTO download_failures (day, attempts) VALUES (?, 1)
		ON CONFLICT (day) DO UPDATE SET attempts = download_failures.attempts + 1
	`, date.Now(ctx).UTC().Format(time.DateOnly))
	if err != nil && ctx.Err() == nil {
		slog.ErrorContext(ctx, "Could not record NZB download failure")
	}
}

func attachmentName(title string) string {
	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, title)
	name = strings.Trim(name, ". ")
	if len(name) > 160 {
		end := 0
		for i := range name {
			if i > 160 {
				break
			}
			end = i
		}
		name = name[:end]
	}
	if name == "" {
		name = "spot"
	}
	return name + ".nzb"
}

func negotiateEncoding(header string) (bool, error) {
	weights := make(map[string]int, 3)
	for item := range strings.SplitSeq(header, ",") {
		coding, weight, hasWeight := strings.Cut(item, ";")
		coding = strings.ToLower(strings.TrimSpace(coding))
		if coding != "gzip" && coding != "identity" && coding != "*" {
			continue
		}
		q := 1000
		if hasWeight {
			name, raw, ok := strings.Cut(weight, "=")
			q = 0
			if ok && strings.EqualFold(strings.TrimSpace(name), "q") {
				q = quality(strings.TrimSpace(raw))
			}
		}
		weights[coding] = max(weights[coding], q)
	}

	gzip, found := weights["gzip"]
	if !found {
		gzip = weights["*"]
	}
	identity, found := weights["identity"]
	if !found {
		identity = 1000
		if wildcard, hasWildcard := weights["*"]; hasWildcard && wildcard == 0 {
			identity = 0
		}
	}
	if gzip > 0 && gzip >= identity {
		return true, nil
	}
	if identity > 0 {
		return false, nil
	}
	return false, ErrNotAcceptable
}

func quality(raw string) int {
	whole, fraction, _ := strings.Cut(raw, ".")
	if (whole != "0" && whole != "1") || len(fraction) > 3 {
		return 0
	}
	for i := range len(fraction) {
		if fraction[i] < '0' || fraction[i] > '9' || (whole == "1" && fraction[i] != '0') {
			return 0
		}
	}
	if whole == "1" {
		return 1000
	}
	fraction += strings.Repeat("0", 3-len(fraction))
	q, _ := strconv.Atoi(fraction)
	return q
}
