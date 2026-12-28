package downloads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"app/spotnet/media"
	"app/spots"
	"app/support/settings"
	"app/support/usenet"

	"go.laravel.com/date"
	"go.laravel.com/db"
)

type PruneResult struct {
	NZB    int64
	Images int64
}

func retention(days *int, fallback time.Duration) time.Duration {
	if days == nil {
		return fallback
	}
	return time.Duration(*days) * 24 * time.Hour
}

func (s *Service) PruneCache(ctx context.Context) (PruneResult, error) {
	overrides, err := settings.Load(ctx)
	if err != nil {
		return PruneResult{}, err
	}
	now := date.Now(ctx)
	nzbs, err := s.pruneKind(ctx, nzbKind, now, retention(overrides.NZBDays, s.config.NZBRetention))
	images, imageErr := s.pruneKind(ctx, imageKind, now, retention(overrides.ImageDays, s.config.ImageRetention))
	return PruneResult{NZB: nzbs, Images: images}, errors.Join(err, imageErr, s.cache.pruneLocks(ctx))
}

// A process that exits abruptly releases its flock but may leave a file behind.
func (c fileCache) pruneLocks(ctx context.Context) error {
	files, err := os.ReadDir(filepath.Join(c.root, ".locks"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, file := range files {
		id, ok := strings.CutSuffix(file.Name(), ".lock")
		if !ok || !validCacheID(id) || !file.Type().IsRegular() {
			continue
		}
		unlock, err := c.lock(ctx, id, false)
		if errors.Is(err, errLocked) {
			continue
		}
		if err != nil {
			return err
		}
		unlock()
	}
	return nil
}

func (s *Service) pruneKind(ctx context.Context, kind mediaKind, now time.Time, retention time.Duration) (int64, error) {
	var deleted int64
	root := filepath.Join(s.cache.root, string(kind))
	err := filepath.WalkDir(root, func(path string, file fs.DirEntry, walkErr error) error {
		if errors.Is(walkErr, fs.ErrNotExist) {
			return nil
		}
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if file.IsDir() {
			return nil
		}
		base := file.Name()
		if strings.HasPrefix(base, ".media-") {
			info, err := file.Info()
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if info.ModTime().Before(now.Add(-24 * time.Hour)) {
				return removeFile(path)
			}
			return nil
		}
		for _, format := range kind.formats() {
			publicID, ok := strings.CutSuffix(base, format.extension)
			if !ok || !validCacheID(publicID) {
				continue
			}
			removed, err := s.pruneEntry(ctx, path, publicID, kind, now, retention)
			if removed {
				deleted++
			}
			return err
		}
		return nil
	})
	if err != nil {
		err = fmt.Errorf("prune %s cache: %w", string(kind), err)
	}
	return deleted, err
}

func (s *Service) pruneEntry(ctx context.Context, path, publicID string, kind mediaKind, now time.Time, retention time.Duration) (bool, error) {
	unlock, err := s.cache.lock(ctx, publicID, false)
	if errors.Is(err, errLocked) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer unlock()

	compressed, expanded := s.limits(kind)
	entry, err := openEntry(path, compressed, expanded, kind)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if errors.Is(err, errCorrupt) {
		return pruneFile(path)
	}
	if err != nil {
		return false, err
	}
	defer entry.file.Close()

	if retention > 0 && entry.info.ModTime().Before(now.Add(-retention)) {
		return pruneFile(path)
	}
	if filepath.Dir(path) != filepath.Dir(s.cache.base(publicID, kind)) {
		return pruneFile(path)
	}
	spot, err := spots.ByPublicID(ctx, db.From(ctx), publicID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && len(segmentsFor(spot, kind)) == 0) {
		return pruneFile(path)
	}
	if err != nil {
		return false, err
	}

	if kind == imageKind {
		_, err = s.readImage(ctx, spot, entry, true)
		if err != nil && !errors.Is(err, errCorrupt) {
			return false, err
		}
	} else {
		err = checkNZB(entry)
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		return pruneFile(path)
	}
	return false, nil
}

func pruneFile(path string) (bool, error) {
	err := removeFile(path)
	return err == nil, err
}

func checkNZB(entry *cacheEntry) error {
	reader, err := openExpanded(entry)
	if err != nil {
		return err
	}
	defer reader.gzip.Close()
	return media.ValidateNZBReader(reader)
}

func (s *Service) PruneHistory(ctx context.Context) (int64, error) {
	overrides, err := settings.Load(ctx)
	if err != nil {
		return 0, err
	}
	history := retention(overrides.DownloadDays, s.config.HistoryRetention)
	now := date.Now(ctx)
	var deleted int64
	err = db.Transaction(ctx, func(ctx context.Context) error {
		if history > 0 {
			result, err := db.Exec(ctx, "DELETE FROM user_downloads WHERE downloaded_at < ?", now.Add(-history))
			if err != nil {
				return err
			}
			deleted, err = result.RowsAffected()
			if err != nil {
				return err
			}
		}
		_, err := db.Exec(ctx, "DELETE FROM download_failures WHERE day < ?", now.UTC().AddDate(0, 0, -90).Format(time.DateOnly))
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("prune download history: %w", err)
	}
	return deleted, nil
}

type PrecacheOptions struct {
	Type      string
	BatchSize int
	Limit     int
}

type MediaCounts struct {
	Cached  int64
	Skipped int64
	Failed  int64
}

type PrecacheResult struct {
	NZB    MediaCounts
	Images MediaCounts
}

func (s *Service) Precache(ctx context.Context, options PrecacheOptions) (_ PrecacheResult, err error) {
	if options.Type == "" {
		options.Type = "both"
	}
	if options.BatchSize == 0 {
		options.BatchSize = 100
	}
	if options.Type != "both" && options.Type != "nzb" && options.Type != "images" {
		return PrecacheResult{}, errors.New("precache type must be nzb, images or both")
	}
	if options.BatchSize < 1 || options.BatchSize > 1_000 || options.Limit < 0 {
		return PrecacheResult{}, errors.New("precache requires a batch size of 1 to 1000 and a nonnegative limit")
	}
	if s.pools == nil || (s.pools.Primary() == "" && s.pools.Fallback() == "") {
		return PrecacheResult{}, errors.New("precache requires a configured NNTP provider")
	}
	session, err := s.pools.AcquireCommand(ctx, usenet.Precache)
	if err != nil {
		return PrecacheResult{}, err
	}
	defer func() { err = errors.Join(err, session.Close()) }()

	var result PrecacheResult
	ctx = session.Context()
	if options.Type != "images" {
		result.NZB, err = s.precacheKind(ctx, session.Conn(), nzbKind, options)
	}
	if err == nil && options.Type != "nzb" {
		result.Images, err = s.precacheKind(ctx, session.Conn(), imageKind, options)
	}
	return result, err
}

func (s *Service) precacheKind(ctx context.Context, conn *sql.Conn, kind mediaKind, options PrecacheOptions) (MediaCounts, error) {
	var counts MediaCounts
	var cursor spots.Spot
	processed := 0
	for {
		if err := context.Cause(ctx); err != nil {
			return counts, err
		}
		size := options.BatchSize
		if options.Limit > 0 {
			size = min(size, options.Limit-processed)
			if size <= 0 {
				return counts, nil
			}
		}
		candidates, err := precacheCandidates(ctx, conn, kind, cursor, size)
		if err != nil {
			return counts, fmt.Errorf("read %s precache candidates: %w", string(kind), err)
		}
		if len(candidates) == 0 {
			return counts, nil
		}

		batchCounts, err := s.precacheBatch(ctx, kind, candidates)
		counts.Cached += batchCounts.Cached
		counts.Skipped += batchCounts.Skipped
		counts.Failed += batchCounts.Failed
		if err != nil || len(candidates) < size {
			return counts, err
		}
		cursor = candidates[len(candidates)-1]
		processed += len(candidates)
	}
}

func precacheCandidates(ctx context.Context, conn *sql.Conn, kind mediaKind, cursor spots.Spot, limit int) ([]spots.Spot, error) {
	column := segmentsColumn(kind)
	before := cursor.PostedAt
	if cursor.ID == 0 {
		before = time.Date(9999, time.December, 31, 0, 0, 0, 0, time.UTC)
	}
	rows, err := conn.QueryContext(ctx, `
		SELECT id, public_id::text, spot_posted_at, `+column+`
		FROM spots
		WHERE enrichment_state = 'enriched' AND `+column+` != '[]'::jsonb
			AND (spot_posted_at, id) < ($1, $2)
		ORDER BY spot_posted_at DESC, id DESC
		LIMIT $3`, before, cursor.ID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make([]spots.Spot, 0, limit)
	for rows.Next() {
		var spot spots.Spot
		var encoded []byte
		if err := rows.Scan(&spot.ID, &spot.PublicID, &spot.PostedAt, &encoded); err != nil {
			return nil, err
		}
		refs := &spot.NZBSegments
		if kind == imageKind {
			refs = &spot.ImageSegments
		}
		if err := json.Unmarshal(encoded, refs); err != nil {
			return nil, err
		}
		result = append(result, spot)
	}
	return result, rows.Err()
}

func (s *Service) precacheBatch(ctx context.Context, kind mediaKind, spotsBatch []spots.Spot) (MediaCounts, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	source := s.source(usenet.Precache)
	defer source.close()

	var cursor atomic.Int64
	var cached, skipped, failed atomic.Int64
	var workers sync.WaitGroup

	for range min(4, len(spotsBatch)) {
		workers.Go(func() {
			for ctx.Err() == nil {
				index := cursor.Add(1) - 1
				if index >= int64(len(spotsBatch)) {
					return
				}
				entry, hit, err := s.openMedia(ctx, spotsBatch[index], kind, source, nil)
				switch {
				case err == nil:
					_ = entry.file.Close()
					if hit {
						skipped.Add(1)
					} else {
						cached.Add(1)
					}
				case errors.Is(err, sql.ErrNoRows):
					skipped.Add(1)
				case ctx.Err() != nil:
					return
				case capacityError(err) || !errors.Is(err, ErrUnavailable):
					cancel(err)
					return
				default:
					failed.Add(1)
				}
			}
		})
	}
	workers.Wait()
	return MediaCounts{
		Cached: cached.Load(), Skipped: skipped.Load(), Failed: failed.Load(),
	}, context.Cause(ctx)
}
