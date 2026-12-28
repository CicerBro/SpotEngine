package downloads

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

type mediaKind struct {
	directory string
	extension string
}

var (
	nzbKind   = mediaKind{"nzb", ".nzb.gz"}
	imageKind = mediaKind{"images", ".img"}

	errCorrupt = errors.New("damaged media cache entry")
	errSize    = errors.New("media exceeds its size limit")
	errLocked  = errors.New("media cache entry is busy")
)

const manifestSuffix = ".meta"

type manifest struct {
	PublicID string `json:"public_id"`
	Source   string `json:"source"`
	Size     int64  `json:"size"`
	Expanded int64  `json:"expanded"`
}

type fileCache struct {
	root string
}

func (c fileCache) path(publicID string, kind mediaKind) string {
	digest := sha256.Sum256([]byte(kind.directory + ":" + publicID))
	name := hex.EncodeToString(digest[:])
	return filepath.Join(c.root, kind.directory, name[:1], name[1:2], name+kind.extension)
}

func (c fileCache) lock(ctx context.Context, path string, wait bool) (func(), error) {
	base := filepath.Base(path)
	lockDir := filepath.Join(c.root, ".locks")
	if err := os.MkdirAll(lockDir, 0750); err != nil {
		return nil, err
	}
	// Keep the lock files bounded and persistent so active processes always
	// lock the same inode, even while replacing or evicting their payloads.
	file, err := os.OpenFile(filepath.Join(lockDir, base[:2]+".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}

	var tick *time.Ticker
	for {
		err = ctx.Err()
		if err != nil {
			break
		}
		err = unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return func() { _ = file.Close() }, nil
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if !errors.Is(err, unix.EWOULDBLOCK) {
			break
		}
		if !wait {
			err = errLocked
			break
		}
		if tick == nil {
			tick = time.NewTicker(25 * time.Millisecond)
			defer tick.Stop()
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
	_ = file.Close()
	return nil, err
}

func readManifest(path string) (manifest, error) {
	var meta manifest
	metaPath := path + manifestSuffix
	info, err := os.Lstat(metaPath)
	if errors.Is(err, os.ErrNotExist) {
		return meta, errCorrupt
	}
	if err != nil {
		return meta, err
	}
	if !info.Mode().IsRegular() || info.Size() > 512 {
		return meta, errCorrupt
	}
	file, err := os.Open(metaPath)
	if err != nil {
		return meta, err
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, 513))
	if err != nil {
		return meta, err
	}
	if len(data) > 512 || json.Unmarshal(data, &meta) != nil || meta.PublicID == "" || len(meta.Source) != 64 || meta.Size < 1 || meta.Expanded < 1 {
		return meta, errCorrupt
	}
	return meta, nil
}

type cacheEntry struct {
	file *os.File
	info os.FileInfo
	meta manifest
}

func openEntry(path string, compressedLimit, expandedLimit int64, kind mediaKind) (*cacheEntry, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errCorrupt
	}

	meta, err := readManifest(path)
	if err != nil {
		return nil, err
	}
	if meta.Size != info.Size() || meta.Size > compressedLimit || meta.Expanded > expandedLimit {
		return nil, errCorrupt
	}

	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if kind == nzbKind {
		if !checkGzipSize(file, meta) {
			_ = file.Close()
			return nil, errCorrupt
		}
	} else if meta.Size != meta.Expanded {
		_ = file.Close()
		return nil, errCorrupt
	}
	return &cacheEntry{file: file, info: info, meta: meta}, nil
}

func checkGzipSize(file *os.File, meta manifest) bool {
	if meta.Size < 18 {
		return false
	}
	var signature [3]byte
	if _, err := file.ReadAt(signature[:], 0); err != nil || signature != [3]byte{0x1f, 0x8b, 8} {
		return false
	}
	var expanded [4]byte
	_, err := file.ReadAt(expanded[:], meta.Size-4)
	return err == nil && binary.LittleEndian.Uint32(expanded[:]) == uint32(meta.Expanded)
}

func publish(path, publicID, source string, kind mediaKind, data []byte, compressedLimit int64) error {
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		return err
	}

	payload, err := os.CreateTemp(filepath.Dir(path), ".media-*")
	if err != nil {
		return err
	}
	defer func() {
		_ = payload.Close()
		_ = os.Remove(payload.Name())
	}()

	out := &limitedWriter{w: payload, remaining: compressedLimit}
	writer := io.Writer(out)
	var zipper *gzip.Writer
	if kind == nzbKind {
		zipper = gzip.NewWriter(out)
		writer = zipper
	}
	_, err = writer.Write(data)
	if zipper != nil {
		err = errors.Join(err, zipper.Close())
	}
	if err != nil {
		return err
	}
	if err := payload.Close(); err != nil {
		return err
	}

	meta := manifest{PublicID: publicID, Source: source, Size: compressedLimit - out.remaining, Expanded: int64(len(data))}
	if err := writeManifest(path, meta); err != nil {
		return err
	}
	if err := os.Rename(payload.Name(), path); err != nil {
		return errors.Join(err, removeFile(path+manifestSuffix))
	}
	return nil
}

func writeManifest(path string, meta manifest) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".meta-*")
	if err != nil {
		return err
	}
	defer func() {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}()

	if err := json.NewEncoder(file).Encode(meta); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path+manifestSuffix)
}

func removeEntry(path string) error {
	return errors.Join(removeFile(path), removeFile(path+manifestSuffix))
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
	return &expandedNZB{buffer: buffer, gzip: reader, remaining: entry.meta.Expanded}, nil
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
