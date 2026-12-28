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

func loadTestCJKFace(t *testing.T, size float64) font.Face {
	t.Helper()
	fontPaths := []string{
		`C:\Windows\Fonts\msyhbd.ttc`,
		`C:\Windows\Fonts\msyh.ttc`,
		`C:\Windows\Fonts\simhei.ttf`,
	}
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
			face, _ := opentype.NewFace(tt, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
			if face != nil {
				t.Cleanup(func() { face.Close() })
				return face
			}
		}
	}
	t.Skip("no Windows CJK system font available for synthetic subtitle test")
	return nil
}

func fillBusyBackground(img *image.RGBA) {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r := uint8((x*3 + y*5) % 180)
			g := uint8((x*2 + y*7 + 40) % 190)
			bl := uint8((x*5 + y*2 + 80) % 200)
			// Bright stripes simulating reflective clothing / outdoor lighting.
			if ((x + y) / 24 % 2) == 0 {
				r = min(220, r+45)
				g = min(220, g+45)
				bl = min(220, bl+45)
			}
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: bl, A: 255})
		}
	}
}

func drawOutlinedText(img *image.RGBA, face font.Face, text string, x, y int, fill, outline color.Color) {
	drawAt := func(ox, oy int, col color.Color) {
		d := &font.Drawer{
			Dst:  img,
			Src:  image.NewUniform(col),
			Face: face,
			Dot:  fixed.P(x+ox, y+oy),
		}
		d.DrawString(text)
	}
	for dy := -2; dy <= 2; dy++ {
		for dx := -2; dx <= 2; dx++ {
			if dx != 0 || dy != 0 {
				drawAt(dx, dy, outline)
			}
		}
	}
	drawAt(0, 0, fill)
}

func TestWindowsNativeWinRTOCRRecognizesChineseSubtitle(t *testing.T) {
	eng, err := Default()
	if err != nil {
		t.Fatalf("WinRT OCR init failed: %v", err)
	}
	t.Logf("Active WinRT OCR language tag: %q", eng.LanguageTag())
	face := loadTestCJKFace(t, 42)

	const sample = "不知道怎么形容的东西"
	img := image.NewRGBA(image.Rect(0, 0, 900, 180))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: color.RGBA{R: 38, G: 38, B: 42, A: 255}}, image.Point{}, draw.Src)
	drawOutlinedText(img, face, sample, 210, 110, color.White, color.Black)

	t0 := time.Now()
	got, score, centerY, err := eng.RecognizeBandSmart(img)
	elapsed := time.Since(t0)
	if err != nil {
		t.Fatalf("RecognizeBandSmart failed: %v", err)
	}
	t.Logf("WinRT OCR recognized %q (score=%.2f centerY=%.2f) in %v (want %q)", got, score, centerY, elapsed, sample)
	if sim := TextSimilarity(got, sample); sim < 0.75 {
		t.Fatalf("OCR accuracy too low: got %q, want %q (sim=%.2f)", got, sample, sim)
	}
	if score < 0.70 {
		t.Fatalf("expected high quality score >= 0.70, got %.2f", score)
	}
}

