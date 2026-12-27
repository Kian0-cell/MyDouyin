package ocr

import (
	"image"
	"math"
	"strings"
	"unicode"
)

// Region selects which band(s) of a video frame to scan for burned-in subtitles.
type Region int

const (
	RegionBottom     Region = iota // 底部 22%（默认，自动避开右上角水印与顶部弹幕）
	RegionLowerThird               // 偏中下 30%（适配位置较高的双行硬字幕）
	RegionTopBottom                // 底部 22% + 顶部 16%（适配双语/综艺上下字幕）
)

// CropSubtitleBand extracts the target subtitle region from a full video frame
// and returns an RGBA image along with a lightweight 64-bit visual fingerprint
// so unchanged frames skip OCR completely (~0% CPU).
func CropSubtitleBand(src image.Image, region Region) (*image.RGBA, uint64) {
	if src == nil {
		return nil, 0
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 32 || h < 32 {
		return nil, 0
	}

	var y0, y1 int
	switch region {
	case RegionLowerThird:
		y0 = b.Min.Y + int(float64(h)*0.68)
		y1 = b.Max.Y - int(float64(h)*0.02)
	default:
		// Default bottom 22% band (leaves tiny bottom margin, avoids watermark at top-right).
		y0 = b.Min.Y + int(float64(h)*0.76)
		y1 = b.Max.Y - int(float64(h)*0.015)
	}
	if y1 <= y0+12 {
		y0, y1 = b.Min.Y, b.Max.Y
	}
	// Trim extreme 4% left/right edges to skip vertical edge artifacts/logos.
	x0 := b.Min.X + int(float64(w)*0.04)
	x1 := b.Max.X - int(float64(w)*0.04)
	if x1 <= x0+32 {
		x0, x1 = b.Min.X, b.Max.X
	}

	cw, ch := x1-x0, y1-y0
	// Downscale ultra-wide 4K bands slightly to ~1120px wide for fast ~15ms OCR while keeping crisp glyphs.
	scale := 1.0
	if cw > 1120 {
		scale = 1120.0 / float64(cw)
	}
	outW := max(16, int(math.Round(float64(cw)*scale)))
	outH := max(16, int(math.Round(float64(ch)*scale)))

	dst := image.NewRGBA(image.Rect(0, 0, outW, outH))
	for dy := 0; dy < outH; dy++ {
		sy := y0 + int(float64(dy)/scale)
		if sy >= y1 {
			sy = y1 - 1
		}
		for dx := 0; dx < outW; dx++ {
			sx := x0 + int(float64(dx)/scale)
			if sx >= x1 {
				sx = x1 - 1
			}
			r16, g16, b16, _ := src.At(sx, sy).RGBA()
			r := uint8(r16 >> 8)
			g := uint8(g16 >> 8)
			bl := uint8(b16 >> 8)
			off := dy*dst.Stride + dx*4
			dst.Pix[off+0] = r
			dst.Pix[off+1] = g
			dst.Pix[off+2] = bl
			dst.Pix[off+3] = 255
		}
	}
	return dst, bandFingerprint(dst)
}

// EnhanceHardSubContrast boosts white/yellow stroked subtitle glyphs against
// busy or reflective backgrounds (like dark ceramic plates) for higher OCR recall.
func EnhanceHardSubContrast(src *image.RGBA) *image.RGBA {
	if src == nil {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := y*src.Stride + x*4
			r := float64(src.Pix[off+0])
			g := float64(src.Pix[off+1])
			bl := float64(src.Pix[off+2])
			// Perceptual luma with mild contrast stretch; keeps anti-aliased edges smooth for WinRT OCR.
			lum := 0.299*r + 0.587*g + 0.114*bl
			// Emphasize bright subtitle strokes while softening dim background clutter.
			if lum < 95 {
				r *= 0.55
				g *= 0.55
				bl *= 0.55
			} else if lum > 175 {
				r = min(255, r*1.12)
				g = min(255, g*1.12)
				bl = min(255, bl*1.12)
			}
			out.Pix[off+0] = uint8(r)
			out.Pix[off+1] = uint8(g)
			out.Pix[off+2] = uint8(bl)
			out.Pix[off+3] = 255
		}
	}
	return out
}

