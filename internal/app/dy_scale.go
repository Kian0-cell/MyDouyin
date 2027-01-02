package app

import (
	"fmt"
	"math"
	"time"

	"douyin/internal/xo"
	"github.com/egoist/mygo/ui"
)

// dyScaleMode controls how a Douyin/TikTok live stream or video fills its stage (#455).
type dyScaleMode uint8

const (
	dyScaleFit dyScaleMode = iota
	dyScaleCover
	dyScaleStretch
	dyScale125
	dyScale150
	dyScale175
	dyScale200
)

const (
	dyZoomMin  float32 = 1.0
	dyZoomMax  float32 = 4.0
	dyZoomStep float32 = 0.1
)

type dyZoomState struct {
	zoom     float32
	panX     float32
	panY     float32
	dragX    float32
	dragY    float32
	dragging bool
	crop     *dyCropState
}

func (a *app) dyZoom() *dyZoomState { return &a.zoomState }

func (st *dyZoomState) pan(dx, dy float32) {
	st.crop = nil
	st.panX += dx
	st.panY += dy
}

func (a *app) hasCustomZoom() bool {
	return a.dyZoom().zoom > 1.005
}

func (a *app) effectiveVideoZoom() float32 {
	if st := a.dyZoom(); st.zoom > 1.005 {
		return st.zoom
	}
	return a.dyScale.option().zoom
}

func (a *app) resetVideoZoom() {
	a.zoomState = dyZoomState{zoom: dyZoomMin}
	a.dyScale = dyScaleFit
}

// zoomTo zooms st to z, within dyZoomMin..dyZoomMax: back at the least
// zoom, the picture is centered again.
func (st *dyZoomState) zoomTo(z float32) {
	st.crop = nil
	z = max(dyZoomMin, min(dyZoomMax, z))
	if z <= 1.01 {
		z = dyZoomMin
		st.panX, st.panY = 0, 0
	}
	st.zoom = float32(math.Round(float64(z)*100) / 100)
}

// level is st's zoom, 1 for one never zoomed.
func (st *dyZoomState) level() float32 { return max(st.zoom, dyZoomMin) }

// zoomed reports whether st shows the picture larger than its stage.
func (st *dyZoomState) zoomed() bool { return st.zoom > 1.005 }

// unzoom sets the picture back to its stage, centered, for a live room
// entered or left (#933). 智能去黑边 stays on.
func (st *dyZoomState) unzoom() {
	st.zoom, st.panX, st.panY, st.dragging = dyZoomMin, 0, 0, false
}

func zoomToast(z float32) string {
	return fmt.Sprintf("画面缩放：%d%%", int(math.Round(float64(z)*100)))
}

func (a *app) setVideoZoom(z float32) {
	st := a.dyZoom()
	st.zoomTo(z)
	if !st.zoomed() && a.dyScale.option().zoom > 1 {
		a.dyScale = dyScaleFit
	}
	if !a.scaleOpen { // its menu shows the zoom, and the toast would lie over the menu's buttons
		a.toast = zoomToast(st.zoom)
	}
}

// wheelZoom is the zoom z goes to for ev, a Ctrl/Cmd+Wheel turn or a
// trackpad pinch (#484, #933), and whether ev is one: a gesture that
// changes nothing, as a scroll's momentum, still is, and leaves z.
func wheelZoom(ev ui.InputEvent, z float32) (float32, bool) {
	switch ev.Kind {
	case ui.InputZoom:
		if ev.Scale <= 0 {
			return z, false
		}
		return z * ev.Scale, true
	case ui.InputScroll:
		if ev.Mods&(ui.Ctrl|ui.Super) == 0 {
			return z, false
		}
		if ev.Momentum || ev.DY == 0 {
			return z, true
		}
		if ev.Precise {
			return z - ev.DY/160, true
		}
		return z + onOff(ev.DY < 0, dyZoomStep, -dyZoomStep), true
	default:
		return z, false
	}
}

// handleVideoZoomInput intercepts Ctrl/Cmd+Wheel and trackpad pinch gestures
// over the Douyin/TikTok video stage so they zoom the video instead of stepping
// to the previous/next feed item (#484).
func (a *app) handleVideoZoomInput(ev ui.InputEvent) bool {
	z := a.effectiveVideoZoom()
	next, ok := wheelZoom(ev, z)
	if ok && next != z {
		a.setVideoZoom(next)
	}
	return ok
}

