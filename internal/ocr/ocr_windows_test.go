//go:build windows && (amd64 || arm64)

package ocr

import (
	"image"
	"image/color"
	"image/draw"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

func TestWindowsNativeWinRTOCRRecognizesChineseSubtitle(t *testing.T) {
	eng, err := Default()
	if err != nil {
		t.Fatalf("WinRT OCR init failed: %v", err)
	}
	// Load system Microsoft YaHei font to render a realistic white-with-black-outline Chinese hard subtitle!
	fontPaths := []string{
		`C:\Windows\Fonts\msyhbd.ttc`,
		`C:\Windows\Fonts\msyh.ttc`,
		`C:\Windows\Fonts\simhei.ttf`,
	}
	var face font.Face
	for _, fp := range fontPaths {
		data, err := os.ReadFile(fp)
		if err != nil {
			continue
		}
		var tt *opentype.Font
		if strings.HasSuffix(strings.ToLower(fp), ".ttc") {
			col, err := opentype.ParseCollection(data)
			if err == nil && col.NumFonts() > 0 {
				tt, _ = col.Font(0)
			}
		} else {
			tt, _ = opentype.Parse(data)
		}
		if tt != nil {
			face, _ = opentype.NewFace(tt, &opentype.FaceOptions{Size: 42, DPI: 72, Hinting: font.HintingFull})
			if face != nil {
				defer face.Close()
				break
			}
		}
	}
	if face == nil {
		t.Skip("no Windows CJK system font available for synthetic subtitle test")
	}

	const sample = "不知道怎么形容的东西"
	img := image.NewRGBA(image.Rect(0, 0, 900, 180))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: color.RGBA{R: 38, G: 38, B: 42, A: 255}}, image.Point{}, draw.Src)

	// Draw black outline + crisp white text (identical to Douyin hard subtitles)
	drawText := func(ox, oy int, col color.Color) {
		d := &font.Drawer{
			Dst:  img,
			Src:  image.NewUniform(col),
			Face: face,
			Dot:  fixed.P(210+ox, 110+oy),
		}
		d.DrawString(sample)
	}
	for dy := -2; dy <= 2; dy++ {
		for dx := -2; dx <= 2; dx++ {
			if dx != 0 || dy != 0 {
				drawText(dx, dy, color.Black)
			}
		}
	}
	drawText(0, 0, color.White)

	t0 := time.Now()
	got, err := eng.RecognizeRGBA(EnhanceHardSubContrast(img))
	elapsed := time.Since(t0)
	if err != nil {
		t.Fatalf("RecognizeRGBA failed: %v", err)
	}
	t.Logf("WinRT OCR recognized %q in %v (want %q)", got, elapsed, sample)
	if sim := TextSimilarity(got, sample); sim < 0.70 {
		t.Fatalf("OCR accuracy too low: got %q, want %q (sim=%.2f)", got, sample, sim)
	}
}
