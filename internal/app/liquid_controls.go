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
// Changelog, Update, Downloads) with Apple Liquid Glass 145° translucent tint,
// 135° specular refraction gradient border, top specular inset rim, and deep
// ambient elevation shadow.
func applyLiquidGlassPanel(el ui.Element) ui.Element {
	el.Transition(modalTransition)
	if pal.dark {
		return el.LinearGradient(ui.LinearGradient{
			Angle: 145,
			Stops: []ui.GradientStop{
				{Color: ui.RGBA(32, 37, 56, 0.84), At: 0},
				{Color: ui.RGBA(18, 21, 34, 0.88), At: 0.48},
				{Color: ui.RGBA(14, 16, 26, 0.90), At: 1},
			},
		}).BorderWidth(1).BorderLinearGradient(ui.LinearGradient{
			Angle: 135,
			Stops: []ui.GradientStop{
				{Color: ui.RGBA(255, 255, 255, 0.42), At: 0},
				{Color: ui.RGBA(255, 255, 255, 0.11), At: 0.42},
				{Color: ui.RGBA(160, 195, 255, 0.24), At: 1},
			},
		}).InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.28)).
			Shadow(0, 32, 84, -12, ui.RGBA(0, 0, 0, 0.86))
	}
	return el.LinearGradient(ui.LinearGradient{
		Angle: 145,
		Stops: []ui.GradientStop{
			{Color: ui.RGBA(255, 255, 255, 0.92), At: 0},
			{Color: ui.RGBA(244, 248, 255, 0.88), At: 0.52},
			{Color: ui.RGBA(236, 242, 252, 0.90), At: 1},
		},
	}).BorderWidth(1).BorderLinearGradient(ui.LinearGradient{
		Angle: 135,
		Stops: []ui.GradientStop{
			{Color: ui.RGBA(255, 255, 255, 0.98), At: 0},
			{Color: ui.RGBA(15, 23, 42, 0.12), At: 0.5},
			{Color: ui.RGBA(120, 155, 220, 0.28), At: 1},
		},
	}).InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.98)).
		Shadow(0, 28, 72, -12, ui.RGBA(15, 23, 42, 0.22))
}

// applyLiquidGlassCard styles content cards (Changelog versions, Watch History
// cards, Settings cards) with subtle specular glass depth and refractive border.
func applyLiquidGlassCard(el ui.Element, accent ui.Color, active bool) ui.Element {
	if pal.dark {
		topA := float32(0.075)
		botA := float32(0.032)
		if active {
			topA, botA = 0.13, 0.055
		}
		topCol := ui.RGBA(255, 255, 255, topA)
		if active && accent.A > 0 {
			topCol = topCol.Mix(accent, 0.18)
		}
		el.LinearGradient(ui.LinearGradient{
			Angle: 145,
			Stops: []ui.GradientStop{
				{Color: topCol, At: 0},
				{Color: ui.RGBA(255, 255, 255, botA), At: 1},
			},
		}).BorderWidth(1).BorderLinearGradient(ui.LinearGradient{
			Angle: 135,
			Stops: []ui.GradientStop{
				{Color: onOff(active && accent.A > 0, accent.Alpha(0.55), ui.RGBA(255, 255, 255, 0.28)), At: 0},
				{Color: ui.RGBA(255, 255, 255, 0.08), At: 0.5},
				{Color: ui.RGBA(170, 200, 255, 0.18), At: 1},
			},
		}).InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.16))
		return el
	}
	topCol := ui.RGBA(255, 255, 255, 0.90)
	if active && accent.A > 0 {
		topCol = topCol.Mix(accent, 0.07)
	}
	el.LinearGradient(ui.LinearGradient{
		Angle: 145,
		Stops: []ui.GradientStop{
			{Color: topCol, At: 0},
			{Color: ui.RGBA(244, 247, 253, 0.78), At: 1},
		},
	}).BorderWidth(1).BorderLinearGradient(ui.LinearGradient{
		Angle: 135,
		Stops: []ui.GradientStop{
			{Color: onOff(active && accent.A > 0, accent.Alpha(0.45), ui.RGBA(255, 255, 255, 0.95)), At: 0},
			{Color: ui.RGBA(15, 23, 42, 0.10), At: 0.55},
			{Color: ui.RGBA(120, 155, 220, 0.22), At: 1},
		},
	}).InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.96))
	return el
}

// applyVideoLiquidGlassChrome styles floating overlays rendered directly over a
// video stage (Super-Res popover, Boost capsule, Buffering/Loading capsules)
// using deep obsidian translucent Liquid Glass regardless of Light/Dark app
// theme so white & cyan typography always stays razor-sharp and legible.
func applyVideoLiquidGlassChrome(el ui.Element) ui.Element {
	return el.LinearGradient(ui.LinearGradient{
		Angle: 150,
		Stops: []ui.GradientStop{
			{Color: ui.RGBA(20, 24, 38, 0.90), At: 0},
			{Color: ui.RGBA(11, 13, 22, 0.94), At: 1},
		},
	}).BorderWidth(1).BorderLinearGradient(ui.LinearGradient{
		Angle: 135,
		Stops: []ui.GradientStop{
			{Color: ui.RGBA(255, 255, 255, 0.34), At: 0},
			{Color: ui.RGBA(255, 255, 255, 0.10), At: 0.48},
			{Color: ui.RGBA(56, 224, 248, 0.34), At: 1},
		},
	}).InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.22)).
		Shadow(0, 18, 44, -6, ui.RGBA(0, 0, 0, 0.82))
}

// applyLiquidGlassChrome styles floating chrome shells (Side Dock, Resume Pill,
// Feedback Toast, Danmaku Popover, Floating Control Capsules) with luminous
// refractive glass edges.
func applyLiquidGlassChrome(el ui.Element) ui.Element {
	if pal.dark {
		return el.LinearGradient(ui.LinearGradient{
			Angle: 150,
			Stops: []ui.GradientStop{
				{Color: ui.RGBA(34, 40, 62, 0.78), At: 0},
				{Color: ui.RGBA(16, 19, 30, 0.84), At: 1},
			},
		}).BorderWidth(1).BorderLinearGradient(ui.LinearGradient{
			Angle: 135,
			Stops: []ui.GradientStop{
				{Color: ui.RGBA(255, 255, 255, 0.40), At: 0},
				{Color: ui.RGBA(255, 255, 255, 0.10), At: 0.48},
				{Color: ui.RGBA(160, 195, 255, 0.24), At: 1},
			},
		}).InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.26)).
			Shadow(0, 12, 32, -6, ui.RGBA(0, 0, 0, 0.78))
	}
	return el.LinearGradient(ui.LinearGradient{
		Angle: 150,
		Stops: []ui.GradientStop{
			{Color: ui.RGBA(255, 255, 255, 0.88), At: 0},
			{Color: ui.RGBA(240, 245, 254, 0.82), At: 1},
		},
	}).BorderWidth(1).BorderLinearGradient(ui.LinearGradient{
		Angle: 135,
		Stops: []ui.GradientStop{
			{Color: ui.RGBA(255, 255, 255, 0.98), At: 0},
			{Color: ui.RGBA(15, 23, 42, 0.11), At: 0.5},
			{Color: ui.RGBA(120, 155, 220, 0.26), At: 1},
		},
	}).InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.98)).
		Shadow(0, 10, 28, -6, ui.RGBA(15, 23, 42, 0.16))
}