// unzoomLiveRooms sets the picture back to its stage as s shows in place
// of what showed, if either is a live room (#933): a zoom and pan fit the
// room they were made in. A video keeps the zoom the one before had.
func (a *app) unzoomLiveRooms(s *slot) {
	was := a.zoomSlot
	a.zoomSlot = s
	if was != s && (was != nil && was.v.Live != nil || s != nil && s.v.Live != nil) {
		a.dyZoom().unzoom()
	}
}

type dyScaleOption struct {
	mode  dyScaleMode
	label string
	fit   ui.Fit
	zoom  float32
}

var dyScaleOptions = []dyScaleOption{
	{mode: dyScaleFit, label: "适应", fit: ui.Contain, zoom: 1},
	{mode: dyScaleCover, label: "铺满", fit: ui.Cover, zoom: 1},
	{mode: dyScaleStretch, label: "拉伸", fit: ui.FillBox, zoom: 1},
	{mode: dyScale125, label: "125%", fit: ui.Contain, zoom: 1.25},
	{mode: dyScale150, label: "150%", fit: ui.Contain, zoom: 1.5},
	{mode: dyScale175, label: "175%", fit: ui.Contain, zoom: 1.75},
	{mode: dyScale200, label: "200%", fit: ui.Contain, zoom: 2},
}

func (m dyScaleMode) option() dyScaleOption {
	if int(m) < len(dyScaleOptions) {
		return dyScaleOptions[m]
	}
	return dyScaleOptions[0]
}

func (m dyScaleMode) fit() ui.Fit     { return m.option().fit }
func (m dyScaleMode) isDefault() bool { return m == dyScaleFit }

// renderStageVideo paints the stage video using the active dyScale mode and
// any Ctrl/Cmd+Wheel zoom & pan (#455, #484), strictly clipping enlarged frames
// to the stage bounds.
func (a *app) renderStageVideo(c *ui.Context, vp videoPlayer, defaultFit ui.Fit, viewport ui.Element, radius float32) {
	a.renderStageVideoSized(c, vp, defaultFit, viewport, 0, 0, radius)
}

// renderStageVideoSized is renderStageVideo with explicit feed metadata dimensions
// (fallbackW, fallbackH) so Frame 0 after switching videos immediately fills the
// stage with zero bordered flash while DXVA decodes the opening frame.
func (a *app) renderStageVideoSized(c *ui.Context, vp videoPlayer, defaultFit ui.Fit, viewport ui.Element, fallbackW, fallbackH int, radius float32) {
	st := a.dyZoom()
	if st.crop != nil && a.renderSmartCrop(c, vp, viewport, radius) {
		xo.SetSmartWarp(1, 1)
		return
	}
	if a.dyScale.isDefault() && !a.hasCustomZoom() {
		if a.renderAutoLandscapeCrop(c, vp, viewport, radius) {
			return
		}
		a.renderSmartAnimatedVideo(c, &a.mainVideo, vp, defaultFit, viewport, fallbackW, fallbackH, radius)
		return
	}
	xo.SetSmartWarp(1, 1)
	zoom := a.effectiveVideoZoom()
	fit := a.dyScale.fit()
	renderScaledVideoWithPanAnchored(c, &a.mainVideo, vp, fit, zoom, &st.panX, &st.panY, viewport, radius, 0.5)
}

// renderSmartVideo paints a video player (used by B站 / YouTube) with the same
// 0%-crop GPU non-linear panorama / smooth zoom Smart Borderless animation.
func (a *app) renderSmartVideo(c *ui.Context, surface *nativeSurface, vp videoPlayer, defaultFit ui.Fit, viewport ui.Element, fallbackW, fallbackH int, radius float32) {
	a.renderSmartAnimatedVideo(c, surface, vp, defaultFit, viewport, fallbackW, fallbackH, radius)
}

