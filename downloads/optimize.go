package downloads

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"app/spotnet/media"

	imageoptimizer "github.com/spatie/image-optimizer-go"
)

func imageOptimizer(contentType string) *imageoptimizer.BinaryOptimizer {
	var tool *imageoptimizer.BinaryOptimizer
	switch contentType {
	case "image/jpeg":
		tool = imageoptimizer.Jpegoptim.WithOptions("--auto-mode", "--keep-exif", "--keep-icc")
	case "image/png":
		tool = imageoptimizer.Optipng.WithOptions("-quiet", "-o1")
	case "image/webp":
		tool = imageoptimizer.Cwebp.WithOptions("-lossless", "-exact", "-m", "5", "-metadata", "all")
	case "image/avif":
		if _, err := exec.LookPath("avifdec"); err != nil {
			return nil
		}
		tool = imageoptimizer.Avifenc.WithOptions("--lossless", "--speed", "6", "--jobs", "1")
	default:
		return nil
	}
	if _, err := exec.LookPath(tool.Name()); err != nil {
		return nil
	}
	return tool
}

// Run the in-place optimizer on a private copy. Remember successful attempts
// even when the original is already smaller.
func optimizeImage(ctx context.Context, img media.Image) payload {
	result := payload{data: img.Data, contentType: img.ContentType}
	tool := imageOptimizer(img.ContentType)
	if tool == nil {
		return result
	}
	if !img.CanReencode() {
		result.optimized = true
		return result
	}
	dir, err := os.MkdirTemp("", "spotengine-image-*")
	if err != nil {
		return result
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "cover"+imageKind.extension(img.ContentType))
	if err := os.WriteFile(path, img.Data, 0600); err != nil {
		return result
	}
	chain := imageoptimizer.NewChain(tool)
	chain.Timeout = 2 * time.Second
	chain.Throws = true
	if err := chain.Optimize(ctx, path); err != nil {
		return result
	}
	file, err := os.Open(path)
	if err != nil {
		return result
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, int64(len(img.Data))))
	if err != nil {
		return result
	}
	if len(data) < len(img.Data) && img.AcceptsOptimization(data) {
		result.data = data
	}
	result.optimized = true
	return result
}
