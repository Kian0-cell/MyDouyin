package ocr

import (
	"image"
	"image/color"
	"math"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/image/draw"
)

// Region selects which band(s) of a video frame to scan for burned-in subtitles.
type Region int

const (
	RegionAuto       Region = iota // 智能全区（默认：自适应横竖屏博主字幕位，自动锁定跟踪）
	RegionBottom                   // 底部 28%（70%–98%）
	RegionLowerThird               // 中下 38%（50%–88%，竖屏抖音/红果博主高频字幕带）
	RegionUpperMid                 // 中上 46%（10%–56%，解说/综艺/居中花字带）
	RegionFullFrame                // 全屏多带联合（中下 + 中上，全位置无死角）

	RegionTopBottom = RegionFullFrame // backward compatibility alias
)

// RegionLabel returns a short UI label for the selected scan region.
func RegionLabel(r Region) string {
	switch r {
	case RegionBottom:
		return "区域:底部"
	case RegionLowerThird:
		return "区域:中下"
	case RegionUpperMid:
		return "区域:中上"
	case RegionFullFrame:
		return "区域:全屏"
	default:
		return "区域:智能"
	}
}

// NextRegion cycles through available OCR subtitle regions.
func NextRegion(r Region) Region {
	switch r {
	case RegionAuto:
		return RegionLowerThird
	case RegionLowerThird:
		return RegionBottom
	case RegionBottom:
		return RegionUpperMid
	case RegionUpperMid:
		return RegionFullFrame
	default:
		return RegionAuto
	}
}

// BandSpec describes a normalized vertical slice [Y0, Y1] of a video frame.
type BandSpec struct {
	Y0, Y1 float64
	X0, X1 float64
}

// Line represents one OCR-detected text line and its normalized geometry inside the input image.
type Line struct {
	Text      string
	X, Y      float32 // top-left normalized [0..1]
	W, H      float32 // width & height normalized [0..1]
	PixelH    float32 // actual glyph height in pixels
	WordCount int
}

// BandsForFrame returns ordered vertical crop bands to scan for burned-in
// subtitles given the frame aspect ratio, selected Region, and optional locked
// subtitle vertical center (lockedY in (0,1), 0 means unlocked).
func BandsForFrame(w, h int, region Region, lockedY float64, probeSecondary bool) []BandSpec {
	portrait := h > w
	x0, x1 := 0.03, 0.97
	if !portrait {
		x0, x1 = 0.04, 0.96
	}

	switch region {
	case RegionBottom:
		return []BandSpec{{Y0: 0.70, Y1: 0.98, X0: x0, X1: x1}}
	case RegionLowerThird:
		return []BandSpec{{Y0: 0.50, Y1: 0.88, X0: x0, X1: x1}}
	case RegionUpperMid:
		return []BandSpec{{Y0: 0.10, Y1: 0.56, X0: x0, X1: x1}}
	case RegionFullFrame:
		return []BandSpec{
			{Y0: 0.52, Y1: 0.97, X0: x0, X1: x1},
			{Y0: 0.08, Y1: 0.54, X0: x0, X1: x1},
		}
	default: // RegionAuto
		if lockedY > 0.05 && lockedY < 0.95 && !probeSecondary {
			y0 := max(0.03, lockedY-0.17)
			y1 := min(0.98, lockedY+0.17)
			return []BandSpec{{Y0: y0, Y1: y1, X0: x0, X1: x1}}
		}
		if portrait {
			// Vertical Douyin / TikTok / Hongguo bloggers most commonly place
			// burned-in captions between 50%–88% (above the bottom caption area),
			// or in the upper-middle commentary zone 12%–52%.
			bands := []BandSpec{
				{Y0: 0.50, Y1: 0.88, X0: x0, X1: x1},
				{Y0: 0.12, Y1: 0.52, X0: x0, X1: x1},
			}
			return bands
		}
		// Landscape videos: standard bottom + raised dual-line captions, plus upper/center fallback.
		return []BandSpec{
			{Y0: 0.64, Y1: 0.98, X0: x0, X1: x1},
			{Y0: 0.06, Y1: 0.38, X0: x0, X1: x1},
			{Y0: 0.34, Y1: 0.68, X0: x0, X1: x1},
		}
	}
}