// renderSmartAnimatedVideo animates smoothly between ui.Contain, 0%-crop GPU
// non-linear panorama (ui.FillBox + xo.SetSmartWarp center-1:1 shader), and
// uniform ui.Cover (mild / force_cover).
//
// Crucially, it animates a normalized blend `smartT` in [0, 1] starting at
// t=0ms when the comments drawer opens/closes (using LayoutBounds to determine
// the target axis), so at t=180ms when the comments drawer finishes retracting,
// the video is ALREADY 100% edge-to-edge with ZERO trailing black bars!
func (a *app) renderSmartAnimatedVideo(c *ui.Context, surface *nativeSurface, vp videoPlayer, defaultFit ui.Fit, viewport ui.Element, fallbackW, fallbackH int, radius float32) {
	if !viewport.Valid() || vp == nil {
		xo.SetSmartWarp(1, 1)
		surface.videoFit(c, vp, defaultFit, ui.Element{}, radius).Fill().Fit(defaultFit)
		return
	}
	b := viewport.Bounds()
	lb := viewport.LayoutBounds()
	if b.W <= 0 || b.H <= 0 {
		b = lb
	}
	if lb.W <= 0 || lb.H <= 0 {
		lb = b
	}
	vidW, vidH := vp.Size()
	if vidW <= 0 || vidH <= 0 {
		vidW, vidH = fallbackW, fallbackH
	}
	mode := a.borderlessMode()
	if b.W <= 0 || b.H <= 0 || vidW <= 0 || vidH <= 0 {
		xo.SetSmartWarp(1, 1)
		surface.videoFit(c, vp, defaultFit, ui.Element{}, radius).Fill().Fit(defaultFit)
		return
	}

	wantSmart := float32(0)
	wantCover := float32(0)
	if defaultFit == ui.FillBox {
		wantSmart = 1
	} else if defaultFit == ui.Cover {
		wantSmart = 1
		wantCover = 1
	}

	lastVP := ui.Local(viewport, "sbf-vp", func() videoPlayer { return nil })
	lastMode := ui.Local(viewport, "sbf-mode", func() string { return mode })
	dur := videoSheetMotion.Duration // exact 180ms lockstep with comments drawer open/close
	snap := false
	if *lastVP != vp {
		*lastVP = vp
		*lastMode = mode
		snap = true // instant Frame-0 snap on video switch (zero bordered flash!)
	} else if *lastMode != mode {
		*lastMode = mode
		dur = 260 * time.Millisecond // smooth visible glide when switching mode in Settings
	}
	if snap {
		viewport.Jump("sbf-t", wantSmart)
		viewport.Jump("sbf-cm", wantCover)
	}
	anim := ui.Animation{Duration: dur, Ease: smoothstep}
	smartT := viewport.AnimateTo("sbf-t", wantSmart, anim)
	coverMix := viewport.AnimateTo("sbf-cm", wantCover, anim)

	containS := min(b.W/float32(vidW), b.H/float32(vidH))
	containW := float32(vidW) * containS
	containH := float32(vidH) * containS

	// FillBox (0%-crop GPU panorama) only expands along the target gap axis of
	// the final layout bounds so during a comments-close slide (1440 -> 1760 -> 1900)
	// the picture scales up cleanly 1:1 until crossing 1760, then glides seamlessly
	// edge-to-edge and finishes at 1900x990 at the EXACT millisecond comments close!
	vidAR := float32(vidW) / float32(vidH)
	targetAR := lb.W / lb.H
	fillW, fillH := containW, containH
	if targetAR >= vidAR {
		if b.W > containW {
			fillW = b.W
		}
	} else {
		if b.H > containH {
			fillH = b.H
		}
	}
	coverS := max(b.W/float32(vidW), b.H/float32(vidH))
	coverW, coverH := float32(vidW)*coverS, float32(vidH)*coverS

	targetW := fillW + (coverW-fillW)*coverMix
	targetH := fillH + (coverH-fillH)*coverMix
	curW := containW + (targetW-containW)*smartT
	curH := containH + (targetH-containH)*smartT

	// Update GPU non-linear panorama warp so center stays exact 1:1 while edges fill smoothly.
	warpX, warpY := float32(1), float32(1)
	if curW > 0 && curH > 0 {
		curAR := curW / curH
		if curAR > vidAR*1.001 {
			warpX = curAR / vidAR
		} else if vidAR > curAR*1.001 {
			warpY = vidAR / curAR
		}
	}
	xo.SetSmartWarp(warpX, warpY)

	// Fast path 1: untouched Contain (portrait, off mode, comments open after transition).
	if smartT < 0.001 || (math.Abs(float64(curW-containW)) < 0.5 && math.Abs(float64(curH-containH)) < 0.5) {
		surface.videoFit(c, vp, ui.Contain, ui.Element{}, radius).Fill().Fit(ui.Contain)
		return
	}

	// Fast path 2: settled 0%-crop GPU panorama (smart_full). Using .Fill().Fit(ui.FillBox)
	// tracks the exact current-frame viewport size with zero 1-frame Bounds() lag!
	if smartT >= 0.999 && coverMix <= 0.001 && math.Abs(float64(curW-b.W)) < 0.5 && math.Abs(float64(curH-b.H)) < 0.5 {
		surface.videoFit(c, vp, ui.FillBox, ui.Element{}, radius).Fill().Fit(ui.FillBox)
		return
	}

	// Render clipped stage box with exact animated (curW, curH) centered in stage.
	stage := ui.Box(c.Key("dy-scale-stage")).Fill().Clip().PassThrough()
	stage.Draw(func(p *ui.Painter, r ui.Rect) {
		if math.Abs(float64(r.W-b.W)) > 0.5 || math.Abs(float64(r.H-b.H)) > 0.5 {
			p.After(0)
		}
	})
	stage.Children(func() {
		el := surface.videoFit(c, vp, ui.FillBox, stage, radius).Fit(ui.FillBox)
		el.Absolute().Left((b.W-curW)/2).Top((b.H-curH)/2).Size(curW, curH)
	})
}

