package app

import (
	"fmt"
	"math"
	"time"

	"douyin/internal/hub"
	"github.com/egoist/mygo/ui"
)

// ui_craft.go brings modern web-craft visual primitives natively to mygo/ui's
// GPU painter with zero web overhead:
//   - Paper Shaders inspired dynamic breathing Aurora Mesh backdrop
//   - Hover.dev inspired cursor-following magnetic Spotlight sheen
//   - OrbUI inspired multi-ring luminous breathing status orb
//   - EvilCharts inspired glowing neon spline + area charts & radial progress rings
//   - BoardUI / Awesmos inspired Bento KPI dashboard tiles

// attachAuroraMesh paints a living, ultra-slow breathing 3-blob GPU Aurora Mesh
// (shaders.paper.design inspired) that drifts smoothly in harmonic Lissajous
// orbits and subtly follows the pointer (nx, ny in [-1, 1]).
func attachAuroraMesh(c *ui.Context, key string, w, h, nx, ny float32) {
	noHit := func(float32, float32, ui.Rect) bool { return false }
	box := ui.Box(c.Key(key)).Absolute().Top(0).Left(0).Right(0).Bottom(0).HitTest(noHit)
	dark := pal.dark
	accent := pal.accent
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 || r.H <= 0 {
			return
		}
		// Calm 24fps breathing clock — imperceptible CPU/GPU cost, silky fluid drift.
		t := float64(p.Now().UnixNano()) / 1e9
		p.AnimationFrameRate(24)

		cx1 := float32(0.24+0.09*math.Sin(t*0.31)) + nx*0.04
		cy1 := float32(0.26+0.08*math.Cos(t*0.23)) + ny*0.03
		cx2 := float32(0.77+0.09*math.Cos(t*0.27)) - nx*0.035
		cy2 := float32(0.71+0.08*math.Sin(t*0.19)) - ny*0.03
		cx3 := float32(0.50+0.11*math.Sin(t*0.17+1.4)) + nx*0.025
		cy3 := float32(0.48+0.07*math.Cos(t*0.29+0.8)) + ny*0.025

		rad := max(r.W, r.H) * 0.48
		if dark {
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: cx1, Y: cy1}, Radius: rad, Oklab: true,
				Stops: []ui.GradientStop{
					{Color: accent.Alpha(0.115), At: 0},
					{Color: accent.Alpha(0.035), At: 0.46},
					{Color: ui.Transparent, At: 1},
				},
			}, 0)
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: cx2, Y: cy2}, Radius: rad * 1.05, Oklab: true,
				Stops: []ui.GradientStop{
					{Color: ui.RGBA(76, 130, 255, 0.11), At: 0},
					{Color: ui.RGBA(62, 102, 224, 0.035), At: 0.48},
					{Color: ui.Transparent, At: 1},
				},
			}, 0)
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: cx3, Y: cy3}, Radius: rad * 0.85, Oklab: true,
				Stops: []ui.GradientStop{
					{Color: ui.RGBA(168, 85, 247, 0.085), At: 0},
					{Color: ui.RGBA(120, 70, 220, 0.02), At: 0.50},
					{Color: ui.Transparent, At: 1},
				},
			}, 0)
		} else {
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: cx1, Y: cy1}, Radius: rad, Oklab: true,
				Stops: []ui.GradientStop{
					{Color: accent.Alpha(0.06), At: 0},
					{Color: ui.Transparent, At: 1},
				},
			}, 0)
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: cx2, Y: cy2}, Radius: rad, Oklab: true,
				Stops: []ui.GradientStop{
					{Color: ui.RGBA(96, 145, 255, 0.065), At: 0},
					{Color: ui.Transparent, At: 1},
				},
			}, 0)
		}
	})
}

