package app

import (
	"fmt"
	"strings"
	"time"

	"douyin/internal/media"

	"github.com/egoist/mygo/ui"
)

// frameSheetEdge is the most pixels a preview sheet is decoded to a side:
// Bilibili's HD sheets, 4800×2700, come at half their size, a frame 240×135
// for a box at most 200 points wide; every other sheet is smaller and whole.
const frameSheetEdge = 2400

// shortClock formats a duration compactly as "0:00" / "4:20" / "1:02:15" for
// on-bar duration pills ("0:00 - 4:20").
func shortClock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	s := int(d.Round(time.Second) / time.Second)
	if h := s / 3600; h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, (s%3600)/60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// drawModernProgressTrack paints the upgraded progress bar track: subtle contrast
// rim, frosted glass rail, translucent hover reach wash, crisp vertical seek cursor,
// vibrant gradient played fill, and glowing playhead knob. Returns the track's top y
// and height h so callers can overlay chapter dots and ad/sponsor segments seamlessly.
func drawModernProgressTrack(p *ui.Painter, r ui.Rect, f, pointer float32, hot, dragging bool, accent ui.Color) (y, h float32) {
	h = 3.5
	if hot {
		h = 6
	}
	y = r.Y + r.H/2 - h/2
	rad := h / 2
	// Subtle dark contrast halo so the bar reads crisply on bright scenes.
	p.Fill(ui.Rect{X: r.X - 1, Y: y - 1, W: r.W + 2, H: h + 2}, ui.RGBA(0, 0, 0, 0.34), rad+1)
	// Frosted glass unfilled rail.
	p.Fill(ui.Rect{X: r.X, Y: y, W: r.W, H: h}, ui.RGBA(255, 255, 255, 0.24), rad)
	// Translucent reach highlight & vertical cursor hairline while hovering.
	if hot && !dragging {
		if pointer > f {
			p.Fill(ui.Rect{X: r.X, Y: y, W: r.W * pointer, H: h}, ui.RGBA(255, 255, 255, 0.44), rad)
		}
		cx := r.X + r.W*pointer
		p.Fill(ui.Rect{X: cx - 0.75, Y: y - 2, W: 1.5, H: h + 4}, ui.RGBA(255, 255, 255, 0.92), 0.75)
	}
	// Vibrant gradient played fill.
	fw := r.W * f
	if fw > 0.5 {
		p.FillGradient(ui.Rect{X: r.X, Y: y, W: fw, H: h}, ui.LinearGradient{
			From: accent.Mix(white, 0.10), To: accent.Mix(white, 0.28), Angle: 90, Oklab: true,
		}, rad)
	}
	return y, h
}

// drawModernProgressKnob draws the crystal playhead knob over the progress track
// (after chapters & sponsor overlays so the knob always stays on top).
func drawModernProgressKnob(p *ui.Painter, r ui.Rect, y, h, f float32, hot bool, accent ui.Color) {
	kx := r.X + r.W*f
	ky := y + h/2
	if hot {
		const halo = 20
		const rim = 16
		const core = 13
		p.Fill(ui.Rect{X: kx - halo/2, Y: ky - halo/2, W: halo, H: halo}, accent.Alpha(0.32), halo/2)
		p.Fill(ui.Rect{X: kx - rim/2, Y: ky - rim/2, W: rim, H: rim}, ui.RGBA(0, 0, 0, 0.28), rim/2)
		p.Fill(ui.Rect{X: kx - core/2, Y: ky - core/2, W: core, H: core}, white, core/2)
		return
	}
	// At rest: subtle luminous playhead dot so progress position stands out cleanly.
	const restHalo = 11
	const restDot = 7
	p.Fill(ui.Rect{X: kx - restHalo/2, Y: ky - restHalo/2, W: restHalo, H: restHalo}, accent.Alpha(0.28), restHalo/2)
	p.Fill(ui.Rect{X: kx - restDot/2, Y: ky - restDot/2, W: restDot, H: restDot}, white, restDot/2)
}