// CropBand extracts a BandSpec from src with high-quality BiLinear/CatmullRom
// resampling (auto-upscaling small crops so WinRT OCR sees crisp 36–64px glyphs)
// and returns the RGBA crop + 64-bit visual fingerprint.
func CropBand(src image.Image, spec BandSpec) (*image.RGBA, uint64) {
	if src == nil {
		return nil, 0
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 32 || h < 32 {
		return nil, 0
	}
	x0 := b.Min.X + int(math.Round(float64(w)*spec.X0))
	x1 := b.Min.X + int(math.Round(float64(w)*spec.X1))
	y0 := b.Min.Y + int(math.Round(float64(h)*spec.Y0))
	y1 := b.Min.Y + int(math.Round(float64(h)*spec.Y1))
	cropRect := image.Rect(x0, y0, x1, y1).Intersect(b)
	cw, ch := cropRect.Dx(), cropRect.Dy()
	if cw < 24 || ch < 16 {
		return nil, 0
	}

	// Keep width in an optimal OCR range: upscale small crops (e.g. 360p/sprites)
	// smoothly so glyphs are sharp, and downscale ultra-wide 4K bands to 1280px.
	scale := 1.0
	if cw > 1280 {
		scale = 1280.0 / float64(cw)
	} else if ch < 160 && cw < 960 {
		scale = min(2.4, 180.0/float64(ch))
		if float64(cw)*scale > 1280 {
			scale = 1280.0 / float64(cw)
		}
	}
	outW := max(32, int(math.Round(float64(cw)*scale)))
	outH := max(24, int(math.Round(float64(ch)*scale)))

	dst := image.NewRGBA(image.Rect(0, 0, outW, outH))
	if scale > 1.05 {
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, cropRect, draw.Src, nil)
	} else if scale < 0.98 {
		draw.BiLinear.Scale(dst, dst.Bounds(), src, cropRect, draw.Src, nil)
	} else {
		draw.Copy(dst, image.Point{}, src, cropRect, draw.Src, nil)
	}
	return dst, bandFingerprint(dst)
}

// CropSubtitleBand extracts the primary subtitle region from a full video frame
// and returns an RGBA image along with a lightweight 64-bit visual fingerprint.
func CropSubtitleBand(src image.Image, region Region) (*image.RGBA, uint64) {
	if src == nil {
		return nil, 0
	}
	b := src.Bounds()
	bands := BandsForFrame(b.Dx(), b.Dy(), region, 0, false)
	if len(bands) == 0 {
		return nil, 0
	}
	return CropBand(src, bands[0])
}

// EnhanceHardSubContrast applies gentle unsharp + luma clarity preservation while
// keeping natural anti-aliased glyph edges intact for WinRT OCR (Pass 1).
func EnhanceHardSubContrast(src *image.RGBA) *image.RGBA {
	if src == nil {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	// Add a clean 12px neutral padding around edges so characters near the crop
	// boundary never get clipped by WinRT's line detector.
	const pad = 12
	out := image.NewRGBA(image.Rect(0, 0, w+pad*2, h+pad*2))
	draw.Draw(out, out.Bounds(), &image.Uniform{C: color.RGBA{R: 20, G: 20, B: 24, A: 255}}, image.Point{}, draw.Src)

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := y*src.Stride + x*4
			r := float64(src.Pix[off+0])
			g := float64(src.Pix[off+1])
			bl := float64(src.Pix[off+2])

			// Mild 3x3 unsharp boost on interior pixels to crisp soft H.264/sprite glyphs.
			if x > 0 && x < w-1 && y > 0 && y < h-1 {
				up := (y-1)*src.Stride + x*4
				dn := (y+1)*src.Stride + x*4
				lf := y*src.Stride + (x-1)*4
				rt := y*src.Stride + (x+1)*4
				avgR := float64(int(src.Pix[up+0])+int(src.Pix[dn+0])+int(src.Pix[lf+0])+int(src.Pix[rt+0])) * 0.25
				avgG := float64(int(src.Pix[up+1])+int(src.Pix[dn+1])+int(src.Pix[lf+1])+int(src.Pix[rt+1])) * 0.25
				avgB := float64(int(src.Pix[up+2])+int(src.Pix[dn+2])+int(src.Pix[lf+2])+int(src.Pix[rt+2])) * 0.25
				r = clamp255(r + 0.35*(r-avgR))
				g = clamp255(g + 0.35*(g-avgG))
				bl = clamp255(bl + 0.35*(bl-avgB))
			}

			doff := (y+pad)*out.Stride + (x+pad)*4
			out.Pix[doff+0] = uint8(r)
			out.Pix[doff+1] = uint8(g)
			out.Pix[doff+2] = uint8(bl)
			out.Pix[doff+3] = 255
		}
	}
	return out
}