// attachSpotlightSheen overlays a hover.dev-style cursor-following radial
// specular sheen across an interactive card or tile when hovered.
func attachSpotlightSheen(el ui.Element, radius float32, tint ui.Color) ui.Element {
	hov := el.AnimateTo("spot-hov", onOff[float32](el.Hovered(), 1, 0), springTactile)
	if hov <= 0.01 {
		return el
	}
	px, py, over := el.PointerPosition()
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 || r.H <= 0 || !over {
			return
		}
		cx := clampF32(px/r.W, 0, 1)
		cy := clampF32(py/r.H, 0, 1)
		spotRad := max(r.W, r.H) * 0.62
		sheenCol := ui.RGB(255, 255, 255)
		if tint.A > 0 {
			sheenCol = sheenCol.Mix(tint, 0.25)
		}
		alpha := float32(0.14) * hov
		if !pal.dark {
			alpha = 0.22 * hov
		}
		p.FillRadialGradient(r, ui.RadialGradient{
			Center: ui.Point{X: cx, Y: cy},
			Radius: spotRad,
			Oklab:  true,
			Stops: []ui.GradientStop{
				{Color: sheenCol.Alpha(alpha), At: 0},
				{Color: sheenCol.Alpha(alpha * 0.35), At: 0.45},
				{Color: ui.Transparent, At: 1},
			},
		}, radius)
	})
	return el
}

// drawStatusOrb renders an OrbUI-inspired breathing luminous status orb with
// concentric halo rings and a specular highlight core.
func drawStatusOrb(c *ui.Context, key string, size float32, color ui.Color, active bool) {
	orb := ui.Box(c.Key(key)).Size(size, size).Shrink(0)
	orb.Draw(func(p *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		pulse := float32(0)
		if active {
			t := float64(p.Now().UnixNano()) / 1e9
			pulse = float32(0.5 + 0.5*math.Sin(t*2.6))
			p.AnimationFrameRate(24)
		}
		// Outer breathing halo
		haloR := (r.W * 0.5) * (0.82 + 0.18*pulse)
		if active {
			p.Fill(ui.Rect{X: cx - haloR, Y: cy - haloR, W: haloR * 2, H: haloR * 2}, color.Alpha(0.18+0.14*pulse), haloR)
		}
		// Mid luminous body
		coreR := r.W * 0.30
		p.Fill(ui.Rect{X: cx - coreR, Y: cy - coreR, W: coreR * 2, H: coreR * 2}, onOff(active, color, pal.faint), coreR)
		// Specular white pinpoint glint
		if active {
			gR := coreR * 0.42
			p.Fill(ui.Rect{X: cx - coreR*0.35 - gR, Y: cy - coreR*0.35 - gR, W: gR * 2, H: gR * 2}, ui.RGBA(255, 255, 255, 0.78), gR)
		}
	})
}

// drawMiniRingProgress paints an EvilCharts-style circular completion ring arc
// for the Watch History Bento KPI tile.
func drawMiniRingProgress(c *ui.Context, key string, size float32, frac float32, accent ui.Color) {
	frac = clampF32(frac, 0, 1)
	ring := ui.Box(c.Key(key)).Size(size, size).Shrink(0)
	animFrac := ring.AnimateTo("ring-f", frac, springCurve)
	trackCol := onOff(pal.dark, ui.RGBA(255, 255, 255, 0.12), ui.RGBA(15, 23, 42, 0.12))
	ring.Draw(func(p *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		rad := min(r.W, r.H)/2 - 2.2
		if rad <= 1 {
			return
		}
		const segs = 28
		// Full background ring
		bgPts := make([][2]float32, segs+1)
		for i := 0; i <= segs; i++ {
			a := -math.Pi/2 + 2*math.Pi*float64(i)/segs
			bgPts[i] = [2]float32{cx + rad*float32(math.Cos(a)), cy + rad*float32(math.Sin(a))}
		}
		p.StrokePolyline(bgPts, 2.4, trackCol)

		// Active glowing arc
		activeSegs := int(math.Round(float64(clampF32(animFrac, 0, 1)) * segs))
		if activeSegs >= 1 {
			fgPts := make([][2]float32, activeSegs+1)
			for i := 0; i <= activeSegs; i++ {
				a := -math.Pi/2 + 2*math.Pi*float64(i)/segs
				fgPts[i] = [2]float32{cx + rad*float32(math.Cos(a)), cy + rad*float32(math.Sin(a))}
			}
			p.StrokePolyline(fgPts, 4.6, accent.Alpha(0.24))
			p.StrokePolyline(fgPts, 2.4, accent)
		}
	})
}

