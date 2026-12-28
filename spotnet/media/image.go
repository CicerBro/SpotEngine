package media

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"

	"github.com/gen2brain/avif"
	webpcodec "github.com/gen2brain/webp"
	"golang.org/x/image/webp"
)

const (
	MaxImageSegments   = 64
	MaxImageInputBytes = 50_000_000
	MaxImageBytes      = 25_000_000
	MaxImagePixels     = 40_000_000
)

type Image struct {
	Data        []byte
	ContentType string
	Resized     bool
}

func DecodeImage(articles [][]byte) (Image, error) {
	data, _, err := decodeSegments(articles, segmentLimits{MaxImageSegments, MaxImageInputBytes, MaxInputLines, MaxImageBytes}, false)
	if err != nil {
		return Image{}, err
	}
	return PrepareImage(data)
}

func ValidateImage(data []byte) (string, error) {
	return validateImage(data, MaxImageBytes, MaxImagePixels)
}

func validateImage(data []byte, maxBytes, maxPixels int) (string, error) {
	src, err := decodeRaster(data, maxBytes, maxPixels)
	return src.contentType, err
}

type raster struct {
	image.Image
	contentType string
	size        image.Point
}

func decodeRaster(data []byte, maxBytes, maxPixels int) (raster, error) {
	if len(data) > maxBytes {
		return raster{}, fmt.Errorf("%w: image bytes", ErrLimit)
	}

	var contentType string
	var config func(io.Reader) (image.Config, error)
	var decode func(io.Reader) (image.Image, error)
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		contentType, config, decode = "image/png", png.DecodeConfig, png.Decode
	case bytes.HasPrefix(data, []byte{0xff, 0xd8}):
		contentType, config, decode = "image/jpeg", jpeg.DecodeConfig, jpeg.Decode
		if !bytes.HasSuffix(data, []byte{0xff, 0xd9}) {
			return raster{}, fmt.Errorf("%w: missing JPEG end marker", ErrInvalid)
		}
	case bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")):
		contentType, config, decode = "image/gif", gif.DecodeConfig, gif.Decode
		if !bytes.HasSuffix(data, []byte{0x3b}) {
			return raster{}, fmt.Errorf("%w: missing GIF trailer", ErrInvalid)
		}
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		if err := validateWebP(data, maxPixels); err != nil {
			return raster{}, err
		}
		contentType, config, decode = "image/webp", webp.DecodeConfig, webp.Decode
		if animatedWebP(data) {
			decode = func(r io.Reader) (image.Image, error) { return webpcodec.Decode(r) }
		}
	case len(data) >= 16 && string(data[4:8]) == "ftyp":
		if err := validateAVIF(data, maxPixels); err != nil {
			return raster{}, err
		}
		contentType, config = "image/avif", avif.DecodeConfig
		decode = func(r io.Reader) (image.Image, error) { return avif.Decode(r, avif.Options{AutoRotate: true}) }
	default:
		return raster{}, fmt.Errorf("%w: unsupported image format", ErrInvalid)
	}

	dimensions, err := config(bytes.NewReader(data))
	if err != nil {
		return raster{}, fmt.Errorf("%w: malformed image header", ErrInvalid)
	}
	if err := checkDimensions(uint64(dimensions.Width), uint64(dimensions.Height), maxPixels); err != nil {
		return raster{}, err
	}
	decoded, err := decode(bytes.NewReader(data))
	if err != nil {
		return raster{}, fmt.Errorf("%w: malformed image data", ErrInvalid)
	}
	size := decoded.Bounds().Size()
	if err := checkDimensions(uint64(size.X), uint64(size.Y), maxPixels); err != nil {
		return raster{}, err
	}
	if contentType == "image/gif" {
		// The first frame can cover just part of the logical screen.
		size = image.Pt(dimensions.Width, dimensions.Height)
	}
	return raster{decoded, contentType, size}, nil
}

func checkDimensions(width, height uint64, maxPixels int) error {
	if width == 0 || height == 0 {
		return fmt.Errorf("%w: missing image dimensions", ErrInvalid)
	}
	if width > uint64(maxPixels)/height {
		return fmt.Errorf("%w: image dimensions", ErrLimit)
	}
	return nil
}

func animatedWebP(data []byte) bool {
	return len(data) >= 30 && string(data[12:16]) == "VP8X" && data[20]&2 != 0
}

