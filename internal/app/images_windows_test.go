//go:build windows

package app

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestDecodeDownscaledNativeWindows(t *testing.T) {
	t.Parallel()

	// 1. Opaque 1920x1080 JPEG downscaled to 720x405.
	src := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	for y := 0; y < 1080; y++ {
		for x := 0; x < 1920; x++ {
			src.SetRGBA(x, y, color.RGBA{R: 40, G: 120, B: 200, A: 255})
		}
	}
	var jpgBuf bytes.Buffer
	if err := jpeg.Encode(&jpgBuf, src, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	got, err := decodeDownscaledNative(jpgBuf.Bytes(), 720)
	if err != nil {
		t.Fatalf("WIC JPEG decode failed: %v", err)
	}
	if b := got.Bounds(); b.Dx() != 720 || b.Dy() != 405 {
		t.Fatalf("WIC JPEG size = %dx%d, want 720x405", b.Dx(), b.Dy())
	}
	c := got.RGBAAt(360, 200)
	if c.A != 255 || c.B < 180 || c.R > 60 {
		t.Fatalf("WIC JPEG center pixel = %+v, want bluish opaque", c)
	}

	// 2. Transparent 1600x800 PNG downscaled to 400x200 preserving alpha.
	alphaSrc := image.NewRGBA(image.Rect(0, 0, 1600, 800))
	for y := 0; y < 800; y++ {
		for x := 0; x < 800; x++ {
			alphaSrc.SetRGBA(x, y, color.RGBA{R: 128, G: 0, B: 0, A: 128})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, alphaSrc); err != nil {
		t.Fatal(err)
	}
	gotPNG, err := decodeDownscaledNative(pngBuf.Bytes(), 400)
	if err != nil {
		t.Fatalf("WIC PNG decode failed: %v", err)
	}
	if b := gotPNG.Bounds(); b.Dx() != 400 || b.Dy() != 200 {
		t.Fatalf("WIC PNG size = %dx%d, want 400x200", b.Dx(), b.Dy())
	}
	if left := gotPNG.RGBAAt(100, 100); left.A == 0 || left.A == 255 {
		t.Fatalf("WIC PNG semi-transparent pixel alpha = %d, want ~128", left.A)
	}
	if right := gotPNG.RGBAAt(300, 100); right.A != 0 {
		t.Fatalf("WIC PNG transparent pixel alpha = %d, want 0", right.A)
	}

	// 3. Invalid bytes return an error so decodePictureEdgeBytes falls back cleanly.
	if _, err := decodeDownscaledNative([]byte("not-an-image"), 720); err == nil {
		t.Fatal("expected error for invalid image bytes")
	}
}