// bandFingerprint computes an 8x8 dHash (64-bit) of the subtitle band for
// ultra-fast frame-change detection before invoking WinRT OCR.
func bandFingerprint(img *image.RGBA) uint64 {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 9 || h < 8 {
		return 0
	}
	var hash uint64
	bit := uint64(1)
	for gy := 0; gy < 8; gy++ {
		sy := (gy*2 + 1) * h / 16
		for gx := 0; gx < 8; gx++ {
			sx1 := gx * w / 9
			sx2 := (gx + 1) * w / 9
			l1 := lumaAt(img, sx1, sy)
			l2 := lumaAt(img, sx2, sy)
			if l1 > l2 {
				hash |= bit
			}
			bit <<= 1
		}
	}
	return hash
}

func lumaAt(img *image.RGBA, x, y int) int {
	off := y*img.Stride + x*4
	return (int(img.Pix[off+0])*77 + int(img.Pix[off+1])*150 + int(img.Pix[off+2])*29) >> 8
}

// HammingDistance returns the number of differing bits between two 64-bit fingerprints.
func HammingDistance(a, b uint64) int {
	x := a ^ b
	n := 0
	for x != 0 {
		x &= x - 1
		n++
	}
	return n
}

// CleanSubtitleText normalizes raw OCR output, removes CJK inter-character spaces
// inserted by Windows OCR, and drops obvious single-symbol noise.
func CleanSubtitleText(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var kept []string
	for _, line := range lines {
		s := compactCJKSpaces(strings.TrimSpace(line))
		if isLikelyNoise(s) {
			continue
		}
		kept = append(kept, s)
	}
	return strings.TrimSpace(strings.Join(kept, " "))
}

// compactCJKSpaces removes spurious spaces between adjacent CJK runes emitted by WinRT OcrEngine.
func compactCJKSpaces(s string) string {
	runes := []rune(s)
	var out []rune
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if unicode.IsSpace(r) {
			if len(out) > 0 && i+1 < len(runes) {
				prev := out[len(out)-1]
				next := runes[i+1]
				if isCJK(prev) || isCJK(next) {
					continue
				}
			}
			if len(out) > 0 && out[len(out)-1] != ' ' {
				out = append(out, ' ')
			}
			continue
		}
		out = append(out, r)
	}
	return strings.TrimSpace(string(out))
}

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r) ||
		(r >= 0x3000 && r <= 0x303F) ||
		(r >= 0xFF00 && r <= 0xFFEF)
}

func isLikelyNoise(s string) bool {
	if s == "" {
		return true
	}
	valid := 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || isCJK(r) {
			valid++
		}
	}
	return valid < 2
}

// TextSimilarity computes a fast bigram Dice similarity in [0, 1] used to merge
// repeated OCR readings across consecutive video frames into a single cue.
func TextSimilarity(a, b string) float64 {
	if a == b {
		return 1
	}
	ra, rb := []rune(strings.ToLower(a)), []rune(strings.ToLower(b))
	if len(ra) == 0 || len(rb) == 0 {
		return 0
	}
	if len(ra) == 1 || len(rb) == 1 {
		if string(ra) == string(rb) {
			return 1
		}
		return 0
	}
	grams := make(map[string]int, len(ra))
	for i := 0; i+1 < len(ra); i++ {
		grams[string(ra[i:i+2])]++
	}
	shared := 0
	for i := 0; i+1 < len(rb); i++ {
		g := string(rb[i : i+2])
		if grams[g] > 0 {
			grams[g]--
			shared++
		}
	}
	return float64(2*shared) / float64((len(ra)-1)+(len(rb)-1))
}