func validateWebP(data []byte, maxPixels int) error {
	if uint64(binary.LittleEndian.Uint32(data[4:8]))+8 != uint64(len(data)) {
		return fmt.Errorf("%w: WebP container size", ErrInvalid)
	}
	var animated, hasAnimation, hasFrame, hasStill bool
	var width, height uint64
	remainingPixels := maxPixels
	for chunks := data[12:]; len(chunks) != 0; {
		kind, payload, rest, err := webpChunk(chunks)
		if err != nil {
			return err
		}
		switch kind {
		case "VP8X":
			if len(payload) != 10 || width != 0 {
				return fmt.Errorf("%w: malformed WebP extended header", ErrInvalid)
			}
			animated = payload[0]&2 != 0
			width, height = webpUint24(payload[4:7])+1, webpUint24(payload[7:10])+1
			if err := checkDimensions(width, height, maxPixels); err != nil {
				return err
			}
		case "ANIM":
			if !animated || hasAnimation || len(payload) != 6 {
				return fmt.Errorf("%w: malformed WebP animation header", ErrInvalid)
			}
			hasAnimation = true
		case "ANMF":
			if !hasAnimation {
				return fmt.Errorf("%w: WebP frame without animation header", ErrInvalid)
			}
			pixels, err := validateWebPFrame(payload, width, height, remainingPixels)
			if err != nil {
				return err
			}
			remainingPixels -= pixels
			hasFrame = true
		case "VP8 ", "VP8L":
			if hasStill {
				return fmt.Errorf("%w: duplicate WebP image", ErrInvalid)
			}
			hasStill = true
		}
		chunks = rest
	}
	if animated && (!hasFrame || hasStill) {
		return fmt.Errorf("%w: malformed WebP animation", ErrInvalid)
	}
	return nil
}

func webpChunk(data []byte) (kind string, payload, rest []byte, err error) {
	if len(data) < 8 {
		return "", nil, nil, fmt.Errorf("%w: incomplete WebP header", ErrInvalid)
	}
	length := uint64(binary.LittleEndian.Uint32(data[4:8]))
	padded := length + length%2
	if padded > uint64(len(data)-8) {
		return "", nil, nil, fmt.Errorf("%w: truncated WebP chunk", ErrInvalid)
	}
	return string(data[:4]), data[8 : 8+length], data[8+padded:], nil
}

func validateWebPFrame(payload []byte, canvasWidth, canvasHeight uint64, remainingPixels int) (int, error) {
	if len(payload) < 16 || payload[15]&0xfc != 0 {
		return 0, fmt.Errorf("%w: malformed WebP frame header", ErrInvalid)
	}
	x, y := webpUint24(payload[:3])*2, webpUint24(payload[3:6])*2
	width, height := webpUint24(payload[6:9])+1, webpUint24(payload[9:12])+1
	if x+width > canvasWidth || y+height > canvasHeight {
		return 0, fmt.Errorf("%w: WebP frame exceeds canvas", ErrInvalid)
	}
	if err := checkDimensions(width, height, remainingPixels); err != nil {
		return 0, err
	}

	var alpha byte
	var hasImage bool
	frame := payload[16:]
	for chunks := frame; len(chunks) != 0; {
		kind, _, rest, err := webpChunk(chunks)
		if err != nil {
			return 0, err
		}
		switch kind {
		case "ALPH":
			alpha = 1 << 4
		case "VP8 ", "VP8L":
			if hasImage {
				return 0, fmt.Errorf("%w: duplicate WebP frame image", ErrInvalid)
			}
			hasImage = true
		}
		chunks = rest
	}

	// A frame stores the raster chunks without the RIFF and canvas headers.
	header := [30]byte{}
	copy(header[:4], "RIFF")
	binary.LittleEndian.PutUint32(header[4:8], uint32(len(frame)+22))
	copy(header[8:16], "WEBPVP8X")
	binary.LittleEndian.PutUint32(header[16:20], 10)
	header[20] = alpha
	copy(header[24:30], payload[6:12])
	decoded, err := webp.Decode(io.MultiReader(bytes.NewReader(header[:]), bytes.NewReader(frame)))
	if err != nil || uint64(decoded.Bounds().Dx()) != width || uint64(decoded.Bounds().Dy()) != height {
		return 0, fmt.Errorf("%w: malformed WebP frame image", ErrInvalid)
	}
	return int(width * height), nil
}

