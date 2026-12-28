package downloads

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"app/spotnet/media"
	"app/spots"
	"app/support/usenet"

	"go.laravel.com/db"
)

var (
	ErrUnavailable   = errors.New("spot media is unavailable")
	ErrNotAcceptable = errors.New("no acceptable NZB encoding")
)

type Config struct {
	Root             string
	NZBRetention     time.Duration
	ImageRetention   time.Duration
	HistoryRetention time.Duration
	MaxNZBCompressed int64
	MaxNZBExpanded   int64
	MaxImageBytes    int64
}

type Service struct {
	config Config
	cache  fileCache
	pools  *usenet.Manager
	enrich func(context.Context, string) (spots.Spot, error)
}

func New(config Config, pools *usenet.Manager, enrich func(context.Context, string) (spots.Spot, error)) *Service {
	if config.Root == "" {
		config.Root = "storage/app/cache"
	}
	if config.MaxNZBCompressed <= 0 {
		config.MaxNZBCompressed = media.MaxNZBCompressedBytes
	}
	if config.MaxNZBExpanded <= 0 {
		config.MaxNZBExpanded = media.MaxNZBBytes
	}
	if config.MaxImageBytes <= 0 {
		config.MaxImageBytes = media.MaxImageBytes
	}
	return &Service{config: config, cache: fileCache{root: config.Root}, pools: pools, enrich: enrich}
}

func (s *Service) lookup(ctx context.Context, publicID string) (spots.Spot, error) {
	spot, err := spots.ByPublicID(ctx, db.From(ctx), publicID)
	if err != nil || spot.EnrichmentState == spots.Enriched || s.enrich == nil {
		return spot, err
	}
	enriched, err := s.enrich(ctx, publicID)
	if !errors.Is(err, ErrUnavailable) {
		return enriched, err
	}
	current, lookupErr := spots.ByPublicID(ctx, db.From(ctx), publicID)
	if lookupErr != nil || current.EnrichmentState == spots.Enriched {
		return current, lookupErr
	}
	return current, err
}

type Image struct {
	Data        []byte
	ContentType string
}

func (s *Service) Image(ctx context.Context, publicID string) (Image, error) {
	spot, err := s.lookup(ctx, publicID)
	if err != nil {
		return Image{}, err
	}
	source := s.source(usenet.Web)
	defer source.close()

	var image Image
	entry, _, err := s.openMedia(ctx, spot, imageKind, source.fetch, func(entry *cacheEntry) error {
		var err error
		image, err = readImage(entry)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrUnavailable) {
			if visibility := s.checkVisible(ctx, spot, imageKind); visibility != nil {
				return Image{}, visibility
			}
		}
		return Image{}, err
	}
	_ = entry.file.Close()
	err = s.checkVisible(ctx, spot, imageKind)
	return image, err
}

func readImage(entry *cacheEntry) (Image, error) {
	data, err := io.ReadAll(io.LimitReader(entry.file, entry.meta.Size+1))
	if err != nil {
		return Image{}, err
	}
	if int64(len(data)) != entry.meta.Size {
		return Image{}, errCorrupt
	}
	contentType, err := media.ValidateImage(data)
	if err != nil {
		return Image{}, fmt.Errorf("%w: %w", errCorrupt, err)
	}
	return Image{Data: data, ContentType: contentType}, nil
}

func (s *Service) Evict(publicID string) error {
	var result error
	for _, kind := range []mediaKind{nzbKind, imageKind} {
		path := s.cache.path(publicID, kind)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		unlock, err := s.cache.lock(ctx, path, true)
		cancel()
		if err == nil {
			err = removeEntry(path)
			unlock()
		}
		result = errors.Join(result, err)
	}
	return result
}

func (s *Service) openMedia(ctx context.Context, spot spots.Spot, kind mediaKind,
	fetch func(context.Context, []string, mediaKind) ([]byte, error), validate func(*cacheEntry) error,
) (*cacheEntry, bool, error) {
	refs := segmentsFor(spot, kind)
	if len(refs) == 0 {
		return nil, false, ErrUnavailable
	}
	path := s.cache.path(spot.PublicID, kind)
	unlock, err := s.cache.lock(ctx, path, true)
	if err != nil {
		return nil, false, fmt.Errorf("lock media entry: %w", err)
	}
	defer unlock()

	read := func() (*cacheEntry, error) {
		limit, expanded := s.limits(kind)
		entry, err := openEntry(path, limit, expanded, kind)
		if err != nil {
			return nil, err
		}
		if entry.meta.PublicID != spot.PublicID || entry.meta.Source != fingerprint(refs) {
			_ = entry.file.Close()
			return nil, errCorrupt
		}
		if validate != nil {
			if err := validate(entry); err != nil {
				_ = entry.file.Close()
				return nil, err
			}
		}
		return entry, nil
	}
	if entry, err := read(); err == nil {
		return entry, true, nil
	} else if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, errCorrupt) {
		return nil, false, fmt.Errorf("read media cache: %w", err)
	}

	if err := s.checkVisible(ctx, spot, kind); err != nil {
		return nil, false, err
	}
	if err := removeEntry(path); err != nil {
		return nil, false, fmt.Errorf("remove damaged media entry: %w", err)
	}

	data, err := fetch(ctx, refs, kind)
	if err != nil {
		return nil, false, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	compressed, expanded := s.limits(kind)
	if len(data) == 0 || int64(len(data)) > expanded {
		return nil, false, fmt.Errorf("%w: %w", ErrUnavailable, errSize)
	}
	if err := s.checkVisible(ctx, spot, kind); err != nil {
		return nil, false, err
	}
	if err := publish(path, spot.PublicID, fingerprint(refs), kind, data, compressed); err != nil {
		if errors.Is(err, errSize) {
			return nil, false, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		return nil, false, fmt.Errorf("publish media cache: %w", err)
	}
	// A moderation transaction may have committed between the first check and rename.
	if err := s.checkVisible(ctx, spot, kind); err != nil {
		return nil, false, errors.Join(err, removeEntry(path))
	}

	entry, err := read()
	if errors.Is(err, errCorrupt) {
		err = errors.Join(err, removeEntry(path))
	}
	return entry, false, err
}

func (s *Service) checkVisible(ctx context.Context, original spots.Spot, kind mediaKind) error {
	var id int64
	var sameSegments bool
	refs := append([]string{}, segmentsFor(original, kind)...)
	err := db.From(ctx).QueryRowContext(ctx,
		`SELECT id, `+segmentsColumn(kind)+` = $2::jsonb FROM spots WHERE public_id = $1`,
		original.PublicID, db.NewJSON(refs)).Scan(&id, &sameSegments)
	if err != nil {
		return err
	}
	if id != original.ID {
		return sql.ErrNoRows
	}
	if !sameSegments {
		return ErrUnavailable
	}
	return nil
}

func segmentsColumn(kind mediaKind) string {
	if kind == imageKind {
		return "image_segments"
	}
	return "nzb_segments"
}

func (s *Service) limits(kind mediaKind) (int64, int64) {
	if kind == imageKind {
		return s.config.MaxImageBytes, s.config.MaxImageBytes
	}
	return s.config.MaxNZBCompressed, s.config.MaxNZBExpanded
}

func segmentsFor(spot spots.Spot, kind mediaKind) []string {
	if kind == imageKind {
		return spot.ImageSegments
	}
	return spot.NZBSegments
}

func fingerprint(refs []string) string {
	digest := sha256.New()
	for _, ref := range refs {
		digest.Write([]byte(ref))
		digest.Write([]byte{0})
	}
	return hex.EncodeToString(digest.Sum(nil))
}
