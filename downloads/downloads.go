package downloads

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"app/spotnet/media"
	"app/spots"
	"app/support/cooldown"
	"app/support/usenet"

	"go.laravel.com/date"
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

// A large image takes over 100 MB to decode while it is being checked.
const maxDecodes = 2

type Service struct {
	config       Config
	cache        fileCache
	pools        *usenet.Manager
	enrich       func(context.Context, string) (spots.Spot, error)
	decodes      chan struct{}
	failedImages *cooldown.Set
	imageMu      sync.Mutex
	imageTypes   map[[sha256.Size]byte]string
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
	return &Service{
		config: config, cache: fileCache{root: config.Root}, pools: pools, enrich: enrich,
		imageTypes: make(map[[sha256.Size]byte]string),
		decodes:    make(chan struct{}, maxDecodes), failedImages: cooldown.New(5 * time.Minute),
	}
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
	now := date.Now(ctx)
	if s.failedImages.Active(publicID, now) {
		return Image{}, ErrUnavailable
	}
	source := s.source(usenet.Web)
	defer source.close()

	var image Image
	entry, _, err := s.openMedia(ctx, spot, imageKind, source.fetch, func(entry *cacheEntry) error {
		var err error
		image, err = s.readImage(ctx, entry)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrUnavailable) {
			if visibility := s.checkVisible(ctx, spot, imageKind); visibility != nil {
				return Image{}, visibility
			}
			if ctx.Err() == nil && !capacityError(err) {
				s.failedImages.Start(publicID, now)
			}
		}
		return Image{}, err
	}
	_ = entry.file.Close()
	err = s.checkVisible(ctx, spot, imageKind)
	return image, err
}

func (s *Service) readImage(ctx context.Context, entry *cacheEntry) (Image, error) {
	data, err := io.ReadAll(io.LimitReader(entry.file, entry.info.Size()+1))
	if err != nil {
		return Image{}, err
	}
	if int64(len(data)) != entry.info.Size() {
		return Image{}, errCorrupt
	}
	digest := sha256.Sum256(data)
	s.imageMu.Lock()
	contentType := s.imageTypes[digest]
	s.imageMu.Unlock()
	if contentType == "" {
		select {
		case <-ctx.Done():
			return Image{}, context.Cause(ctx)
		case s.decodes <- struct{}{}:
		}
		contentType, err = media.ValidateImage(data)
		<-s.decodes
		if err != nil {
			return Image{}, errCorrupt
		}
		s.rememberImage(digest, contentType)
	}
	if filepath.Ext(entry.file.Name()) != imageKind.extension(contentType) {
		return Image{}, errCorrupt
	}
	return Image{Data: data, ContentType: contentType}, nil
}

// Remember validated bytes across requests without retaining the images themselves.
func (s *Service) rememberImage(digest [sha256.Size]byte, contentType string) {
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	if len(s.imageTypes) >= 4096 {
		clear(s.imageTypes)
	}
	s.imageTypes[digest] = contentType
}

func (s *Service) Evict(publicID string) error {
	if !validCacheID(publicID) {
		return sql.ErrNoRows
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	unlock, err := s.cache.lock(ctx, publicID, true)
	if err != nil {
		return err
	}
	defer unlock()
	return errors.Join(
		removeMedia(s.cache.base(publicID, nzbKind), nzbKind),
		removeMedia(s.cache.base(publicID, imageKind), imageKind),
	)
}

func (s *Service) openMedia(ctx context.Context, spot spots.Spot, kind mediaKind,
	fetch func(context.Context, []string, mediaKind) (payload, error), validate func(*cacheEntry) error,
) (*cacheEntry, bool, error) {
	refs := segmentsFor(spot, kind)
	if len(refs) == 0 || !validCacheID(spot.PublicID) {
		return nil, false, ErrUnavailable
	}
	base := s.cache.base(spot.PublicID, kind)
	compressed, expanded := s.limits(kind)
	read := func() (*cacheEntry, error) {
		for _, format := range kind.formats() {
			entry, err := openEntry(base+format.extension, compressed, expanded, kind)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if validate != nil {
				if err := validate(entry); err != nil {
					_ = entry.file.Close()
					return nil, err
				}
			}
			return entry, nil
		}
		return nil, os.ErrNotExist
	}
	if entry, err := read(); err == nil {
		return entry, true, nil
	}

	unlock, err := s.cache.lock(ctx, spot.PublicID, true)
	if err != nil {
		return nil, false, fmt.Errorf("lock media entry: %w", err)
	}
	defer unlock()
	if entry, err := read(); err == nil {
		return entry, true, nil
	} else if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, errCorrupt) {
		return nil, false, fmt.Errorf("read media cache: %w", err)
	}

	if err := s.checkVisible(ctx, spot, kind); err != nil {
		return nil, false, err
	}
	if err := removeMedia(base, kind); err != nil {
		return nil, false, fmt.Errorf("remove damaged media entry: %w", err)
	}

	content, err := fetch(ctx, refs, kind)
	if err != nil {
		return nil, false, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if size := int64(len(content.data)); size == 0 || size > expanded {
		return nil, false, fmt.Errorf("%w: %w", ErrUnavailable, errSize)
	}
	if err := s.checkVisible(ctx, spot, kind); err != nil {
		return nil, false, err
	}
	extension := kind.extension(content.contentType)
	if extension == "" {
		return nil, false, ErrUnavailable
	}
	if kind == imageKind {
		s.rememberImage(sha256.Sum256(content.data), content.contentType)
	}
	path := base + extension
	if err := publish(path, kind, content.data, compressed); err != nil {
		if errors.Is(err, errSize) {
			return nil, false, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		return nil, false, fmt.Errorf("publish media cache: %w", err)
	}
	// A moderation transaction may have committed between the first check and rename.
	if err := s.checkVisible(ctx, spot, kind); err != nil {
		return nil, false, errors.Join(err, removeFile(path))
	}

	entry, err := read()
	if errors.Is(err, errCorrupt) {
		err = errors.Join(err, removeFile(path))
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