func webpUint24(data []byte) uint64 {
	return uint64(data[0]) | uint64(data[1])<<8 | uint64(data[2])<<16
}

func validateAVIF(data []byte, maxPixels int) error {
	var brand, dimensions bool
	for len(data) > 0 {
		kind, payload, rest, err := avifBox(data)
		if err != nil {
			return err
		}
		switch kind {
		case "ftyp":
			if len(payload) < 8 || len(payload)%4 != 0 {
				return fmt.Errorf("%w: malformed AVIF brands", ErrInvalid)
			}
			brand = avifBrand(payload[:4])
			for compatible := payload[8:]; !brand && len(compatible) >= 4; compatible = compatible[4:] {
				brand = avifBrand(compatible[:4])
			}
		case "meta", "moov":
			containsDimensions, err := checkAVIFDimensions(kind, payload, maxPixels)
			if err != nil {
				return err
			}
			dimensions = dimensions || containsDimensions
		}
		data = rest
	}
	if !brand || !dimensions {
		return fmt.Errorf("%w: missing AVIF brand or dimensions", ErrInvalid)
	}

	return nil
}

func avifBrand(brand []byte) bool {
	return string(brand) == "avif" || string(brand) == "avis"
}

func avifBox(data []byte) (kind string, payload, rest []byte, err error) {
	if len(data) < 8 {
		return "", nil, nil, fmt.Errorf("%w: truncated AVIF header", ErrInvalid)
	}
	size := uint64(binary.BigEndian.Uint32(data[:4]))
	headerSize := uint64(8)
	switch size {
	case 0:
		size = uint64(len(data))
	case 1:
		if len(data) < 16 {
			return "", nil, nil, fmt.Errorf("%w: truncated AVIF extended header", ErrInvalid)
		}
		size = binary.BigEndian.Uint64(data[8:16])
		headerSize = 16
	}
	if size < headerSize || size > uint64(len(data)) {
		return "", nil, nil, fmt.Errorf("%w: truncated AVIF box", ErrInvalid)
	}
	return string(data[4:8]), data[headerSize:size], data[size:], nil
}

func checkAVIFDimensions(kind string, payload []byte, maxPixels int) (bool, error) {
	switch kind {
	case "ispe":
		if len(payload) < 12 {
			return false, fmt.Errorf("%w: malformed AVIF dimensions", ErrInvalid)
		}
		return true, checkDimensions(uint64(binary.BigEndian.Uint32(payload[4:8])), uint64(binary.BigEndian.Uint32(payload[8:12])), maxPixels)
	case "av01":
		if len(payload) < 28 {
			return false, fmt.Errorf("%w: malformed AVIF track dimensions", ErrInvalid)
		}
		return true, checkDimensions(uint64(binary.BigEndian.Uint16(payload[24:26])), uint64(binary.BigEndian.Uint16(payload[26:28])), maxPixels)
	case "meta":
		if len(payload) < 4 {
			return false, fmt.Errorf("%w: truncated AVIF metadata", ErrInvalid)
		}
		return checkAVIFChildren(payload[4:], maxPixels, "iprp")
	case "iprp":
		return checkAVIFChildren(payload, maxPixels, "ipco")
	case "ipco":
		return checkAVIFChildren(payload, maxPixels, "ispe")
	case "moov":
		return checkAVIFChildren(payload, maxPixels, "trak")
	case "trak":
		return checkAVIFChildren(payload, maxPixels, "mdia")
	case "mdia":
		return checkAVIFChildren(payload, maxPixels, "minf")
	case "minf":
		return checkAVIFChildren(payload, maxPixels, "stbl")
	case "stbl":
		return checkAVIFChildren(payload, maxPixels, "stsd")
	case "stsd":
		if len(payload) < 8 {
			return false, fmt.Errorf("%w: malformed AVIF track", ErrInvalid)
		}
		return checkAVIFChildren(payload[8:], maxPixels, "av01")
	default:
		return false, nil
	}
}

func checkAVIFChildren(data []byte, maxPixels int, childKind string) (bool, error) {
	var dimensions bool
	for len(data) > 0 {
		kind, payload, rest, err := avifBox(data)
		if err != nil {
			return false, err
		}
		if kind == childKind {
			valid, err := checkAVIFDimensions(kind, payload, maxPixels)
			if err != nil {
				return false, err
			}
			dimensions = dimensions || valid
		}
		data = rest
	}
	return dimensions, nil
}
