package video

import (
	"testing"
)

func makeProbeBGRA(pw, ph int, fillR, fillG, fillB byte) []byte {
	buf := make([]byte, pw*ph*4)
	for y := 0; y < ph; y++ {
		for x := 0; x < pw; x++ {
			off := (y*pw + x) * 4
			buf[off] = fillB
			buf[off+1] = fillG
			buf[off+2] = fillR
			buf[off+3] = 255
		}
	}
	return buf
}

func fillRectBGRA(buf []byte, pw, x0, y0, x1, y1 int, r, g, b byte) {
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			off := (y*pw + x) * 4
			buf[off] = b
			buf[off+1] = g
			buf[off+2] = r
			buf[off+3] = 255
		}
	}
}

func TestDetectBlackBarsCornerWatermarkBottomBar(t *testing.T) {
	// Simulates a 1024x576 movie-recap frame (like "白白讲电影") with bright upper
	// picture and a ~11% bottom black bar containing a left-corner logo at x in [5%, 22%].
	pw, ph := blackBarProbeW, blackBarProbeH
	buf := makeProbeBGRA(pw, ph, 190, 150, 90)
	// Bottom 6 probe rows (~11.1%) are black, with a red/gray watermark on far left.
	fillRectBGRA(buf, pw, 0, ph-6, pw, ph, 6, 6, 6)
	fillRectBGRA(buf, pw, 4, ph-5, 20, ph-1, 180, 40, 40)

	cand, valid := detectBlackBarsProbe(buf, pw*4, pw, ph)
	if !valid {
		t.Fatal("expected valid detection on bright movie frame")
	}
	if cand.Top != 0 || cand.Left != 0 || cand.Right != 0 {
		t.Fatalf("unexpected non-bottom trim: %+v", cand)
	}
	if cand.Bottom < 0.09 || cand.Bottom > 0.13 {
		t.Fatalf("bottom fraction = %.3f, want ~0.111", cand.Bottom)
	}

	var tr blackBarTracker
	tr.update(cand, valid) // first observation pends
	tr.update(cand, valid) // second observation confirms
	x0, y0, x1, y1, trimmed, desc := tr.sourceRect(1024, 576)
	if !trimmed || x0 != 0 || y0 != 0 || x1 != 1024 {
		t.Fatalf("sourceRect = (%d,%d,%d,%d) trimmed=%v desc=%q", x0, y0, x1, y1, trimmed, desc)
	}
	if (x1-x0)%8 != 0 || (y1-y0)%8 != 0 {
		t.Fatalf("crop dimensions not 8px aligned: %dx%d", x1-x0, y1-y0)
	}
	if y1 >= 560 || y1 < 504 {
		t.Fatalf("unexpected bottom crop y1=%d for 1024x576", y1)
	}
	t.Logf("bottom watermark bar trimmed: (%d,%d)->(%d,%d) desc=%q", x0, y0, x1, y1, desc)
}

func TestDetectBlackBarsProtectsCenteredSubtitlesAndRescuesImmediately(t *testing.T) {
	pw, ph := blackBarProbeW, blackBarProbeH
	// Start with a clean bottom 11% black bar and confirm trim.
	clean := makeProbeBGRA(pw, ph, 160, 160, 160)
	fillRectBGRA(clean, pw, 0, ph-6, pw, ph, 4, 4, 4)

	var tr blackBarTracker
	c1, ok1 := detectBlackBarsProbe(clean, pw*4, pw, ph)
	if !ok1 || c1.Bottom < 0.09 {
		t.Fatalf("clean bar probe = %+v ok=%v", c1, ok1)
	}
	tr.update(c1, ok1)
	tr.update(c1, ok1)
	if _, _, _, _, trimmed, _ := tr.sourceRect(1920, 1080); !trimmed {
		t.Fatal("expected clean bottom bar to be trimmed")
	}

	// Now a centered subtitle appears inside the bottom black bar (x in [34%, 66%], bottom 5 rows).
	withSub := makeProbeBGRA(pw, ph, 160, 160, 160)
	fillRectBGRA(withSub, pw, 0, ph-6, pw, ph, 4, 4, 4)
	fillRectBGRA(withSub, pw, pw*34/100, ph-5, pw*66/100, ph-1, 245, 245, 245)

	c2, ok2 := detectBlackBarsProbe(withSub, pw*4, pw, ph)
	if !ok2 {
		t.Fatal("expected valid probe with subtitle")
	}
	if c2.Bottom != 0 {
		t.Fatalf("subtitle in bottom bar must halt scan (bottom=%.3f, want 0)", c2.Bottom)
	}
	// Rescue MUST happen on the very first probe (zero delay)!
	tr.update(c2, ok2)
	_, _, _, y1, trimmed, _ := tr.sourceRect(1920, 1080)
	if trimmed || y1 != 1080 {
		t.Fatalf("subtitle rescue was not immediate: trimmed=%v y1=%d", trimmed, y1)
	}
}

func TestDetectBlackBarsCinemaLetterboxAndDarkSceneGuard(t *testing.T) {
	pw, ph := blackBarProbeW, blackBarProbeH
	// 2.35:1 cinema inside 16:9: 6 rows top + 6 rows bottom (~22% total).
	cinema := makeProbeBGRA(pw, ph, 120, 140, 170)
	fillRectBGRA(cinema, pw, 0, 0, pw, 6, 8, 8, 8)
	fillRectBGRA(cinema, pw, 0, ph-6, pw, ph, 8, 8, 8)

	cand, valid := detectBlackBarsProbe(cinema, pw*4, pw, ph)
	if !valid || cand.Top < 0.09 || cand.Bottom < 0.09 {
		t.Fatalf("cinema detection failed: %+v valid=%v", cand, valid)
	}

	var tr blackBarTracker
	tr.update(cand, valid)
	tr.update(cand, valid)
	_, y0, _, y1, trimmed, desc := tr.sourceRect(1920, 1080)
	if !trimmed || y0 <= 0 || y1 >= 1080 || (y1-y0)%8 != 0 {
		t.Fatalf("cinema crop invalid: y0=%d y1=%d trimmed=%v desc=%q", y0, y1, trimmed, desc)
	}

	// Dark fade-to-black frame must NOT trigger valid detection or wipe/overcrop existing trim.
	dark := makeProbeBGRA(pw, ph, 6, 6, 6)
	_, darkValid := detectBlackBarsProbe(dark, pw*4, pw, ph)
	if darkValid {
		t.Fatal("dark fade frame should return valid=false")
	}
	tr.update(blackBarFrac{}, darkValid)
	_, y0After, _, y1After, trimmedAfter, _ := tr.sourceRect(1920, 1080)
	if !trimmedAfter || y0After != y0 || y1After != y1 {
		t.Fatalf("dark scene altered stable crop: before=(%d,%d) after=(%d,%d)", y0, y1, y0After, y1After)
	}
}