// progressRangePill floats a compact "0:00 - 4:20" duration capsule right on the
// progress bar's right edge, automatically stepping aside when the hover seekTip
// approaches the right side so the two never overlap.
func progressRangePill(c *ui.Context, key string, w, pointer float32, hot bool, cur, total time.Duration) {
	if total <= 0 || w < 180 {
		return
	}
	if hot && w*(1-pointer) < 125 {
		return
	}
	if cur < 0 {
		cur = 0
	}
	if cur > total {
		cur = total
	}
	ui.Box(c.Key(key)).Absolute().Right(0).Bottom(17).Height(20).Padding(0, 7).Radius(8).Center().
		Background(ui.RGBA(12, 14, 20, 0.72)).Border(1, ui.RGBA(255, 255, 255, 0.14)).
		PassThrough().Children(func() {
		ui.Text(c, shortClock(cur)+" - "+shortClock(total)).
			FontSize(10.5).FontWeight(boldWeight(600)).TextColor(ui.RGBA(255, 255, 255, 0.92)).SingleLine()
	})
}

// seekFrameSize is how large the seek tip shows a picture w×h.
func seekFrameSize(w, h int) (tw, th float32) {
	th = 128
	tw = th * float32(w) / float32(h)
	if tw > 200 { // a landscape video's frames
		tw, th = 200, 200*float32(h)/float32(w)
	}
	return tw, th
}

// seekTip is what floats over a progress bar w wide under the pointer, at
// pointer of it, as bilibili.com's: the frame at t from fr, drawn from im, when
// the video has preview frames, and text, its time and what is there, below.
// It is built in the bar's Children.
func seekTip(c *ui.Context, im *images, fr *media.Frames, w, pointer float32, t time.Duration, text string) {
	seekTipWithTotal(c, im, fr, w, pointer, t, 0, text)
}

// seekTipWithTotal extends seekTip to also show the total duration ("/ 4:20")
// beside the hovered timestamp inside a polished frosted dark-glass capsule.
func seekTipWithTotal(c *ui.Context, im *images, fr *media.Frames, w, pointer float32, t, total time.Duration, text string) {
	if im != nil {
		if url, fx, fy, fw, fh, ok := fr.At(t); ok {
			var src ui.Rect
			bmp := im.getSized(url, min(fr.SheetSize(), frameSheetEdge))
			if bmp != nil {
				bw, bh := bmp.Size()
				k := float32(1)
				if fr.SheetSize() > frameSheetEdge && max(bw, bh) >= frameSheetEdge-1 {
					k = max(float32(bw)/float32(fr.Cols*fr.W), float32(bh)/float32(fr.Rows*fr.H))
				}
				src = ui.Rect{X: float32(fx) * k, Y: float32(fy) * k, W: float32(fw) * k, H: float32(fh) * k}
				if src.X+src.W > float32(bw)+0.5 || src.Y+src.H > float32(bh)+0.5 {
					bmp = nil
				}
			}
			if bmp != nil {
				tw, th := seekFrameSize(fw, fh)
				tx := max(0, min(w-tw, w*pointer-tw/2))
				ui.Box(c.Key("seek-frame")).Absolute().Bottom(52).Left(tx).Width(tw).Height(th).Radius(8).Clip().
					Border(1.2, ui.RGBA(255, 255, 255, 0.68)).
					Shadow(0, 8, 22, -4, ui.RGBA(0, 0, 0, 0.58)).
					PassThrough().Label(tl("预览画面")).Draw(func(p *ui.Painter, r ui.Rect) {
					p.ImageRegion(bmp, src, r, ui.ImageOptions{})
				})
			}
		}
	}
	showTotal := total > 0 && !strings.Contains(text, " · ")
	tipW := float32(64)
	if showTotal {
		tipW = float32(106)
	} else if strings.Contains(text, " · ") {
		tipW = min(max(126, float32(len([]rune(text))*10+26)), min(290, w))
	}
	x := max(0, min(w-tipW, w*pointer-tipW/2))
	ui.Box(c.Key("seek-tip")).Absolute().Bottom(22).Left(x).Width(tipW).Height(25).PaddingX(9).Radius(8).Center().
		Background(ui.RGBA(16, 18, 24, 0.88)).
		Border(1, ui.RGBA(255, 255, 255, 0.18)).
		Shadow(0, 6, 18, -4, ui.RGBA(0, 0, 0, 0.52)).
		PassThrough().Children(func() {
		if showTotal {
			ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl(text)).FontSize(11.5).FontWeight(boldWeight(700)).TextColor(white).SingleLine()
				ui.Text(c, "/ "+shortClock(total)).FontSize(10.5).FontWeight(500).TextColor(ui.RGBA(255, 255, 255, 0.62)).SingleLine()
			})
		} else {
			ui.Text(c, tl(text)).FontSize(11.5).FontWeight(boldWeight(600)).TextColor(white).SingleLine()
		}
	})
}

