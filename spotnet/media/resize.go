package media

import (
	"bytes"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"

	"github.com/gen2brain/avif"
	"github.com/gen2brain/webp"
	"golang.org/x/image/draw"
)

const MaxImageSide = 800

// PrepareImage validates a spot image and keeps the original bytes when it fits.
func PrepareImage(data []byte) (Image, error) {
	src, err := decodeRaster(data, MaxImageBytes, MaxImagePixels)
	if err != nil {
		return Image{}, err
	}
	longest := max(src.size.X, src.size.Y)
	if longest <= MaxImageSide {
		return Image{Data: data, ContentType: src.contentType}, nil
	}

	scale := func(n int) int {
		return max(1, int((int64(n)*MaxImageSide+int64(longest)/2)/int64(longest)))
	}
	bounds := image.Rect(0, 0, scale(src.size.X), scale(src.size.Y))
	var dst draw.Image
	if frame, ok := src.Image.(*image.Paletted); ok && src.contentType == "image/gif" {
		dst = image.NewPaletted(bounds, frame.Palette)
	} else {
		dst = image.NewRGBA(bounds)
	}
	// Kernel scalers allocate scratch space proportional to the source height.
	var scaler draw.Scaler = draw.CatmullRom
	if longest > 8192 {
		scaler = draw.ApproxBiLinear
	}
	scaler.Scale(dst, bounds, src.Image, image.Rectangle{Max: src.size}, draw.Src, nil)

	var out bytes.Buffer
	switch src.contentType {
	case "image/jpeg":
		err = jpeg.Encode(&out, dst, &jpeg.Options{Quality: 85})
	case "image/png":
		err = png.Encode(&out, dst)
	case "image/gif":
		err = gif.Encode(&out, dst, nil)
	case "image/webp":
		err = webp.Encode(&out, dst, webp.Options{Quality: 85, Method: 4})
	case "image/avif":
		err = avif.Encode(&out, dst)
	}
	if err != nil {
		return Image{}, fmt.Errorf("encode resized %s: %w", src.contentType, err)
	}
	return Image{Data: out.Bytes(), ContentType: src.contentType, Resized: true}, nil
}

// CanReencode excludes animations and AVIF properties the optimizer's
// intermediate PNG cannot preserve.
func (img Image) CanReencode() bool {
	switch img.ContentType {
	case "image/webp":
		return !animatedWebP(img.Data)
	case "image/avif":
		for data := img.Data; len(data) > 0; {
			kind, payload, rest, err := avifBox(data)
			if err != nil || kind == "moov" {
				return false
			}
			if kind == "meta" {
				for _, property := range []string{"colrprof", "colrrICC", "irot", "imir", "clap", "tmap"} {
					if bytes.Contains(payload, []byte(property)) {
						return false
					}
				}
			}
			data = rest
		}
	}
	return true
}

// AcceptsOptimization checks the optimizer's output before it can enter the cache.
func (img Image) AcceptsOptimization(data []byte) bool {
	after, err := decodeRaster(data, MaxImageBytes, MaxImageSide*MaxImageSide)
	if err != nil || after.contentType != img.ContentType {
		return false
	}
	if img.ContentType != "image/webp" && img.ContentType != "image/avif" {
		before, _, err := image.DecodeConfig(bytes.NewReader(img.Data))
		return err == nil && after.size == image.Pt(before.Width, before.Height)
	}

	// A lossless encoder can still change pixels during color conversion.
	before, err := decodeRaster(img.Data, MaxImageBytes, MaxImageSide*MaxImageSide)
	if err != nil || before.size != after.size {
		return false
	}
	original, originalOK := before.Image.(image.RGBA64Image)
	candidate, candidateOK := after.Image.(image.RGBA64Image)
	if !originalOK || !candidateOK {
		return false
	}
	for y := range before.size.Y {
		for x := range before.size.X {
			if original.RGBA64At(x, y) != candidate.RGBA64At(x, y) {
				return false
			}
		}
	}
	return true
}
