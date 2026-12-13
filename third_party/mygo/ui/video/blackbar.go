package video

import (
	"fmt"
	"math"
	"sync/atomic"
)

const (
	blackBarProbeW = 96
	blackBarProbeH = 54
)

var autoBlackBarTrim atomic.Bool

func init() {
	autoBlackBarTrim.Store(true) // Default ON: tied to Smart Borderless (智能无黑边)
}

// SetAutoBlackBarTrim toggles real-time GPU detection & removal of baked-in
// letterbox/pillarbox black bars inside landscape video frames (with centered
// subtitle protection so burned-in subtitles are never cropped).
func SetAutoBlackBarTrim(on bool) {
	if autoBlackBarTrim.Swap(on) != on {
		bumpSuperResGen()
	}
}

// GetAutoBlackBarTrim reports whether GPU baked-in black-bar removal is enabled.
func GetAutoBlackBarTrim() bool {
	return autoBlackBarTrim.Load()
}

// blackBarFrac stores normalized edge trim fractions in [0, 0.25].
type blackBarFrac struct {
	Left   float32
	Top    float32
	Right  float32
	Bottom float32
}

func (b blackBarFrac) empty() bool {
	return b.Left <= 0 && b.Top <= 0 && b.Right <= 0 && b.Bottom <= 0
}

// detectBlackBarsProbe inspects a small BGRA downsampled probe of a landscape
// video frame and returns normalized letterbox/pillarbox insets.
//
// Design guarantees:
//   - Subtitle protection: top/bottom rows with non-black pixels inside the
//     central subtitle band (x in [26%, 74%]) immediately halt scanning so
//     burned-in subtitles are NEVER cropped.
//   - Corner watermark tolerance: a bottom/top black bar containing only a
//     corner channel logo (e.g. left/right 0..24%) still has >=76% dark full
//     width and >=94% dark center, so it IS cleanly trimmed.
//   - Dark-scene guard: fade-to-black / night frames return valid=false so the
//     caller holds its existing crop without jitter.
func detectBlackBarsProbe(bgra []byte, stride, pw, ph int) (blackBarFrac, bool) {
	if pw < 32 || ph < 18 || stride < pw*4 || len(bgra) < stride*(ph-1)+pw*4 {
		return blackBarFrac{}, false
	}

	const darkThr = 22 // handles TV-range black (16) + H.264 ringing

	// 1. Center brightness guard: reject dark/fade-to-black frames.
	cx0, cx1 := pw*20/100, pw*80/100
	cy0, cy1 := ph*22/100, ph*78/100
	var lumaSum int64
	var brightCount, centerPixels int
	for y := cy0; y < cy1; y++ {
		row := bgra[y*stride:]
		for x := cx0; x < cx1; x++ {
			off := x * 4
			b, g, r := int(row[off]), int(row[off+1]), int(row[off+2])
			mx := r
			if g > mx {
				mx = g
			}
			if b > mx {
				mx = b
			}
			lumaSum += int64(r*77+g*150+b*29) >> 8
			if mx > 26 {
				brightCount++
			}
			centerPixels++
		}
	}
	if centerPixels == 0 || lumaSum/int64(centerPixels) < 18 || brightCount*100 < centerPixels*12 {
		return blackBarFrac{}, false
	}

	// 2. Top & Bottom letterbox scan with centered subtitle guard.
	subX0, subX1 := pw*26/100, pw*74/100
	subW := subX1 - subX0
	maxScanY := ph * 22 / 100
	isBlackRow := func(y int) bool {
		row := bgra[y*stride:]
		darkAll, darkCenter := 0, 0
		for x := 0; x < pw; x++ {
			off := x * 4
			b, g, r := row[off], row[off+1], row[off+2]
			mx := r
			if g > mx {
				mx = g
			}
			if b > mx {
				mx = b
			}
			if mx <= darkThr {
				darkAll++
				if x >= subX0 && x < subX1 {
					darkCenter++
				}
			}
		}
		return darkAll*100 >= pw*76 && darkCenter*100 >= subW*94
	}

	topRows := 0
	for y := 0; y < maxScanY; y++ {
		if isBlackRow(y) {
			topRows++
		} else {
			break
		}
	}
	botRows := 0
	for y := ph - 1; y >= ph-maxScanY; y-- {
		if isBlackRow(y) {
			botRows++
		} else {
			break
		}
	}
	// Ignore tiny 1-row codec padding edges.
	if topRows < 2 {
		topRows = 0
	}
	if botRows < 2 {
		botRows = 0
	}

	// 3. Left & Right pillarbox scan within active vertical span.
	actY0, actY1 := topRows, ph-botRows
	actH := actY1 - actY0
	maxScanX := pw * 18 / 100
	leftCols, rightCols := 0, 0
	if actH >= ph/2 {
		isBlackCol := func(x int) bool {
			dark := 0
			offX := x * 4
			for y := actY0; y < actY1; y++ {
				off := y*stride + offX
				b, g, r := bgra[off], bgra[off+1], bgra[off+2]
				mx := r
				if g > mx {
					mx = g
				}
				if b > mx {
					mx = b
				}
				if mx <= darkThr {
					dark++
				}
			}
			return dark*100 >= actH*92
		}
		for x := 0; x < maxScanX; x++ {
			if isBlackCol(x) {
				leftCols++
			} else {
				break
			}
		}
		for x := pw - 1; x >= pw-maxScanX; x-- {
			if isBlackCol(x) {
				rightCols++
			} else {
				break
			}
		}
		if leftCols < 3 {
			leftCols = 0
		}
		if rightCols < 3 {
			rightCols = 0
		}
	}

	out := blackBarFrac{
		Left:   float32(leftCols) / float32(pw),
		Top:    float32(topRows) / float32(ph),
		Right:  float32(rightCols) / float32(pw),
		Bottom: float32(botRows) / float32(ph),
	}
	// Safety caps: never crop more than 26% vertically or 24% horizontally.
	if sum := out.Top + out.Bottom; sum > 0.26 {
		scale := float32(0.26) / sum
		out.Top *= scale
		out.Bottom *= scale
	}
	if sum := out.Left + out.Right; sum > 0.24 {
		scale := float32(0.24) / sum
		out.Left *= scale
		out.Right *= scale
	}
	return out, true
}