// drawHubBentoDashboard renders a BoardUI + EvilCharts inspired Bento KPI
// overview strip (Today / Unfinished / Completion Ring / Total Duration +
// 7-Day Neon Area Sparkchart) at the top of Watch History.
func (a *app) drawHubBentoDashboard(c *ui.Context, items []hub.Item, filter hub.Source, now time.Time) {
	stats := computeHubWatchStats(items, filter, now)
	if stats.TotalCount == 0 {
		return
	}
	finRate := float32(0)
	if stats.TotalCount > 0 {
		finRate = float32(stats.TotalCount-stats.UnfinishedCount) / float32(stats.TotalCount)
		finRate = clampF32(finRate, 0, 1)
	}
	counts7 := computeHub7DayCounts(items, filter, now)
	max7, sum7 := 1, 0
	for _, v := range counts7 {
		sum7 += v
		if v > max7 {
			max7 = v
		}
	}

	ui.Row(c.Key("hub-bento-dash")).Padding(10, 18, 4, 18).Gap(10).Wrap().AlignItems(ui.Stretch).Children(func() {
		kpi := func(k, label, val, sub string, accent ui.Color, active bool, rightExtra func()) {
			tile := ui.Row(c.Key("bento-kpi:"+k)).Height(54).Padding(8, 12).Gap(10).Radius(14).
				AlignItems(ui.Center).Grow(1).MinWidth(122)
			applyLiquidGlassCard(tile, accent, active)
			attachSpotlightSheen(tile, 14, accent)
			tile.Children(func() {
				ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, tl(label)).FontSize(10.5).FontWeight(500).TextColor(pal.muted).SingleLine()
					ui.Row(c).Gap(5).AlignItems(ui.Baseline).Children(func() {
						ui.Text(c, tl(val)).FontSize(16).FontWeight(700).TextColor(onOff(active, accent, pal.strong)).SingleLine()
						if sub != "" {
							ui.Text(c, tl(sub)).FontSize(10.5).TextColor(pal.faint).SingleLine()
						}
					})
				})
				if rightExtra != nil {
					rightExtra()
				}
			})
		}

		kpi("today", "今日观看", fmt.Sprintf("%d", stats.TodayCount), "条", pal.accent, stats.TodayCount > 0, func() {
			drawStatusOrb(c, "bento-today-orb", 16, pal.accent, stats.TodayCount > 0)
		})
		kpi("unfin", "待续播", fmt.Sprintf("%d", stats.UnfinishedCount), "条", ui.Hex("#ff9f43"), stats.UnfinishedCount > 0, nil)
		kpi("rate", "完播率", fmt.Sprintf("%d%%", int(math.Round(float64(finRate*100)))), fmt.Sprintf("共%d条", stats.TotalCount), ui.Hex("#34d399"), finRate >= 0.6, func() {
			drawMiniRingProgress(c, "bento-fin-ring", 28, finRate, ui.Hex("#34d399"))
		})
		durVal := "< 1m"
		if stats.TotalWatchedDur >= time.Minute {
			durVal = formatTotalWatchDur(stats.TotalWatchedDur)
		}
		kpi("dur", "累计时长", durVal, "", ui.Hex("#60a5fa"), false, nil)

		// EvilCharts-style 7-Day Neon Area Sparkchart Tile
		chartTile := ui.Row(c.Key("bento-7day-chart")).Height(54).Padding(8, 12).Gap(10).Radius(14).
			AlignItems(ui.Center).Grow(1).MinWidth(186)
		applyLiquidGlassCard(chartTile, pal.accent, sum7 > 0)
		attachSpotlightSheen(chartTile, 14, pal.accent)
		chartTile.Tooltip(tl(fmt.Sprintf("近 7 天累计观看 %d 条（今日 %d 条）", sum7, counts7[6])))
		chartTile.Children(func() {
			ui.Column(c).Gap(2).Shrink(0).Children(func() {
				ui.Text(c, tl("近 7 天趋势")).FontSize(10.5).FontWeight(500).TextColor(pal.muted).SingleLine()
				ui.Text(c, tl(fmt.Sprintf("%d 条", sum7))).FontSize(14).FontWeight(700).TextColor(pal.strong).SingleLine()
			})
			spark := ui.Box(c.Key("bento-7day-neon")).Grow(1).Height(34).MinWidth(84)
			accent := pal.accent
			spark.Draw(func(p *ui.Painter, r ui.Rect) {
				if r.W <= 8 || r.H <= 8 {
					return
				}
				const n = 7
				padX, padY := float32(4), float32(4)
				gw := r.W - padX*2
				gh := r.H - padY*2
				pts := make([][2]float32, n)
				var area ui.Path
				for i := 0; i < n; i++ {
					x := r.X + padX + gw*float32(i)/float32(n-1)
					frac := float32(counts7[i]) / float32(max7)
					y := r.Y + padY + gh*(1-frac)
					pts[i] = [2]float32{x, y}
					if i == 0 {
						area.MoveTo(x, r.Y+r.H-padY)
						area.LineTo(x, y)
					} else {
						area.LineTo(x, y)
					}
				}
				area.LineTo(pts[n-1][0], r.Y+r.H-padY)
				area.Close()
				p.FillPathGradient(&area, ui.LinearGradient{
					From:  accent.Alpha(0.32),
					To:    accent.Alpha(0.02),
					Angle: 180,
				})
				p.StrokePolyline(pts, 4.5, accent.Alpha(0.22))
				p.StrokePolyline(pts, 1.8, accent)
				for i, pt := range pts {
					if i == n-1 {
						p.Fill(ui.Rect{X: pt[0] - 4.5, Y: pt[1] - 4.5, W: 9, H: 9}, accent.Alpha(0.28), 4.5)
						p.Fill(ui.Rect{X: pt[0] - 2.5, Y: pt[1] - 2.5, W: 5, H: 5}, ui.RGB(255, 255, 255), 2.5)
					} else if counts7[i] > 0 {
						p.Fill(ui.Rect{X: pt[0] - 2, Y: pt[1] - 2, W: 4, H: 4}, accent, 2)
					}
				}
			})
		})
	})

	// Frequent creators quick-filter chips directly below the Bento KPI row
	if authors := topWatchedAuthors(items, filter, 5); len(authors) > 0 {
		u := &a.hubUI
		ui.Row(c.Key("hub-top-authors-row")).Padding(2, 18, 2, 18).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("常看作者")).FontSize(11).TextColor(pal.faint).SingleLine()
			for _, au := range authors {
				tag := "@" + au.Name
				on := u.historyQuery == tag
				ab := attachTactileSpring(ui.ButtonBase(c.Key("hub-top-au:"+au.Name)).Height(24).PaddingX(9).Gap(4).Radius(12).Row().Center().
					FocusRing(false).Label(tl("筛选作者："+au.Name)), 1.03, 0.96, 1)
				if on {
					ab.Background(pal.accent.Alpha(0.18)).Border(1, pal.accent.Alpha(0.45))
				} else {
					ab.Background(onOff(ab.Hovered(), pal.tabHoverBg, pal.pillBg)).Border(1, pal.hairline)
				}
				ab.Children(func() {
					ui.Text(c, tl(fmt.Sprintf("@%s (%d)", au.Name, au.Count))).FontSize(11).
						FontWeight(onOff(on, 700, 500)).TextColor(onOff(on, pal.accent, pal.muted)).SingleLine()
				})
				if ab.Clicked() {
					if on {
						u.historyQuery = ""
					} else {
						u.historyQuery = tag
					}
				}
			}
		})
	}
}