// IsolateStrokedSubtitles extracts burned-in blogger subtitles (white/yellow/cyan
// text with dark outline, or dark text on a bright subtitle box) and renders them
// as crisp dark ink on a pure white canvas — WinRT OCR's highest-accuracy format
// when the video background is busy or reflective (Pass 2).
func IsolateStrokedSubtitles(src *image.RGBA) *image.RGBA {
	if src == nil {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 16 || h < 12 {
		return nil
	}

	lum := make([]uint8, w*h)
	sat := make([]uint8, w*h)
	warm := make([]bool, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := y*src.Stride + x*4
			r := int(src.Pix[off+0])
			g := int(src.Pix[off+1])
			bl := int(src.Pix[off+2])
			idx := y*w + x
			lum[idx] = uint8((r*77 + g*150 + bl*29) >> 8)
			mx := max(r, max(g, bl))
			mn := min(r, min(g, bl))
			sat[idx] = uint8(mx - mn)
			// Yellow / gold / warm-orange blogger subtitles (very common on Douyin/Bili).
			warm[idx] = r >= 185 && g >= 155 && bl <= 125 && (r-bl) >= 75
		}
	}

	// Compute local min & max luminance within radius 4px (separable horizontal+vertical pass, O(w*h)).
	const rad = 4
	hMin := make([]uint8, w*h)
	hMax := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		row := y * w
		for x := 0; x < w; x++ {
			mn, mx := uint8(255), uint8(0)
			x0, x1 := max(0, x-rad), min(w-1, x+rad)
			for xx := x0; xx <= x1; xx++ {
				v := lum[row+xx]
				if v < mn {
					mn = v
				}
				if v > mx {
					mx = v
				}
			}
			hMin[row+x] = mn
			hMax[row+x] = mx
		}
	}
	localMin := make([]uint8, w*h)
	localMax := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		y0, y1 := max(0, y-rad), min(h-1, y+rad)
		for x := 0; x < w; x++ {
			mn, mx := uint8(255), uint8(0)
			for yy := y0; yy <= y1; yy++ {
				vMin := hMin[yy*w+x]
				vMax := hMax[yy*w+x]
				if vMin < mn {
					mn = vMin
				}
				if vMax > mx {
					mx = vMax
				}
			}
			localMin[y*w+x] = mn
			localMax[y*w+x] = mx
		}
	}

	// Classify foreground subtitle pixels:
	// 1. Bright stroked glyphs (white/light/cyan/yellow fill adjacent to dark stroke/shadow)
	// 2. Dark glyphs inside a bright speech bar/box
	mask := make([]uint8, w*h)
	inkCount := 0
	for i := 0; i < w*h; i++ {
		l := int(lum[i])
		lMin := int(localMin[i])
		lMax := int(localMax[i])
		contrast := l - lMin
		isBrightText := (l >= 185 && contrast >= 68 && lMin <= 135) ||
			(l >= 220 && lMin <= 155 && sat[i] <= 65) ||
			(warm[i] && contrast >= 55 && lMin <= 135)
		isDarkOnBox := l <= 78 && lMax >= 195 && (lMax-l) >= 120
		if isBrightText || isDarkOnBox {
			mask[i] = 1
			inkCount++
		}
	}
	// If almost nothing or >55% of the whole frame lit up (e.g. bright sky), mask isn't reliable.
	ratio := float64(inkCount) / float64(w*h)
	if ratio < 0.002 || ratio > 0.55 {
		return nil
	}

	// Remove isolated noise specks: require >=3 ink neighbors in 3x3 so bright floor
	// reflections next to subtitles never form fake "0" blobs.
	const pad = 16
	out := image.NewRGBA(image.Rect(0, 0, w+pad*2, h+pad*2))
	draw.Draw(out, out.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	for y := 1; y < h-1; y++ {
		for x := 1; x < w-1; x++ {
			idx := y*w + x
			if mask[idx] == 0 {
				continue
			}
			nbr := int(mask[idx-w-1]) + int(mask[idx-w]) + int(mask[idx-w+1]) +
				int(mask[idx-1]) + int(mask[idx+1]) +
				int(mask[idx+w-1]) + int(mask[idx+w]) + int(mask[idx+w+1])
			if nbr < 3 {
				continue
			}
			// Render crisp near-black ink on white canvas.
			doff := (y+pad)*out.Stride + (x+pad)*4
			out.Pix[doff+0] = 14
			out.Pix[doff+1] = 14
			out.Pix[doff+2] = 14
			out.Pix[doff+3] = 255
		}
	}
	return out
}

