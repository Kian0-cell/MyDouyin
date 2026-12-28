package app

import (
	"github.com/egoist/mygo/ui"
)

// paintLiquidGlassKnob paints an Apple macOS/iOS 26 style Liquid Glass pill
// capsule that morphs into a magnified translucent refraction lens while dragged.
func paintLiquidGlassKnob(p *ui.Painter, cx, cy, baseW, baseH, held, hov float32) {
	scale := 1 + 0.32*held + 0.06*hov*(1-held)
	kw, kh := baseW*scale, baseH*scale
	k := ui.Rect{X: cx - kw/2, Y: cy - kh/2, W: kw, H: kh}
	rad := kh / 2

	if held > 0 {
		p.Shadow(k, rad, 0, 6, 13, -2, ui.RGBA(0, 0, 0, 0.36*held))
		p.Fill(k, ui.RGBA(255, 255, 255, 0.20*held), rad)
	}
	if held < 1 {
		alpha := 1 - 0.84*held
		p.Shadow(k, rad, 0, 0.5, 1.5, 0, ui.RGBA(0, 0, 0, 0.18*(1-held)))
		p.Shadow(k, rad, 0, 2, 6, 0, ui.RGBA(0, 0, 0, 0.24*(1-held)))
		p.FillGradient(k, ui.LinearGradient{
			From:  ui.RGB(255, 255, 255).Alpha(alpha),
			To:    ui.RGB(224, 232, 244).Alpha(alpha),
			Angle: 180,
		}, rad)
		p.Stroke(k, ui.RGBA(255, 255, 255, (0.72+0.20*hov)*(1-held)), rad, 0.8)
	}
	if held > 0 {
		p.Stroke(k, ui.RGBA(0, 0, 0, 0.48*held), rad, 1)
		p.Stroke(ui.Rect{X: k.X + 1, Y: k.Y + 1, W: k.W - 2, H: k.H - 2}, ui.RGBA(255, 255, 255, 0.62*held), max(rad-1, 0), 1)
		glint := ui.Rect{X: k.X + 3, Y: k.Y + 2, W: max(k.W-6, 2), H: max(k.H*0.30, 2)}
		p.Fill(glint, ui.RGBA(255, 255, 255, 0.36*held), glint.H/2)
	}
}

// attachLiquidSliderH attaches a horizontal Liquid Glass track + morphing lens
// knob draw pass onto a ui.SliderBase element (used by danmaku & YouTube volume).
func attachLiquidSliderH(sl ui.Element, frac float32, accent ui.Color) {
	if frac < 0 {
		frac = 0
	} else if frac > 1 {
		frac = 1
	}
	_, pressed := sl.PressedButton()
	held := sl.AnimateTo("lg-held", onOff[float32](pressed, 1, 0), springKnob)
	hov := sl.AnimateTo("lg-hov", onOff[float32](sl.Hovered(), 1, 0), springTactile)

	const (
		trackH = float32(6)
		knobW  = float32(20)
		knobH  = float32(14)
	)
	sl.Draw(func(p *ui.Painter, r ui.Rect) {
		pad := knobW / 2
		left, right := r.X+pad, r.X+r.W-pad
		if right < left {
			left, right = r.X, r.X+r.W
		}
		cy := r.Y + r.H/2
		x := left + (right-left)*frac

		if held > 0 {
			// Soft glass illumination beneath the track when magnifying lens is held.
			scale := 1 + 0.32*held
			kw, kh := knobW*scale, knobH*scale
			p.Fill(ui.Rect{X: x - kw/2, Y: cy - kh/2, W: kw, H: kh}, ui.RGBA(255, 255, 255, 0.14*held), kh/2)
		}

		track := ui.Rect{X: r.X, Y: cy - trackH/2, W: r.W, H: trackH}
		p.Fill(track, ui.RGBA(255, 255, 255, 0.18), trackH/2)
		p.Stroke(track, ui.RGBA(255, 255, 255, 0.16), trackH/2, 0.75)

		fillW := max(x-track.X, trackH/2)
		if frac <= 0.001 {
			fillW = 0
		}
		if fillW > 0 {
			fillRect := ui.Rect{X: track.X, Y: track.Y, W: min(fillW, track.W), H: trackH}
			p.FillGradient(fillRect, ui.LinearGradient{
				From:  accent.Mix(ui.RGB(255, 255, 255), 0.20),
				To:    accent,
				Angle: 90,
				Oklab: true,
			}, trackH/2)
		}
		paintLiquidGlassKnob(p, x, cy, knobW, knobH, held, hov)
	})
}

