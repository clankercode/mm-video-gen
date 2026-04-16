// Package images normalizes raster inputs to WebP for queue storage and builds data URLs for the MiniMax API.
package images

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"

	"github.com/skrashevich/go-webp"
)

// MaxMiniMaxImageBytes is the documented upper bound for a single input image (before Base64 in JSON).
const MaxMiniMaxImageBytes = 20 * 1024 * 1024

// DefaultWebPQuality is lossy VP8 quality [0,100].
const DefaultWebPQuality float32 = 80

// MiniMaxInvalidParamsCode is returned for invalid input parameters (retry PNG data URL per product policy).
const MiniMaxInvalidParamsCode = 2013

// NormalizeToWebP decodes any supported raster format and re-encodes as lossy WebP.
func NormalizeToWebP(r io.Reader) ([]byte, error) {
	img, _, err := image.Decode(r)
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}
	var buf bytes.Buffer
	if err := webp.Encode(&buf, img, &webp.Options{Lossy: true, Quality: DefaultWebPQuality}); err != nil {
		return nil, fmt.Errorf("encode webp: %w", err)
	}
	out := buf.Bytes()
	if len(out) > MaxMiniMaxImageBytes {
		return nil, fmt.Errorf("webp size %d exceeds MiniMax limit %d", len(out), MaxMiniMaxImageBytes)
	}
	return out, nil
}

// WebPToPNGBytes decodes WebP bytes and encodes PNG (for API fallback).
func WebPToPNGBytes(webpBytes []byte) ([]byte, error) {
	img, err := webp.Decode(bytes.NewReader(webpBytes))
	if err != nil {
		return nil, fmt.Errorf("decode webp: %w", err)
	}
	rgba := toRGBA(img)
	var buf bytes.Buffer
	if err := png.Encode(&buf, rgba); err != nil {
		return nil, fmt.Errorf("encode png: %w", err)
	}
	out := buf.Bytes()
	if len(out) > MaxMiniMaxImageBytes {
		return nil, fmt.Errorf("png size %d exceeds MiniMax limit %d", len(out), MaxMiniMaxImageBytes)
	}
	return out, nil
}

func toRGBA(img image.Image) *image.RGBA {
	b := img.Bounds()
	rgba := image.NewRGBA(b)
	draw.Draw(rgba, b, img, b.Min, draw.Src)
	return rgba
}

// DataURLWebP returns a data URL for MiniMax first_frame_image (documented WebP support).
func DataURLWebP(webpBytes []byte) string {
	return "data:image/webp;base64," + base64.StdEncoding.EncodeToString(webpBytes)
}

// DataURLPNG returns a data URL for PNG fallback.
func DataURLPNG(pngBytes []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
}

// ShouldRetryCreateWithPNG reports whether the create response suggests retrying with PNG encoding.
func ShouldRetryCreateWithPNG(statusCode int) bool {
	return statusCode == MiniMaxInvalidParamsCode
}
