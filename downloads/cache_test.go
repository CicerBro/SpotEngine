package downloads

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	path := cache.path(publicID, nzbKind)
	source := fingerprint([]string{"nzb@example.test"})
	xml := []byte("<nzb>" + strings.Repeat("<file/>", 1000) + "</nzb>")

	if err := publish(path, publicID, source, nzbKind, xml, 20); !errors.Is(err, errSize) {
		t.Fatalf("compressed limit should reject the write: %v", err)
	}
	names, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(names) != 0 {
		t.Fatalf("rejected cache write left files: %v, %v", names, err)
	}

	if err := publish(path, publicID, source, nzbKind, xml, 1024); err != nil {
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

	if err := os.Truncate(path, entry.meta.Size-1); err != nil {
		t.Fatal(err)
	}
	if _, err := openEntry(path, 1024, int64(len(xml)), nzbKind); !errors.Is(err, errCorrupt) {
		t.Fatalf("stored length should reject a truncated cache file: %v", err)
	}
}