// attachLiquidSliderV attaches a vertical Liquid Glass track + morphing lens
// knob draw pass onto a vertical ui.SliderBase element (used by all volume popovers).
func attachLiquidSliderV(sl ui.Element, frac float32, accent ui.Color) {
	if frac < 0 {
		frac = 0
	} else if frac > 1 {
		frac = 1
	}
	_, pressed := sl.PressedButton()
	held := sl.AnimateTo("lg-held", onOff[float32](pressed, 1, 0), springKnob)
	hov := sl.AnimateTo("lg-hov", onOff[float32](sl.Hovered(), 1, 0), springTactile)

	const (
		trackW = float32(6)
		knobW  = float32(18)
		knobH  = float32(13)
	)
	sl.Draw(func(p *ui.Painter, r ui.Rect) {
		pad := knobH / 2
		top, foot := r.Y+pad, r.Y+r.H-pad
		if foot < top {
			top, foot = r.Y, r.Y+r.H
		}
		cx := r.X + r.W/2
		y := foot - (foot-top)*frac

		if held > 0 {
			scale := 1 + 0.30*held
			kw, kh := knobW*scale, knobH*scale
			p.Fill(ui.Rect{X: cx - kw/2, Y: y - kh/2, W: kw, H: kh}, ui.RGBA(255, 255, 255, 0.14*held), kh/2)
		}

		track := ui.Rect{X: cx - trackW/2, Y: r.Y, W: trackW, H: r.H}
		p.Fill(track, ui.RGBA(255, 255, 255, 0.18), trackW/2)
		p.Stroke(track, ui.RGBA(255, 255, 255, 0.16), trackW/2, 0.75)

		fillH := track.Y + track.H - y
		if frac <= 0.001 {
			fillH = 0
		}
		if fillH > 0 {
			fillRect := ui.Rect{X: track.X, Y: y, W: trackW, H: min(fillH, track.H)}
			p.FillGradient(fillRect, ui.LinearGradient{
				From:  accent.Mix(ui.RGB(255, 255, 255), 0.20),
				To:    accent,
				Angle: 0,
				Oklab: true,
			}, trackW/2)
		}
		paintLiquidGlassKnob(p, cx, y, knobW, knobH, held, hov)
	})
}

// applyLiquidGlassPanel styles large modal containers (Settings, Watch History,
// Changelog, Update, Downloads, EQ) using clean, normal solid surfaces (no
// liquid glass gradients or refractive rims — liquid glass is reserved solely
// for switches and sliders).
func applyLiquidGlassPanel(el ui.Element) ui.Element {
	el.Transition(modalTransition)
	if pal.dark {
		return el.Background(pal.popover).Border(1, pal.popoverBd).
			Shadow(0, 20, 48, -10, ui.RGBA(0, 0, 0, 0.55))
	}
	return el.Background(pal.popover).Border(1, pal.popoverBd).
		Shadow(0, 16, 40, -10, ui.RGBA(15, 23, 42, 0.16))
}

// applyLiquidGlassCard styles content cards (Changelog versions, Watch History
// cards, Settings cards, EQ cards) using crisp normal solid cards.
func applyLiquidGlassCard(el ui.Element, accent ui.Color, active bool) ui.Element {
	bg := pal.raised
	bd := pal.cardBorder
	if active && accent.A > 0 {
		if pal.dark {
			bg = pal.raised.Mix(accent, 0.10)
			bd = accent.Alpha(0.45)
		} else {
			bg = pal.raised.Mix(accent, 0.05)
			bd = accent.Alpha(0.38)
		}
	}
	return el.Background(bg).Border(1, bd)
}

// applyVideoLiquidGlassChrome styles floating overlays rendered directly over a
// video stage (Super-Res popover, Ad-Skip capsules, Boost/Buffering pills)
// using clean dark translucent surfaces (no liquid glass gradients/rims).
func applyVideoLiquidGlassChrome(el ui.Element) ui.Element {
	return el.Background(ui.RGBA(18, 20, 26, 0.82)).
		Border(1, ui.RGBA(255, 255, 255, 0.14)).
		Shadow(0, 10, 26, -6, ui.RGBA(0, 0, 0, 0.45))
}

// applyLiquidGlassChrome styles floating chrome shells (Side Dock, Resume Pill,
// Feedback Toast, Danmaku Popover, Floating Control Capsules) with clean
// normal/softly translucent surfaces (no liquid glass).
func applyLiquidGlassChrome(el ui.Element) ui.Element {
	if pal.dark {
		return el.Background(pal.popover.Alpha(0.92)).Border(1, pal.popoverBd).
			Shadow(0, 10, 28, -6, ui.RGBA(0, 0, 0, 0.48))
	}
	return el.Background(pal.popover.Alpha(0.94)).Border(1, pal.popoverBd).
		Shadow(0, 8, 24, -6, ui.RGBA(15, 23, 42, 0.12))
}