func clamp255(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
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

var (
	reTimecodeOnly = regexp.MustCompile(`^[\d\s:/\-\.\[\]]+$`)
	reHandleOnly   = regexp.MustCompile(`^[@#][\w\p{Han}\-_.]{1,32}$`)
)

// Watermark / platform chrome keywords that should never be treated as video subtitles.
var watermarkFragments = []string{
	"抖音号", "抖音短视频", "小红书号", "快手号", "微信号", "公众号",
	"bilibili", "douyin", "tiktok", "kuaishou", "xiaohongshu",
	"发一条友善的弹幕", "正在缓冲", "已静音", "倍速播放",
}

// FilterAndJoinLines filters OCR lines by bounding-box geometry and linguistic
// quality, returning the cleaned subtitle string, best quality score [0..1],
// and normalized vertical center Y of the subtitle inside the crop.
func FilterAndJoinLines(lines []Line, imgH int) (text string, score float64, centerY float64) {
	if len(lines) == 0 {
		return "", 0, 0
	}
	type scoredLine struct {
		text  string
		score float64
		yMid  float64
	}
	var good []scoredLine
	for _, ln := range lines {
		// Reject ultra-tiny stray specks or giant background texture hallucinations.
		if imgH > 0 && ln.PixelH > 0 {
			if ln.PixelH < 10 {
				continue
			}
			if ln.PixelH > float32(imgH)*0.62 {
				continue
			}
		}
		clean := CleanSubtitleText(ln.Text)
		if clean == "" {
			continue
		}
		sc := ScoreSubtitleText(clean)
		if sc < 0.48 {
			continue
		}
		good = append(good, scoredLine{
			text:  clean,
			score: sc,
			yMid:  float64(ln.Y + ln.H*0.5),
		})
	}
	if len(good) == 0 {
		return "", 0, 0
	}
	// If multiple lines exist, keep at most the 2 highest-quality lines (most
	// burned-in subtitles are 1–2 lines; keeping 3+ usually pulls in background signs).
	if len(good) > 2 {
		// Keep the top 2 lines closest to the highest-scoring line's vertical band.
		bestIdx := 0
		for i := 1; i < len(good); i++ {
			if good[i].score > good[bestIdx].score {
				bestIdx = i
			}
		}
		refY := good[bestIdx].yMid
		var near []scoredLine
		for _, g := range good {
			if math.Abs(g.yMid-refY) <= 0.34 {
				near = append(near, g)
			}
		}
		if len(near) > 2 {
			near = near[:2]
		}
		good = near
	}
	parts := make([]string, 0, len(good))
	var sumScore, sumY float64
	for _, g := range good {
		parts = append(parts, g.text)
		sumScore += g.score
		sumY += g.yMid
	}
	joined := strings.TrimSpace(strings.Join(parts, " "))
	avgScore := sumScore / float64(len(good))
	// Re-score combined string so two-line coherent sentences get a slight boost.
	if combined := ScoreSubtitleText(joined); combined > avgScore {
		avgScore = combined
	}
	return joined, avgScore, sumY / float64(len(good))
}

// CleanSubtitleText normalizes raw OCR output, removes CJK inter-character spaces
// inserted by Windows OCR, trims edge junk symbols & spurious edge "0"/"O" floor
// reflection blobs, and drops obvious noise.
func CleanSubtitleText(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var kept []string
	for _, line := range lines {
		s := compactCJKSpaces(strings.TrimSpace(line))
		s = trimEdgeGarbage(s)
		s = stripSpuriousEdgeDigits(s)
		s = trimEdgeGarbage(s)
		if isLikelyNoise(s) {
			continue
		}
		kept = append(kept, s)
	}
	return strings.TrimSpace(strings.Join(kept, " "))
}

// stripSpuriousEdgeDigits removes single stray "0"/"O"/"o" characters glued to
// the very start or end of a Chinese sentence by WinRT OCR when a bright tile or
// outline corner sits right next to the subtitle (e.g. "0都帮你查的清清楚楚" -> "都帮你查的清清楚楚",
// "比新款便宜了接近4千多的0" -> "比新款便宜了接近4千多的"), while preserving real
// numbers like "100万", "2026年", "17Pro Max才6千多".
func stripSpuriousEdgeDigits(s string) string {
	runes := []rune(s)
	// Trim leading stray 0 / O / o immediately followed by a Han rune (never valid Chinese sentence start).
	for len(runes) >= 2 && (runes[0] == '0' || runes[0] == 'O' || runes[0] == 'o') && unicode.Is(unicode.Han, runes[1]) {
		runes = runes[1:]
	}
	// Trim trailing stray 0 / O / o immediately preceded by a Han rune (e.g. "接近4千多的0").
	for len(runes) >= 2 {
		last := runes[len(runes)-1]
		prev := runes[len(runes)-2]
		if (last == '0' || last == 'O' || last == 'o') && unicode.Is(unicode.Han, prev) {
			runes = runes[:len(runes)-1]
			continue
		}
		break
	}
	return string(runes)
}

// ScoreSubtitleText evaluates whether OCR output looks like a genuine human
// subtitle (returns [0.0 .. 1.0]) vs WinRT background-texture garble (< 0.48).
func ScoreSubtitleText(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	low := strings.ToLower(s)
	if reTimecodeOnly.MatchString(s) || reHandleOnly.MatchString(s) {
		return 0
	}
	for _, wm := range watermarkFragments {
		if strings.Contains(low, wm) {
			// If the whole line is basically a watermark/ID handle/UI bar, reject it.
			if len([]rune(s)) <= len([]rune(wm))+16 {
				return 0
			}
		}
	}

	var total, hanCommon, hanRare, latin, digit, punct, junk, primitive, weirdInline, pauseMarks int
	for _, r := range s {
		if unicode.IsSpace(r) {
			continue
		}
		total++
		switch {
		case r >= 0x4E00 && r <= 0x9FFF:
			hanCommon++
			if isPrimitiveHanNoise(r) {
				primitive++
			}
		case (r >= 0x3400 && r <= 0x4DBF) || (r >= 0x2E80 && r <= 0x2FDF) || (r >= 0x2F00 && r <= 0x2FD5) || (r >= 0x31C0 && r <= 0x31EF):
			// CJK Extension A & Kangxi radicals — classic WinRT background hallucinations!
			hanRare++
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			latin++
		case r >= '0' && r <= '9':
			digit++
		case unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r):
			hanCommon++
		case isNormalSubtitlePunct(r):
			punct++
			if r == '、' {
				pauseMarks++
			}
		default:
			junk++
			if isWeirdOCRArtifact(r) {
				weirdInline++
			}
		}
	}
	if total < 2 {
		return 0
	}
	valid := hanCommon + latin + digit
	if valid < 2 {
		return 0
	}
	// Reject any short string containing inline OCR garbage symbols like "月^乙步巴" or "严金植物++".
	if weirdInline > 0 && total <= 12 {
		return 0.15
	}
	// Reject choppy background hallucinations with multiple pause marks in a short line ("一这心、叼、蝇手").
	if pauseMarks >= 2 && total <= 10 {
		return 0.20
	}
	// Reject rare-radical / garbage-heavy OCR hallucinations immediately.
	junkRatio := float64(junk+hanRare) / float64(total)
	if junkRatio > 0.25 {
		return 0.15
	}
	if hanCommon > 0 && hanRare >= hanCommon {
		return 0.15
	}
	// Reject strings made almost entirely of primitive 1-2 stroke radicals (丨厂凵一二十口亠)
	// which WinRT emits when scanning plaid shirts, window blinds, or hair.
	if hanCommon > 0 && float64(primitive)/float64(hanCommon) >= 0.70 {
		return 0.22
	}
	// Reject fragmented Latin single-character gibberish ("l 1 i o | c") when no real CJK.
	if hanCommon == 0 && latin > 0 {
		words := strings.Fields(s)
		longWords := 0
		for _, w := range words {
			letters := 0
			for _, r := range w {
				if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
					letters++
				}
			}
			if letters >= 3 {
				longWords++
			}
		}
		if longWords == 0 {
			return 0.20
		}
	}
	// Reject weird symbol/punctuation floods.
	if float64(punct+junk)/float64(total) > 0.42 {
		return 0.25
	}

	// Score genuine subtitle coherence.
	score := 0.52
	validRatio := float64(valid) / float64(total)
	score += 0.25 * validRatio
	if hanCommon >= 4 {
		score += 0.18
	} else if hanCommon >= 2 {
		score += 0.08
	} else if latin >= 6 {
		score += 0.14
	}
	score -= 0.45 * junkRatio
	if hanCommon > 0 && float64(primitive)/float64(hanCommon) > 0.50 {
		score -= 0.22
	}
	// Cap short <=3-char detections below instant-commit threshold (0.72) so they MUST
	// survive 2-frame temporal stability voting — stops transient title/object flashes
	// ("默之地", "称职务") while keeping genuine short subtitles ("换手机了")!
	if valid <= 3 && score > 0.64 {
		score = 0.64
	}
	if score < 0 {
		score = 0
	}
	if score > 1 {
		score = 1
	}
	return score
}

