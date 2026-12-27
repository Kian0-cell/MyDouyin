//go:build windows && (amd64 || arm64)

package windows

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestSMTCThumbnailCreatesValidWinRTStreamRef(t *testing.T) {
	procCoInitializeEx.Call(0, coinitApartmentThreaded)
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 254, G: 44, B: 85, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	ref := thumbnail(buf.Bytes())
	if ref == 0 {
		t.Fatal("thumbnail() returned 0; Windows SMTC / Smooth will not display logo artwork")
	}
	release(ref)
}
