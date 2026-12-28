package downloads

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEncodingNegotiation(t *testing.T) {
	tests := []struct {
		header     string
		compressed bool
		rejected   bool
	}{
		{header: ""},
		{header: "   "},
		{header: "br"},
		{header: "gzip", compressed: true},
		{header: "GZIP; Q=1.000, br;q=0.1", compressed: true},
		{header: "gzip;q=0, *;q=1"},
		{header: "gzip;q=0.2, identity;q=0.4"},
		{header: "gzip;q=0.2, identity;q=0.1", compressed: true},
		{header: "identity;q=0.0, *;q=0.2", compressed: true},
		{header: "gzip;q=0, identity;q=0", rejected: true},
		{header: "*;q=0", rejected: true},
		{header: "*;q=0, identity"},
		{header: "gzip;q=1.001, identity;q=0", rejected: true},
	}
	for _, test := range tests {
		t.Run(test.header, func(t *testing.T) {
			got, err := negotiateEncoding(test.header)
			if got != test.compressed || errors.Is(err, ErrNotAcceptable) != test.rejected {
				t.Fatalf("negotiateEncoding(%q) = %v, %v", test.header, got, err)
			}
		})
	}
}

func TestCacheWriterLimitsAndLengthChecks(t *testing.T) {
	cache := fileCache{root: t.TempDir()}
	publicID := "00000000-0000-7000-8000-000000000033"
	path := cache.base(publicID, nzbKind) + nzbExtension
	xml := []byte("<nzb>" + strings.Repeat("<file/>", 1000) + "</nzb>")

	if err := publish(path, nzbKind, payload{data: xml}, 20, time.Time{}); !errors.Is(err, errSize) {
		t.Fatalf("compressed limit should reject the write: %v", err)
	}
	names, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(names) != 0 {
		t.Fatalf("rejected cache write left files: %v, %v", names, err)
	}

	if err := publish(path, nzbKind, payload{data: xml}, 1024, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := openEntry(path, 1024, int64(len(xml)-1), nzbKind); !errors.Is(err, errCorrupt) {
		t.Fatalf("expanded limit should reject existing entry: %v", err)
	}
	entry, err := openEntry(path, 1024, int64(len(xml)), nzbKind)
	if err != nil {
		t.Fatal(err)
	}
	defer entry.file.Close()
	expanded, err := openExpanded(entry)
	if err != nil {
		t.Fatal(err)
	}
	defer expanded.gzip.Close()
	read, err := io.ReadAll(expanded)
	if err != nil || !bytes.Equal(read, xml) {
		t.Fatalf("read cached XML: %v, delivered %d bytes", err, len(read))
	}

	if err := os.Truncate(path, entry.info.Size()-1); err != nil {
		t.Fatal(err)
	}
	if _, err := openEntry(path, 1024, int64(len(xml)), nzbKind); !errors.Is(err, errCorrupt) {
		t.Fatalf("stored length should reject a truncated cache file: %v", err)
	}
}

func TestCacheLocksAreTemporaryAndIndependentPerUUID(t *testing.T) {
	cache := fileCache{root: t.TempDir()}
	const first = "00000000-0000-7000-8000-0000000000ab"
	const second = "00000000-0000-7000-8000-0000000001ab"
	dir := filepath.Join(cache.root, ".locks")
	unlock, err := cache.lock(t.Context(), first, true)
	if err != nil {
		t.Fatal(err)
	}
	other, err := cache.lock(t.Context(), second, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first, second} {
		if _, err := os.Stat(filepath.Join(dir, id+".lock")); err != nil {
			t.Fatal(err)
		}
	}
	other()
	if _, err := cache.lock(t.Context(), first, false); !errors.Is(err, errLocked) {
		t.Fatalf("duplicate lock = %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := cache.lock(ctx, first, true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting for lock = %v", err)
	}
	unlock()
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("locks after release = %v, %v", files, err)
	}
}

func TestCacheLockRejectsUnlinkedFileAfterReplacement(t *testing.T) {
	cache := fileCache{root: t.TempDir()}
	const id = "00000000-0000-7000-8000-0000000000ab"
	unlock, err := cache.lock(t.Context(), id, true)
	if err != nil {
		t.Fatal(err)
	}
	// Pause a contender after open, then let the next owner replace the file.
	stale, err := os.OpenFile(filepath.Join(cache.root, ".locks", id+".lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer stale.Close()
	unlock()
	release, err := cache.lock(t.Context(), id, false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := tryLock(stale); !errors.Is(err, errLocked) {
		t.Fatalf("lock on stale file = %v", err)
	}
}

func TestPruneLocksLeavesActiveOwnerAlone(t *testing.T) {
	cache := fileCache{root: t.TempDir()}
	const id = "00000000-0000-7000-8000-0000000000ab"
	dir := filepath.Join(cache.root, ".locks")
	unlock, err := cache.lock(t.Context(), id, true)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	abandoned := filepath.Join(dir, "00000000-0000-7000-8000-0000000000cd.lock")
	if err := os.WriteFile(abandoned, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := cache.pruneLocks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(abandoned); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("abandoned lock remains: %v", err)
	}
	if _, err := cache.lock(t.Context(), id, false); !errors.Is(err, errLocked) {
		t.Fatalf("active lock lost during pruning: %v", err)
	}
}