func isWeirdOCRArtifact(r rune) bool {
	switch r {
	case '^', '|', '\\', '_', '*', '=', '+', '<', '>', '{', '}', '¦', '│', '─', '┌', '┐', '└', '┘', '■', '□', '▪', '▫', '●', '○', '◆', '◇', '★', '☆', '°':
		return true
	}
	return false
}

func isPrimitiveHanNoise(r rune) bool {
	switch r {
	case '一', '丨', '丶', '丿', '乙', '亅', '二', '亠', '十', '厂', '广', '凵', '口', '囗',
		'丁', '七', '八', '入', '儿', '几', '刀', '刂', '力', '又', '卜', '匚', '匸', '匕',
		'卩', '厶', '夂', '夊', '宀', '尢', '屮', '巛', '巜', '廴', '廾', '弋', '彐', '彡',
		'彳', '辶', '阝', '钅', '讠', '氵', '亻', '扌', '艹', '罒', '衤', '川', '工', '土', '干', '丫', '丬':
		return true
	}
	return false
}

func isNormalSubtitlePunct(r rune) bool {
	switch r {
	case ',', '.', '?', '!', ':', ';', '-', '\'', '"', '(', ')', '…', '—', '·',
		'，', '。', '？', '！', '：', '；', '、', '“', '”', '‘', '’', '（', '）', '《', '》', '【', '】', '～', '~', '%':
		return true
	}
	return false
}