func renderScaledVideo(c *ui.Context, surface *nativeSurface, vp videoPlayer, mode dyScaleMode, viewport ui.Element, radius float32) {
	opt := mode.option()
	renderScaledVideoWithPanAnchored(c, surface, vp, opt.fit, opt.zoom, nil, nil, viewport, radius, 0.5)
}

func renderScaledVideoWithPan(c *ui.Context, surface *nativeSurface, vp videoPlayer, fit ui.Fit, zoom float32, panX, panY *float32, viewport ui.Element, radius float32) {
	renderScaledVideoWithPanAnchored(c, surface, vp, fit, zoom, panX, panY, viewport, radius, 0.5)
}

func renderScaledVideoWithPanAnchored(c *ui.Context, surface *nativeSurface, vp videoPlayer, fit ui.Fit, zoom float32, panX, panY *float32, viewport ui.Element, radius, vAnchor float32) {
	if zoom <= 1 {
		if panX != nil {
			*panX = 0
		}
		if panY != nil {
			*panY = 0
		}
		surface.videoFit(c, vp, fit, ui.Element{}, radius).Fill().Fit(fit)
		return
	}
	if vAnchor <= 0 || vAnchor >= 1 {
		vAnchor = 0.5
	}
	stage := ui.Box(c.Key("dy-scale-stage")).Fill().Clip().PassThrough()
	// Prefer live animated visual Bounds() over static LayoutBounds() so during
	// the 180ms comments-drawer Width transition the zoomed video tracks the
	// actual shrinking/expanding width frame-by-frame with zero black-bar flash!
	var last ui.Rect
	if viewport.Valid() {
		last = viewport.Bounds()
	}
	if last.W <= 0 || last.H <= 0 {
		last = stage.Bounds()
	}
	if last.W <= 0 || last.H <= 0 {
		last = stage.LayoutBounds()
	}
	stage.Draw(func(p *ui.Painter, r ui.Rect) {
		if math.Abs(float64(r.W-last.W)) > 0.5 || math.Abs(float64(r.H-last.H)) > 0.5 {
			p.After(0)
		}
	})
	stage.Children(func() {
		el := surface.videoFit(c, vp, fit, stage, radius).Fit(fit)
		if last.W > 0 && last.H > 0 {
			zw, zh := last.W*zoom, last.H*zoom
			overY := max(0, zh-last.H)
			var ox, oy float32
			if panX != nil && panY != nil {
				limitX := max(0, (zw-last.W)/2)
				minOY, maxOY := -overY*(1-vAnchor), overY*vAnchor
				*panX = max(-limitX, min(*panX, limitX))
				*panY = max(minOY, min(*panY, maxOY))
				ox, oy = *panX, *panY
			}
			el.Absolute().Left((last.W-zw)/2+ox).Top((last.H-zh)*vAnchor+oy).Size(zw, zh)
		} else {
			el.Fill()
		}
	})
}

