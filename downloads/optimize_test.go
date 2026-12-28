package downloads

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"app/spotnet/media"

	"github.com/gen2brain/avif"
	"github.com/gen2brain/webp"
)

func TestOptimizeImageAcceptsOnlySmallerValidOutput(t *testing.T) {
	encode := func(width int, level png.CompressionLevel) []byte {
		t.Helper()
		var buf bytes.Buffer
		encoder := png.Encoder{CompressionLevel: level}
		if err := encoder.Encode(&buf, image.NewRGBA(image.Rect(0, 0, width, 50))); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	original := encode(100, png.NoCompression)
	smaller := encode(100, png.DefaultCompression)
	img := media.Image{Data: original, ContentType: "image/png"}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if !bytes.Equal(optimizeImage(t.Context(), img).data, original) {
		t.Fatal("missing optimizer changed the image")
	}
	tool := filepath.Join(dir, "optipng")
	const script = "#!/bin/sh\nfor path do :; done\n/bin/cat \"${0%/*}/output\" > \"$path\"\n"
	if err := os.WriteFile(tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		output, want []byte
	}{
		{"smaller", smaller, smaller},
		{"larger", append(bytes.Clone(original), 0), original},
		{"truncated", smaller[:len(smaller)-1], original},
		{"different dimensions", encode(90, png.DefaultCompression), original},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, "output"), tc.output, 0600); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(optimizeImage(t.Context(), img).data, tc.want) {
				t.Fatal("unexpected optimized image")
			}
		})
	}
}

func TestOptimizeImageLosslessWebPAndAVIF(t *testing.T) {
	for _, format := range []string{"image/webp", "image/avif"} {
		t.Run(format, func(t *testing.T) {
			if imageOptimizer(format) == nil {
				t.Skip("native optimizer unavailable")
			}
			src := image.NewNRGBA(image.Rect(0, 0, 128, 64))
			for y := range 64 {
				for x := range 128 {
					src.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 80, A: uint8(128 + x)})
				}
			}
			var buf bytes.Buffer
			var err error
			if format == "image/webp" {
				err = webp.Encode(&buf, src, webp.Options{Lossless: true, Exact: true})
			} else {
				err = avif.Encode(&buf, src, avif.Options{Lossless: true, Speed: 10})
			}
			if err != nil {
				t.Fatal(err)
			}
			// Give even an efficient encoder some removable container padding.
			padding := make([]byte, 8192)
			if format == "image/webp" {
				copy(padding, "JUNK")
				binary.LittleEndian.PutUint32(padding[4:], uint32(len(padding)-8))
				binary.LittleEndian.PutUint32(buf.Bytes()[4:], uint32(buf.Len()+len(padding)-8))
			} else {
				binary.BigEndian.PutUint32(padding, uint32(len(padding)))
				copy(padding[4:], "free")
			}
			buf.Write(padding)
			img, err := media.PrepareImage(buf.Bytes())
			if err != nil {
				t.Fatal(err)
			}
			got := optimizeImage(t.Context(), img)
			if !got.optimized || len(got.data) >= len(img.Data) || !img.AcceptsOptimization(got.data) {
				t.Fatalf("expected a smaller lossless %s, got %d from %d bytes, optimized = %v", format, len(got.data), len(img.Data), got.optimized)
			}
		})
	}
}