func trimEdgeGarbage(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		if unicode.IsSpace(r) {
			return true
		}
		switch r {
		case '|', '/', '\\', '_', '^', '*', '`', '=', '+', '<', '>', '[', ']', '{', '}', '¦', '│', '─', '┌', '┐', '└', '┘', '■', '□', '▪', '▫', '●', '○', '◆', '◇', '★', '☆', '°',
			'.', ',', '。', '、', '，', '·', ';', ':', '；', '：', '-', '~', '～':
			return true
		}
		return false
	})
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

// TextOverlap computes the shared-character Dice ratio between a and b so
// near-identical OCR frames with a single misread character (e.g. "啊哈我告妈呀"
// vs "啊呤我告妈呀") merge cleanly instead of creating duplicate subtitle rows.
func TextOverlap(a, b string) float64 {
	if a == b {
		return 1
	}
	ra, rb := []rune(strings.ToLower(a)), []rune(strings.ToLower(b))
	if len(ra) == 0 || len(rb) == 0 {
		return 0
	}
	counts := make(map[rune]int, len(ra))
	for _, r := range ra {
		counts[r]++
	}
	shared := 0
	for _, r := range rb {
		if counts[r] > 0 {
			counts[r]--
			shared++
		}
	}
	return float64(2*shared) / float64(len(ra)+len(rb))
}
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