// miniProgress is bilibili.com's thin line along a stage's foot while its
// controls are hidden (#335): how far the video is, at() of dur, without
// moving the mouse, in fill as the bar's played stretch. It fades in as the
// controls (controlsAlpha) fade out; 小窗 leaves it out, and so does 全屏
// (full) with 全屏隐藏进度条 on (#1513).
func (a *app) miniProgress(c *ui.Context, key string, full bool, at func() time.Duration, dur time.Duration, playing bool, controlsAlpha float32, fill ui.Color) {
	if a.pipOn || full && a.fsHideProgress || dur <= 0 || controlsAlpha >= 0.99 {
		return
	}
	var abStart, abEnd float32 = -1, -1
	var adSegs []adSegment
	if dur > 0 {
		if a.abLoop.hasA && a.abLoop.hasB {
			if s := a.shownVideo(); s != nil && s.v.ID == a.abLoop.slotID {
				abStart = clampF32(float32(a.abLoop.a)/float32(dur), 0, 1)
				abEnd = clampF32(float32(a.abLoop.b)/float32(dur), abStart, 1)
			}
		}
		if a.adSkip.cfg.isEnabled() && len(a.adSkip.segs) > 0 {
			adSegs = a.adSkip.segs
		}
	}
	accent := pal.accent
	ui.Box(c.Key(key)).Absolute().Left(0).Right(0).Bottom(0).Height(3.5).
		Opacity(1 - controlsAlpha).PassThrough().Label(tl("迷你进度条")).
		Draw(func(p *ui.Painter, r ui.Rect) {
			f := max(0, min(1, float32(at())/float32(dur)))
			if playing {
				p.AnimationFrameRate(progressFPS)
			}
			p.Fill(r, ui.RGBA(255, 255, 255, 0.20), 0)
			if abStart >= 0 && abEnd > abStart {
				ax := r.X + r.W*abStart
				aw := max(2, r.W*(abEnd-abStart))
				p.Fill(ui.Rect{X: ax, Y: r.Y, W: aw, H: r.H}, ui.RGBA(56, 189, 248, 0.55), 0)
			}
			drawAdSegmentsOnBar(p, r, r.Y, r.H, dur, adSegs)
			fw := r.W * f
			if fw > 0.5 {
				p.FillGradient(ui.Rect{X: r.X, Y: r.Y, W: fw, H: r.H}, ui.LinearGradient{
					From: accent.Mix(fill, 0.45), To: fill, Angle: 90, Oklab: true,
				}, 0)
				// Subtle luminous leading spark at the playhead
				headX := r.X + fw
				p.Fill(ui.Rect{X: headX - 3, Y: r.Y - 0.5, W: 6, H: r.H + 1}, fill.Alpha(0.45), 2)
			}
		})
}