// blackBarTracker temporally stabilizes black-bar detections:
//   - Shrinking a trim (rescuing newly appearing subtitles or bright edges)
//     happens IMMEDIATELY with zero delay.
//   - Growing a trim deeper into black bars requires 2 consecutive matching
//     probes so dark corners / brief shadows never cause jitter.
type blackBarTracker struct {
	frameCount uint64
	cur        blackBarFrac
	pending    blackBarFrac
	hasPending bool
}

func (t *blackBarTracker) reset() {
	t.frameCount = 0
	t.cur = blackBarFrac{}
	t.pending = blackBarFrac{}
	t.hasPending = false
}

func (t *blackBarTracker) shouldProbe() bool {
	t.frameCount++
	if t.frameCount == 2 || t.frameCount == 4 || t.frameCount == 8 {
		return true
	}
	return t.frameCount%20 == 0
}

func (t *blackBarTracker) update(cand blackBarFrac, valid bool) bool {
	if !valid {
		return false
	}
	prev := t.cur
	updateEdge := func(cur, pend, c float32, hasPend bool) (nextCur, nextPend float32) {
		if c < cur {
			// Immediate rescue when content or subtitles appear in trimmed margin.
			return c, c
		}
		if c <= cur+0.005 {
			return cur, cur
		}
		if hasPend && pend > cur+0.005 {
			// Confirmed across 2 probes: advance conservatively to min(pend, c).
			v := pend
			if c < v {
				v = c
			}
			return v, v
		}
		return cur, c
	}
	t.cur.Left, t.pending.Left = updateEdge(t.cur.Left, t.pending.Left, cand.Left, t.hasPending)
	t.cur.Top, t.pending.Top = updateEdge(t.cur.Top, t.pending.Top, cand.Top, t.hasPending)
	t.cur.Right, t.pending.Right = updateEdge(t.cur.Right, t.pending.Right, cand.Right, t.hasPending)
	t.cur.Bottom, t.pending.Bottom = updateEdge(t.cur.Bottom, t.pending.Bottom, cand.Bottom, t.hasPending)
	t.hasPending = true
	return t.cur != prev
}

// sourceRect converts stabilized normalized insets into an 8-pixel-aligned
// source rectangle within [0, inW) x [0, inH) safe for NVIDIA RTX VSR and
// D3D11 VideoProcessorSetStreamSourceRect.
func (t *blackBarTracker) sourceRect(inW, inH int) (x0, y0, x1, y1 int, trimmed bool, desc string) {
	if inW <= inH || inW < 480 || inH < 270 || t.cur.empty() {
		return 0, 0, inW, inH, false, ""
	}
	// Floor(frac * dim) is already conservative because isBlackRow/isBlackCol
	// stops strictly outside the first non-black probe band. Align to even
	// origins and 8-pixel crop dimensions (rounding width/height conservatively
	// inward only when an edge is trimmed so no sliver of black bar remains).
	toPx := func(frac float32, dim int) int {
		if frac <= 0 {
			return 0
		}
		return int(math.Floor(float64(frac)*float64(dim))) &^ 1
	}
	l := toPx(t.cur.Left, inW)
	r := toPx(t.cur.Right, inW)
	top := toPx(t.cur.Top, inH)
	bot := toPx(t.cur.Bottom, inH)

	cw := inW - l - r
	ch := inH - top - bot
	// Align active crop width & height to 8-pixel boundaries for vendor VSR safety.
	if rem := cw & 7; rem != 0 {
		if l > 0 || r > 0 {
			cw -= rem
			if l > 0 && r > 0 {
				l += (rem / 2) &^ 1
			} else if l > 0 {
				l += rem
			}
		} else {
			cw = inW
		}
	}
	if rem := ch & 7; rem != 0 {
		if top > 0 || bot > 0 {
			ch -= rem
			if top > 0 && bot > 0 {
				top += (rem / 2) &^ 1
			} else if top > 0 {
				top += rem
			}
		} else {
			ch = inH
		}
	}
	if cw >= inW-8 && ch >= inH-8 {
		return 0, 0, inW, inH, false, ""
	}
	if cw < inW*72/100 || ch < inH*72/100 {
		return 0, 0, inW, inH, false, ""
	}
	x0, y0, x1, y1 = l, top, l+cw, top+ch
	vPct := int(math.Round(float64(inH-ch) * 100.0 / float64(inH)))
	hPct := int(math.Round(float64(inW-cw) * 100.0 / float64(inW)))
	switch {
	case top > 0 && bot > 0:
		desc = fmt.Sprintf("去上下黑边 -%d%%", vPct)
	case bot > 0:
		desc = fmt.Sprintf("去底黑边 -%d%%", vPct)
	case top > 0:
		desc = fmt.Sprintf("去顶黑边 -%d%%", vPct)
	case l > 0 || r > 0:
		desc = fmt.Sprintf("去左右黑边 -%d%%", hPct)
	default:
		desc = "已去黑边"
	}
	return x0, y0, x1, y1, true, desc
}
