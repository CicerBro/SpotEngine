package media

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/gen2brain/avif"
	"github.com/gen2brain/webp"
)

func TestPrepareImageFitsWithoutUpscaling(t *testing.T) {
	for _, tc := range []struct {
		format                               string
		width, height, wantWidth, wantHeight int
	}{
		{"jpeg", 1600, 900, 800, 450},
		{"png", 901, 1600, 451, 800},
		{"gif", 801, 801, 800, 800},
		{"webp", 1000, 100, 800, 80},
		{"avif", 100, 1000, 80, 800},
		{"png", 1, 20000, 1, 800},
		{"jpeg", 800, 600, 800, 600},
		{"png", 150, 300, 150, 300},
	} {
		t.Run(tc.format, func(t *testing.T) {
			var input bytes.Buffer
			src := image.NewRGBA(image.Rect(0, 0, tc.width, tc.height))
			var err error
			switch tc.format {
			case "jpeg":
				err = jpeg.Encode(&input, src, nil)
			case "png":
				err = png.Encode(&input, src)
			case "gif":
				err = gif.Encode(&input, image.NewPaletted(src.Bounds(), color.Palette{color.Black, color.White}), nil)
			case "webp":
				err = webp.Encode(&input, src)
			case "avif":
				err = avif.Encode(&input, src)
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := PrepareImage(input.Bytes())
			if err != nil {
				t.Fatal(err)
			}
			if got.ContentType != "image/"+tc.format {
				t.Fatalf("content type = %s", got.ContentType)
			}
			resized := tc.width != tc.wantWidth || tc.height != tc.wantHeight
			if got.Resized != resized || bytes.Equal(got.Data, input.Bytes()) == resized {
				t.Fatalf("unexpected resize for %dx%d", tc.width, tc.height)
			}
			decoded, err := decodeRaster(got.Data, MaxImageBytes, MaxImagePixels)
			if err != nil || decoded.size != image.Pt(tc.wantWidth, tc.wantHeight) || decoded.contentType != got.ContentType {
				t.Fatalf("decoded %s %v, %v", decoded.contentType, decoded.size, err)
			}
		})
	}
}

func TestOptimizationSkipsAnimatedCovers(t *testing.T) {
	animated := Image{Data: fixture(t, webpAnimationFixture), ContentType: "image/webp"}
	if animated.CanReencode() {
		t.Fatal("animated WebP would lose its frames")
	}
	sequence := append(fixture(t, avifFixture), []byte("\x00\x00\x00\x08moov")...)
	if (Image{Data: sequence, ContentType: "image/avif"}).CanReencode() {
		t.Fatal("AVIF with a movie box would lose its tracks")
	}
}

func TestOptimizationRejectsChangedPixels(t *testing.T) {
	for _, format := range []string{"image/webp", "image/avif"} {
		t.Run(format, func(t *testing.T) {
			encode := func(c color.NRGBA) []byte {
				t.Helper()
				var out bytes.Buffer
				src := image.NewNRGBA(image.Rect(0, 0, 4, 4))
				src.SetNRGBA(1, 1, c)
				var err error
				if format == "image/webp" {
					err = webp.Encode(&out, src, webp.Options{Lossless: true})
				} else {
					err = avif.Encode(&out, src, avif.Options{Lossless: true, Speed: 10})
				}
				if err != nil {
					t.Fatal(err)
				}
				return out.Bytes()
			}
			img := Image{ContentType: format, Data: encode(color.NRGBA{R: 255, A: 255})}
			if !img.AcceptsOptimization(img.Data) || img.AcceptsOptimization(encode(color.NRGBA{R: 255, A: 128})) ||
				img.AcceptsOptimization(encode(color.NRGBA{B: 255, A: 255})) {
				t.Fatal("expected only identical colors and transparency to pass")
			}
		})
	}
}
