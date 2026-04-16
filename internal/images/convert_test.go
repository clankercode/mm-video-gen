package images

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"
)

func TestNormalizeToWebP_RoundTrip(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, image.Black)
	img.Set(1, 1, image.White)
	var enc bytes.Buffer
	if err := png.Encode(&enc, img); err != nil {
		t.Fatal(err)
	}
	webpBytes, err := NormalizeToWebP(bytes.NewReader(enc.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if len(webpBytes) < 32 {
		t.Fatalf("webp unexpectedly small: %d", len(webpBytes))
	}
	if !strings.HasPrefix(DataURLWebP(webpBytes), "data:image/webp;base64,") {
		t.Fatal("bad data url prefix")
	}
}

func TestWebPToPNGBytes(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	var enc bytes.Buffer
	if err := png.Encode(&enc, img); err != nil {
		t.Fatal(err)
	}
	webpBytes, err := NormalizeToWebP(bytes.NewReader(enc.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	pngBytes, err := WebPToPNGBytes(webpBytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := png.Decode(bytes.NewReader(pngBytes)); err != nil {
		t.Fatalf("png round trip: %v", err)
	}
}

func TestShouldRetryCreateWithPNG(t *testing.T) {
	if !ShouldRetryCreateWithPNG(MiniMaxInvalidParamsCode) {
		t.Fatal("expected 2013 to trigger png retry")
	}
	if ShouldRetryCreateWithPNG(0) || ShouldRetryCreateWithPNG(1008) {
		t.Fatal("unexpected retry")
	}
}
