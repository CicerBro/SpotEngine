package downloads

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

type mediaKind string

const (
	nzbKind      mediaKind = "nzb"
	imageKind    mediaKind = "images"
	nzbExtension           = ".nzb.gz"
)

var (
	errCorrupt = errors.New("damaged media cache entry")
	errSize    = errors.New("media exceeds its size limit")
	errLocked  = errors.New("media cache entry is busy")
)

type mediaFormat struct {
	extension   string
	contentType string
}

func (kind mediaKind) formats() []mediaFormat {
	if kind == nzbKind {
		return []mediaFormat{{nzbExtension, ""}}
	}
	return []mediaFormat{
		{".jpg", "image/jpeg"},
		{".png", "image/png"},
		{".gif", "image/gif"},
		{".webp", "image/webp"},
		{".avif", "image/avif"},
	}
}

func (kind mediaKind) extension(contentType string) string {
	for _, format := range kind.formats() {
		if format.contentType == contentType {
			return format.extension
		}
	}
	return ""
}

type payload struct {
	data        []byte
	contentType string
	optimized   bool
}

type fileCache struct {
	root string
}

func validCacheID(publicID string) bool {
	id, err := uuid.Parse(publicID)
	return err == nil && id.String() == publicID
}

func (c fileCache) base(publicID string, kind mediaKind) string {
	// UUIDv7 starts with a timestamp. The random tail spreads writes evenly.
	tail := publicID[len(publicID)-2:]
	return filepath.Join(c.root, string(kind), tail[:1], tail[1:], publicID)
}

func (c fileCache) lock(ctx context.Context, publicID string, wait bool) (func(), error) {
	if !validCacheID(publicID) {
		return nil, os.ErrInvalid
	}
	dir := filepath.Join(c.root, ".locks")
	if err := os.MkdirAll(dir, 0750); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, publicID+".lock")
	var tick *time.Ticker
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
		if err != nil {
			return nil, err
		}
		err = tryLock(file)
		if err == nil {
			return func() {
				// Unlink before closing so a successor cannot acquire a file we are about to delete.
				_ = os.Remove(path)
				_ = file.Close()
			}, nil
		}
		_ = file.Close()
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if !wait || !errors.Is(err, errLocked) {
			return nil, err
		}
		if tick == nil {
			tick = time.NewTicker(25 * time.Millisecond)
			defer tick.Stop()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

func tryLock(file *os.File) error {
	err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return errLocked
	}
	if err != nil {
		return err
	}
	// The previous owner may have unlinked this inode between open and flock.
	held, err := file.Stat()
	if err != nil {
		return err
	}
	current, err := os.Lstat(file.Name())
	if errors.Is(err, os.ErrNotExist) || (err == nil && !os.SameFile(held, current)) {
		return errLocked
	}
	return err
}

type cacheEntry struct {
	file     *os.File
	info     os.FileInfo
	expanded int64
	image    Image
}

func openEntry(path string, compressedLimit, expandedLimit int64, kind mediaKind) (*cacheEntry, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, unix.ELOOP) {
		return nil, errCorrupt
	}
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > compressedLimit {
		_ = file.Close()
		return nil, errCorrupt
	}
	entry := &cacheEntry{file: file, info: info}
	if kind == nzbKind {
		entry.expanded = gzipExpandedSize(file, info.Size())
		if entry.expanded <= 0 || entry.expanded > expandedLimit {
			_ = file.Close()
			return nil, errCorrupt
		}
	}
	return entry, nil
}

// Store the compressed length in a gzip extra subfield so even a passthrough
// response can detect truncation without inflating the NZB.
const gzipLengthOffset = 10 + 2 + 4 // fixed header, XLEN, subfield header

func gzipExpandedSize(file *os.File, size int64) int64 {
	var header [gzipLengthOffset + 4]byte
	if _, err := file.ReadAt(header[:], 0); err != nil ||
		string(header[:4]) != "\x1f\x8b\x08\x04" || string(header[10:16]) != "\x08\x00SE\x04\x00" ||
		int64(binary.LittleEndian.Uint32(header[gzipLengthOffset:])) != size {
		return 0
	}
	var expanded [4]byte
	if _, err := file.ReadAt(expanded[:], size-4); err != nil {
		return 0
	}
	return int64(binary.LittleEndian.Uint32(expanded[:]))
}