func TestWindowsNativeWinRTOCRBloggerMultiZoneAndStyles(t *testing.T) {
	eng, err := Default()
	if err != nil {
		t.Fatalf("WinRT OCR init failed: %v", err)
	}
	face := loadTestCJKFace(t, 38)

	// 1. Portrait 9:16 video with yellow blogger subtitle in mid-lower zone (62% height) over busy background!
	portrait := image.NewRGBA(image.Rect(0, 0, 720, 1280))
	fillBusyBackground(portrait)
	const midLowerSample = "今天带大家看看这款新产品"
	drawOutlinedText(portrait, face, midLowerSample, 120, 794, color.RGBA{R: 255, G: 230, B: 60, A: 255}, color.Black)

	bands := BandsForFrame(720, 1280, RegionAuto, 0, false)
	var gotMid string
	var scoreMid float64
	for _, spec := range bands {
		band, _ := CropBand(portrait, spec)
		txt, sc, _, _ := eng.RecognizeBandSmart(band)
		if sc > scoreMid {
			gotMid, scoreMid = txt, sc
		}
	}
	t.Logf("Portrait mid-lower yellow blogger sub: %q (score=%.2f)", gotMid, scoreMid)
	if sim := TextSimilarity(gotMid, midLowerSample); sim < 0.70 {
		t.Fatalf("missed portrait mid-lower blogger subtitle: got %q, want %q (sim=%.2f)", gotMid, midLowerSample, sim)
	}

	// 2. Portrait 9:16 video with black-on-white-box blogger caption in UPPER-MIDDLE zone (28% height)!
	portraitUpper := image.NewRGBA(image.Rect(0, 0, 720, 1280))
	fillBusyBackground(portraitUpper)
	draw.Draw(portraitUpper, image.Rect(90, 307, 630, 397), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	const upperSample = "实测速度提升非常明显"
	d := &font.Drawer{Dst: portraitUpper, Src: image.NewUniform(color.Black), Face: face, Dot: fixed.P(140, 371)}
	d.DrawString(upperSample)

	var gotUpper string
	var scoreUpper float64
	for _, spec := range bands {
		band, _ := CropBand(portraitUpper, spec)
		txt, sc, _, _ := eng.RecognizeBandSmart(band)
		if sc > scoreUpper {
			gotUpper, scoreUpper = txt, sc
		}
	}
	t.Logf("Portrait upper-mid box blogger sub: %q (score=%.2f)", gotUpper, scoreUpper)
	if sim := TextSimilarity(gotUpper, upperSample); sim < 0.70 {
		t.Fatalf("missed portrait upper-mid blogger subtitle: got %q, want %q (sim=%.2f)", gotUpper, upperSample, sim)
	}

	// 3. Busy background with NO subtitle should NOT produce garbled text passing our threshold.
	empty := image.NewRGBA(image.Rect(0, 0, 900, 200))
	fillBusyBackground(empty)
	gotEmpty, scoreEmpty, _, _ := eng.RecognizeBandSmart(empty)
	t.Logf("No-subtitle busy background: %q (score=%.2f)", gotEmpty, scoreEmpty)
	if gotEmpty != "" && scoreEmpty >= 0.65 {
		t.Fatalf("expected busy background with no subtitle to be rejected, got %q (score=%.2f)", gotEmpty, scoreEmpty)
	}
}

func TestScoreSubtitleTextRejectsGarbleAndWatermarks(t *testing.T) {
	bad := []string{
		"",
		"00:11 / 01:06",
		"@张三官方号",
		"抖音号 8812345",
		"丨厂凵一二",
		"亠0",
		"月^乙步巴",
		"严金植物++",
		"一这心、叼、蝇手",
		"l 1 | i o",
		"|||///___^^^",
		"㐀㐁㐂㐃", // CJK Extension A hallucinations
	}
	for _, s := range bad {
		if sc := ScoreSubtitleText(s); sc >= 0.48 {
			t.Errorf("ScoreSubtitleText(%q) = %.2f, want < 0.48", s, sc)
		}
	}

	// Spurious edge "0" / "。" artifacts must be stripped cleanly while preserving real numbers.
	cleanCases := map[string]string{
		"0都帮你查的清清楚楚":      "都帮你查的清清楚楚",
		"0啊哈我告妈呀":         "啊哈我告妈呀",
		"。怎么不买最新款":        "怎么不买最新款",
		"比新款便宜了接近4千多的0":   "比新款便宜了接近4千多的",
		"我这台苹果17Pro Max才6千多": "我这台苹果17Pro Max才6千多",
		"2026年最新实测对比":     "2026年最新实测对比",
	}
	for raw, want := range cleanCases {
		if got := CleanSubtitleText(raw); got != want {
			t.Errorf("CleanSubtitleText(%q) = %q, want %q", raw, got, want)
		}
	}

	// Short <=3-char detections must stay below instant-commit threshold (0.72) so they require 2-frame voting.
	for _, short := range []string{"默之地", "称职务"} {
		if sc := ScoreSubtitleText(short); sc >= 0.72 {
			t.Errorf("short fragment ScoreSubtitleText(%q) = %.2f, want < 0.72", short, sc)
		}
	}

	// Near-duplicate OCR readings with 1-char typo must overlap >= 0.72 for merging.
	if ov := TextOverlap("啊哈我告妈呀", "啊呤我告妈呀"); ov < 0.72 {
		t.Errorf("TextOverlap single-typo = %.2f, want >= 0.72", ov)
	}

	good := []string{
		"今天带大家看看这款新产品",
		"Welcome to the next chapter",
		"这个方法真的太好用了",
		"2026年最新实测对比",
		"都帮你查的清清楚楚",
	}
	for _, s := range good {
		if sc := ScoreSubtitleText(s); sc < 0.70 {
			t.Errorf("ScoreSubtitleText(%q) = %.2f, want >= 0.70", s, sc)
		}
	}
}