// dyScaleCompact reports whether the 画面 chip should use its short label so it
// fits alongside sibling controls on narrower stages (live bars have a wider
// base because of the live viewer badge, 弹幕, and 互动 chips).
func dyScaleCompact(w float32, live bool) bool {
	if w <= 0 {
		return false
	}
	if live {
		return w < 900
	}
	return w < 700
}

// scaleMenu renders the 画面 scale/aspect/zoom selector chip and popover in the
// Douyin/TikTok player bar for both live streams and VOD videos (#455, #484).
func (a *app) scaleMenu(c *ui.Context, w float32, live bool) {
	opt := a.dyScale.option()
	customZoom := a.hasCustomZoom()
	activeLabel := opt.label
	smart := a.dyZoom().crop != nil
	if smart {
		activeLabel = "智能去黑边"
	} else if customZoom {
		activeLabel = fmt.Sprintf("%d%%", int(math.Round(float64(a.effectiveVideoZoom())*100)))
	}
	active := !a.dyScale.isDefault() || customZoom || smart
	compact := dyScaleCompact(w, live)
	shown := "画面"
	if active && !compact {
		shown = "画面 · " + activeLabel
	}
	b := ui.ButtonBase(c.Key("scale")).Height(28).PaddingX(10).Radius(8).Center().FocusRing(false).Label(tl("画面：" + activeLabel)).Tooltip(tl("画面：" + activeLabel))
	if b.Hovered() || a.scaleOpen {
		b.Background(ui.RGBA(255, 255, 255, 0.12))
	}
	color := ui.RGBA(255, 255, 255, 0.55)
	if active || a.scaleOpen {
		color = white
	}
	b.Children(func() {
		ui.Text(c, tl(shown)).FontSize(12.5).FontWeight(boldWeight(600)).TextColor(color).SingleLine()
	})
	if b.Clicked() {
		a.scaleOpen = !a.scaleOpen
		if a.scaleOpen {
			a.qualityOpen, a.speedOpen, a.volumeOpen, a.dmSettingsOpen, a.chaptersOpen, a.subtitleOpen = false, false, false, false, false, false
		}
	}
	a.barMenu(c, "scale-menu", b, &a.scaleOpen, 248, func() {
		if choice(c, "智能去黑边", smart).Clicked() {
			a.resetVideoZoom()
			if !smart {
				a.dyZoom().crop = &dyCropState{}
			}
			a.scaleOpen = false
		}
		for _, row := range [][]dyScaleOption{dyScaleOptions[:3], dyScaleOptions[3:]} {
			ui.Row(c).Children(func() {
				for _, o := range row {
					if choice(c, o.label, !smart && !customZoom && o.mode == a.dyScale).Grow(1).Clicked() {
						a.resetVideoZoom()
						a.dyScale = o.mode
						a.scaleOpen = false
					}
				}
			})
		}
		zoom := a.effectiveVideoZoom()
		button := func(label, text string, enabled bool) bool {
			b := ui.ButtonBase(c.Key(label)).Label(tl(label)).Height(30).Grow(1).Radius(7).Center().Disabled(!enabled)
			if enabled && (b.Hovered() || b.FocusVisible()) {
				b.Background(vid.press)
			}
			b.Children(func() {
				ui.Text(c, tl(text)).FontSize(14).TextColor(onOff(enabled, vid.text, vid.faint))
			})
			return b.Clicked()
		}
		ui.Row(c).AlignItems(ui.Center).Background(ui.RGBA(255, 255, 255, 0.06)).Radius(7).Children(func() {
			if button("缩小一级", "−", zoom > dyZoomMin) {
				a.setVideoZoom(zoom - dyZoomStep)
			}
			ui.Text(c, fmt.Sprintf("%.0f%%", zoom*100)).Width(60).TextAlign(ui.Center).FontSize(13).TextColor(white)
			if button("放大一级", "+", zoom < dyZoomMax) {
				a.setVideoZoom(zoom + dyZoomStep)
			}
		})
		ui.Row(c).Children(func() {
			for _, dir := range []struct {
				label string
				x, y  float32
			}{{"左", -24, 0}, {"上", 0, -24}, {"下", 0, 24}, {"右", 24, 0}} {
				if button(dir.label, dir.label, zoom > dyZoomMin) {
					a.dyZoom().pan(dir.x, dir.y)
				}
			}
			if button("重置缩放", "复位", active) {
				a.resetVideoZoom()
			}
		})
	})
}