// The attribute is an optional hint across processes. Cache validation still
// runs on filesystems without extended attributes or with stale metadata.
const optimizedAttr = "user.spotengine.optimized"

func (entry *cacheEntry) optimizedDigest() ([sha256.Size]byte, bool) {
	var digest [sha256.Size]byte
	n, err := unix.Fgetxattr(int(entry.file.Fd()), optimizedAttr, digest[:])
	return digest, err == nil && n == len(digest)
}

func markOptimized(file *os.File, digest [sha256.Size]byte) {
	_ = unix.Fsetxattr(int(file.Fd()), optimizedAttr, digest[:], 0)
}

func publish(path string, kind mediaKind, content payload, compressedLimit int64, modified time.Time) error {
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		return err
	}

	file, err := os.CreateTemp(filepath.Dir(path), ".media-*")
	if err != nil {
		return err
	}
	defer func() {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}()

	out := &limitedWriter{w: file, remaining: compressedLimit}
	writer := io.Writer(out)
	var zipper *gzip.Writer
	if kind == nzbKind {
		zipper = gzip.NewWriter(out)
		zipper.Extra = []byte{'S', 'E', 4, 0, 0, 0, 0, 0}
		writer = zipper
	}
	_, err = writer.Write(content.data)
	if zipper != nil {
		err = errors.Join(err, zipper.Close())
	}
	if err != nil {
		return err
	}
	if zipper != nil {
		var length [4]byte
		binary.LittleEndian.PutUint32(length[:], uint32(compressedLimit-out.remaining))
		if _, err := file.WriteAt(length[:], gzipLengthOffset); err != nil {
			return err
		}
	}
	if content.optimized {
		markOptimized(file, sha256.Sum256(content.data))
	}
	if err := file.Close(); err != nil {
		return err
	}
	if !modified.IsZero() {
		if err := os.Chtimes(file.Name(), modified, modified); err != nil {
			return err
		}
	}
	return os.Rename(file.Name(), path)
}

func removeMedia(base string, kind mediaKind) error {
	var result error
	for _, format := range kind.formats() {
		result = errors.Join(result, removeFile(base+format.extension))
	}
	return result
}

func removeFile(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

type limitedWriter struct {
	w         io.Writer
	remaining int64
}

func (w *limitedWriter) Write(data []byte) (int, error) {
	if int64(len(data)) > w.remaining {
		return 0, errSize
	}
	n, err := w.w.Write(data)
	w.remaining -= int64(n)
	return n, err
}

// expandedNZB checks the gzip checksum, stored expanded size and frame boundary
// as the caller reads the XML, independently of the size of its read buffer.
type expandedNZB struct {
	buffer    *bufio.Reader
	gzip      *gzip.Reader
	remaining int64
}

func openExpanded(entry *cacheEntry) (*expandedNZB, error) {
	buffer := bufio.NewReader(entry.file)
	reader, err := gzip.NewReader(buffer)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errCorrupt, err)
	}
	reader.Multistream(false)
	return &expandedNZB{buffer: buffer, gzip: reader, remaining: entry.expanded}, nil
}

func (r *expandedNZB) Read(buffer []byte) (int, error) {
	if r.remaining < int64(len(buffer)) {
		buffer = buffer[:r.remaining+1]
	}
	n, err := r.gzip.Read(buffer)
	if int64(n) > r.remaining {
		return 0, errCorrupt
	}
	r.remaining -= int64(n)
	if errors.Is(err, io.EOF) {
		if r.remaining != 0 {
			return n, errCorrupt
		}
		if _, tail := r.buffer.Peek(1); !errors.Is(tail, io.EOF) {
			return n, errCorrupt
		}
		return n, err
	}
	if err != nil {
		return n, fmt.Errorf("%w: %w", errCorrupt, err)
	}
	return n, nil
}
