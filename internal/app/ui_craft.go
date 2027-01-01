package app

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"douyin/internal/hub"
	"douyin/internal/xo"
	"github.com/egoist/mygo/ui"
	uivideo "github.com/egoist/mygo/ui/video"
)

// ui_craft.go brings 9 flagship web-craft visual design systems natively to
// mygo/ui's GPU painter with zero web overhead:
//   - shaders.paper.design : 4-blob Oklab GPU Aurora Mesh + flowing cubic-Bézier silk ribbons + radial dot-matrix
//   - orbui.dev            : multi-ring quantum agent orbs with counter-rotating trimmed orbital arcs
//   - hover.dev            : 360° rotating conic neon shimmer rims (no gray mouse wash)
//   - evilcharts.com       : smooth Catmull-Rom Bézier neon area splines, animated 24h bars, duration histograms, trimmed glow rings
//   - boardui.com/awesmos  : interactive clickable Bento KPI & telemetry dashboards with watch streak intelligence
//   - bencho/originkit/transitions : spring-animated micro-interactions, staggered entrances, Oklab color glides

// attachAuroraMesh paints a living, ultra-slow breathing 4-blob GPU Aurora Mesh
// layered with Paper-Shaders flowing Oklab cubic-Bézier silk ribbons and a
// subtle radial-masked micro dot-matrix grid.
func attachAuroraMesh(c *ui.Context, key string, w, h, nx, ny float32) {
	noHit := func(float32, float32, ui.Rect) bool { return false }
	box := ui.Box(c.Key(key)).Absolute().Top(0).Left(0).Right(0).Bottom(0).HitTest(noHit)
	dark := pal.dark
	accent := pal.accent
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 || r.H <= 0 {
			return
		}
		t := float64(p.Now().UnixNano()) / 1e9
		p.AnimationFrameRate(24)

		cx1 := float32(0.24+0.09*math.Sin(t*0.31)) + nx*0.045
		cy1 := float32(0.26+0.08*math.Cos(t*0.23)) + ny*0.035
		cx2 := float32(0.77+0.09*math.Cos(t*0.27)) - nx*0.04
		cy2 := float32(0.71+0.08*math.Sin(t*0.19)) - ny*0.03
		cx3 := float32(0.50+0.11*math.Sin(t*0.17+1.4)) + nx*0.025
		cy3 := float32(0.48+0.07*math.Cos(t*0.29+0.8)) + ny*0.025
		cx4 := float32(0.72+0.08*math.Sin(t*0.21+2.6)) + nx*0.03
		cy4 := float32(0.22+0.07*math.Cos(t*0.25+1.1)) - ny*0.02

		rad := max(r.W, r.H) * 0.48
		if dark {
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: cx1, Y: cy1}, Radius: rad, Oklab: true,
				Stops: []ui.GradientStop{
					{Color: accent.Alpha(0.135), At: 0},
					{Color: accent.Alpha(0.042), At: 0.46},
					{Color: ui.Transparent, At: 1},
				},
			}, 0)
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: cx2, Y: cy2}, Radius: rad * 1.05, Oklab: true,
				Stops: []ui.GradientStop{
					{Color: ui.RGBA(76, 130, 255, 0.12), At: 0},
					{Color: ui.RGBA(62, 102, 224, 0.038), At: 0.48},
					{Color: ui.Transparent, At: 1},
				},
			}, 0)
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: cx3, Y: cy3}, Radius: rad * 0.85, Oklab: true,
				Stops: []ui.GradientStop{
					{Color: ui.RGBA(168, 85, 247, 0.095), At: 0},
					{Color: ui.RGBA(120, 70, 220, 0.026), At: 0.50},
					{Color: ui.Transparent, At: 1},
				},
			}, 0)
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: cx4, Y: cy4}, Radius: rad * 0.72, Oklab: true,
				Stops: []ui.GradientStop{
					{Color: ui.RGBA(34, 211, 238, 0.075), At: 0},
					{Color: ui.RGBA(56, 189, 248, 0.020), At: 0.48},
					{Color: ui.Transparent, At: 1},
				},
			}, 0)

			// Paper-Shaders flowing Oklab cubic-Bézier silk aurora ribbons.
			var rib ui.Path
			for k := 0; k < 2; k++ {
				phase := t*0.24 + float64(k)*2.35
				yBase := r.Y + r.H*float32(0.32+0.36*float64(k))
				amp := r.H * 0.085
				rib.Reset()
				rib.MoveTo(r.X-40, yBase+amp*float32(math.Sin(phase)))
				rib.CubeTo(
					r.X+r.W*0.30, yBase-amp*float32(math.Cos(phase*0.8+0.5))+ny*18,
					r.X+r.W*0.70, yBase+amp*float32(math.Sin(phase*0.9+1.3))-ny*18,
					r.X+r.W+40, yBase+amp*float32(math.Cos(phase+0.9)),
				)
				cFrom := accent.Alpha(0.0)
				cMid := onOff(k == 0, accent.Alpha(0.11), ui.RGBA(96, 165, 250, 0.10))
				cMid2 := onOff(k == 0, ui.RGBA(168, 85, 247, 0.09), ui.RGBA(34, 211, 238, 0.085))
				p.StrokePathGradient(&rib, 1.4, ui.LinearGradient{
					Angle: 90, Oklab: true,
					Stops: []ui.GradientStop{
						{Color: cFrom, At: 0},
						{Color: cMid, At: 0.34},
						{Color: cMid2, At: 0.68},
						{Color: cFrom, At: 1},
					},
				})
			}
		} else {
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: cx1, Y: cy1}, Radius: rad, Oklab: true,
				Stops: []ui.GradientStop{
					{Color: accent.Alpha(0.068), At: 0},
					{Color: ui.Transparent, At: 1},
				},
			}, 0)
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: cx2, Y: cy2}, Radius: rad, Oklab: true,
				Stops: []ui.GradientStop{
					{Color: ui.RGBA(96, 145, 255, 0.072), At: 0},
					{Color: ui.Transparent, At: 1},
				},
			}, 0)
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: cx4, Y: cy4}, Radius: rad * 0.72, Oklab: true,
				Stops: []ui.GradientStop{
					{Color: ui.RGBA(34, 211, 238, 0.055), At: 0},
					{Color: ui.Transparent, At: 1},
				},
			}, 0)
		}

		// Subtle radial-faded micro dot-matrix grid centered around the search hub.
		const step = float32(34)
		midX, midY := r.X+r.W/2, r.Y+r.H/2
		maxDist := min(r.W, r.H) * 0.46
		if maxDist > 80 {
			startX := midX - float32(int(maxDist/step))*step
			startY := midY - float32(int(maxDist/step))*step
			baseCol := onOff(dark, ui.RGB(255, 255, 255), ui.RGB(15, 23, 42))
			baseA := onOff[float32](dark, 0.085, 0.065)
			for y := startY; y <= midY+maxDist; y += step {
				dy := y - midY
				for x := startX; x <= midX+maxDist; x += step {
					dx := x - midX
					dist := float32(math.Hypot(float64(dx), float64(dy)))
					if dist >= maxDist {
						continue
					}
					fade := 1 - dist/maxDist
					a := baseA * fade * fade
					if a > 0.008 {
						p.Fill(ui.Rect{X: x - 0.85, Y: y - 0.85, W: 1.7, H: 1.7}, baseCol.Alpha(a), 0.85)
					}
				}
			}
		}
	})
}

// attachRotatingConicBorder paints a hover.dev / orbui.dev 360-degree rotating
// conic neon shimmer rim around el when active is true.
func attachRotatingConicBorder(el ui.Element, radius float32, active bool, accent ui.Color) ui.Element {
	vis := el.AnimateTo("conic-vis", onOff[float32](active, 1, 0), springTactile)
	if vis <= 0.01 {
		return el
	}
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 4 || r.H <= 4 {
			return
		}
		t := float64(p.Now().UnixNano()) / 1e9
		p.AnimationFrameRate(24)
		angle := float32(math.Mod(t*64.0, 360.0))
		var rim ui.Path
		p.StrokePathConicGradient(roundedRectPath(&rim, r, radius), 1.65, ui.ConicGradient{
			Center: ui.Point{X: 0.5, Y: 0.5},
			Angle:  angle,
			Stops: []ui.GradientStop{
				{Color: accent.Alpha(0.90 * vis), At: 0},
				{Color: ui.RGBA(120, 175, 255, 0.74*vis), At: 0.25},
				{Color: ui.RGBA(255, 255, 255, 0.14*vis), At: 0.52},
				{Color: ui.RGBA(185, 110, 255, 0.78*vis), At: 0.78},
				{Color: accent.Alpha(0.90 * vis), At: 1},
			},
		})
	})
	return el
}

func roundedRectPath(p *ui.Path, r ui.Rect, rad float32) *ui.Path {
	rad = min(rad, min(r.W, r.H)/2)
	x0, y0, x1, y1 := r.X+0.8, r.Y+0.8, r.X+r.W-0.8, r.Y+r.H-0.8
	p.Reset()
	p.MoveTo(x0+rad, y0)
	p.LineTo(x1-rad, y0)
	p.QuadTo(x1, y0, x1, y0+rad)
	p.LineTo(x1, y1-rad)
	p.QuadTo(x1, y1, x1-rad, y1)
	p.LineTo(x0+rad, y1)
	p.QuadTo(x0, y1, x0, y1-rad)
	p.LineTo(x0, y0+rad)
	p.QuadTo(x0, y0, x0+rad, y0)
	p.Close()
	return p
}

// drawStatusOrb renders an OrbUI-inspired breathing luminous status orb with
// concentric halo rings and a specular highlight core.
func drawStatusOrb(c *ui.Context, key string, size float32, color ui.Color, active bool) {
	drawAgentOrb(c, key, size, color, active, false)
}

// drawAgentOrb renders a rich OrbUI.dev multi-layer quantum AI status orb with
// concentric breathing halo, specular glass core, and optional counter-rotating
// trimmed orbital energy arcs.
func drawAgentOrb(c *ui.Context, key string, size float32, color ui.Color, active, spinning bool) {
	orb := ui.Box(c.Key(key)).Size(size, size).Shrink(0)
	orb.Draw(func(p *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		var t float64
		pulse := float32(0)
		if active {
			t = float64(p.Now().UnixNano()) / 1e9
			pulse = float32(0.5 + 0.5*math.Sin(t*2.6))
			p.AnimationFrameRate(24)
		}
		haloR := (r.W * 0.5) * (0.80 + 0.20*pulse)
		if active {
			p.Fill(ui.Rect{X: cx - haloR, Y: cy - haloR, W: haloR * 2, H: haloR * 2}, color.Alpha(0.18+0.15*pulse), haloR)
			if spinning && r.W >= 12 {
				var arc1, arc2 ui.Path
				rad1 := r.W*0.44 - 0.6
				phase1 := float32(math.Mod(t*0.36, 1.0))
				arc1.Circle(cx, cy, rad1).Cap(ui.RoundCap)
				aStart := phase1
				aEnd := phase1 + 0.34
				if aEnd <= 1 {
					p.StrokePath(arc1.Trim(aStart, aEnd), 1.3, color.Alpha(0.85))
				} else {
					var aA, aB ui.Path
					aA.Circle(cx, cy, rad1).Cap(ui.RoundCap)
					aB.Circle(cx, cy, rad1).Cap(ui.RoundCap)
					p.StrokePath(aA.Trim(aStart, 1), 1.3, color.Alpha(0.85))
					p.StrokePath(aB.Trim(0, aEnd-1), 1.3, color.Alpha(0.85))
				}
				// Counter-rotating faint inner harmonic arc
				if r.W >= 15 {
					rad2 := r.W * 0.34
					phase2 := float32(1.0 - math.Mod(t*0.24, 1.0))
					bEnd := phase2 + 0.26
					if bEnd <= 1 {
						arc2.Circle(cx, cy, rad2).Cap(ui.RoundCap)
						p.StrokePath(arc2.Trim(phase2, bEnd), 1.0, ui.RGBA(120, 185, 255, 0.72))
					}
				}
			}
		}
		coreR := r.W * onOff[float32](spinning && r.W >= 12, 0.24, 0.30)
		p.Fill(ui.Rect{X: cx - coreR, Y: cy - coreR, W: coreR * 2, H: coreR * 2}, onOff(active, color, pal.faint), coreR)
		if active {
			gR := coreR * 0.44
			p.Fill(ui.Rect{X: cx - coreR*0.32 - gR, Y: cy - coreR*0.32 - gR, W: gR * 2, H: gR * 2}, ui.RGBA(255, 255, 255, 0.84), gR)
		}
	})
}

// drawMiniRingProgress paints an EvilCharts-style circular completion ring arc
// using GPU Path Trim, Oklab gradient glow, and a specular terminal cap.
func drawMiniRingProgress(c *ui.Context, key string, size float32, frac float32, accent ui.Color) {
	frac = clampF32(frac, 0, 1)
	ring := ui.Box(c.Key(key)).Size(size, size).Shrink(0)
	animFrac := ring.AnimateTo("ring-f", frac, springCurve)
	trackCol := onOff(pal.dark, ui.RGBA(255, 255, 255, 0.12), ui.RGBA(15, 23, 42, 0.12))
	ring.Draw(func(p *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		rad := min(r.W, r.H)/2 - 2.4
		if rad <= 1 {
			return
		}
		var bg ui.Path
		bg.Circle(cx, cy, rad)
		p.StrokePath(&bg, 2.4, trackCol)

		f := clampF32(animFrac, 0, 1)
		if f >= 0.015 {
			var fg ui.Path
			// Start from 12 o'clock (-pi/2) with smooth polyline arc.
			segs := max(8, int(math.Ceil(float64(f)*32)))
			for i := 0; i <= segs; i++ {
				a := -math.Pi/2 + 2*math.Pi*float64(f)*float64(i)/float64(segs)
				px := cx + rad*float32(math.Cos(a))
				py := cy + rad*float32(math.Sin(a))
				if i == 0 {
					fg.MoveTo(px, py)
				} else {
					fg.LineTo(px, py)
				}
			}
			fg.Cap(ui.RoundCap)
			p.StrokePath(&fg, 5.2, accent.Alpha(0.24))
			p.StrokePathGradient(&fg, 2.5, ui.LinearGradient{
				From: accent, To: accent.Mix(ui.Hex("#38bdf8"), 0.35), Angle: 135, Oklab: true,
			})
			endA := -math.Pi/2 + 2*math.Pi*float64(f)
			ex := cx + rad*float32(math.Cos(endA))
			ey := cy + rad*float32(math.Sin(endA))
			p.Fill(ui.Rect{X: ex - 1.5, Y: ey - 1.5, W: 3, H: 3}, ui.RGB(255, 255, 255), 1.5)
		}
	})
}

// buildSmoothSplinePath converts data points into a smooth Catmull-Rom cubic
// Bézier curve path (EvilCharts neon area spline) and optional closed fill path.
func buildSmoothSplinePath(pts [][2]float32, baselineY float32) (line ui.Path, area ui.Path) {
	n := len(pts)
	if n == 0 {
		return line, area
	}
	line.MoveTo(pts[0][0], pts[0][1])
	area.MoveTo(pts[0][0], baselineY)
	area.LineTo(pts[0][0], pts[0][1])
	if n == 1 {
		area.LineTo(pts[0][0], baselineY)
		area.Close()
		return line, area
	}
	for i := 0; i < n-1; i++ {
		p0 := pts[max(0, i-1)]
		p1 := pts[i]
		p2 := pts[i+1]
		p3 := pts[min(n-1, i+2)]
		c1x := p1[0] + (p2[0]-p0[0])/6
		c1y := clampF32(p1[1]+(p2[1]-p0[1])/6, min(p1[1], p2[1])-6, baselineY)
		c2x := p2[0] - (p3[0]-p1[0])/6
		c2y := clampF32(p2[1]-(p3[1]-p1[1])/6, min(p1[1], p2[1])-6, baselineY)
		line.CubeTo(c1x, c1y, c2x, c2y, p2[0], p2[1])
		area.CubeTo(c1x, c1y, c2x, c2y, p2[0], p2[1])
	}
	area.LineTo(pts[n-1][0], baselineY)
	area.Close()
	return line, area
}

type platformSliceStat struct {
	Source hub.Source
	Count  int
}

func computePlatformBreakdown(items []hub.Item) []platformSliceStat {
	m := make(map[hub.Source]int, 8)
	for _, it := range items {
		if it.Source != "" {
			m[it.Source]++
		}
	}
	out := make([]platformSliceStat, 0, len(m))
	for s, c := range m {
		out = append(out, platformSliceStat{Source: s, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Source < out[j].Source
	})
	return out
}

// computeHub24hBuckets aggregates watch counts into 8 three-hour buckets
// (00-03, 03-06, ..., 21-24) and returns the bucket counts and peak bucket index.
func computeHub24hBuckets(items []hub.Item, filter hub.Source, loc *time.Location) (buckets [8]int, peakIdx int) {
	if loc == nil {
		loc = time.Local
	}
	for _, it := range items {
		if filter != "" && it.Source != filter {
			continue
		}
		if it.WatchedAt.IsZero() {
			continue
		}
		b := it.WatchedAt.In(loc).Hour() / 3
		if b >= 0 && b < 8 {
			buckets[b]++
		}
	}
	for i := 1; i < 8; i++ {
		if buckets[i] > buckets[peakIdx] {
			peakIdx = i
		}
	}
	return buckets, peakIdx
}

// computeHubDurationBuckets aggregates items into 4 duration brackets:
// 0: <1m (短片), 1: 1-5m (中短), 2: 5-20m (中长), 3: >=20m (深度/剧集).
func computeHubDurationBuckets(items []hub.Item, filter hub.Source) (buckets [4]int, peakIdx int) {
	for _, it := range items {
		if filter != "" && it.Source != filter {
			continue
		}
		d := it.Duration
		if d <= 0 {
			d = it.Progress
		}
		if d <= 0 {
			continue
		}
		switch {
		case d < time.Minute:
			buckets[0]++
		case d < 5*time.Minute:
			buckets[1]++
		case d < 20*time.Minute:
			buckets[2]++
		default:
			buckets[3]++
		}
	}
	for i := 1; i < 4; i++ {
		if buckets[i] > buckets[peakIdx] {
			peakIdx = i
		}
	}
	return buckets, peakIdx
}

// computeHubWatchStreak counts consecutive calendar days (including today or
// yesterday) with at least one watch record.
func computeHubWatchStreak(items []hub.Item, filter hub.Source, now time.Time) int {
	loc := now.Location()
	if loc == nil {
		loc = time.Local
	}
	days := make(map[int]bool, 32)
	y, m, d := now.In(loc).Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, loc)
	for _, it := range items {
		if filter != "" && it.Source != filter {
			continue
		}
		if it.WatchedAt.IsZero() {
			continue
		}
		iy, im, id := it.WatchedAt.In(loc).Date()
		itemDay := time.Date(iy, im, id, 0, 0, 0, 0, loc)
		diff := int(math.Round(today.Sub(itemDay).Hours() / 24))
		if diff >= 0 && diff < 365 {
			days[diff] = true
		}
	}
	start := 0
	if !days[0] {
		if days[1] {
			start = 1
		} else {
			return 0
		}
	}
	streak := 0
	for off := start; off < 365 && days[off]; off++ {
		streak++
	}
	return streak
}

// drawHubBentoDashboard renders a full 2-row interactive BoardUI + EvilCharts
// Bento Analytics Dashboard at the top of Watch History:
//   Row 1: 4 Interactive Clickable Bento KPI Tiles (Today+Orb+Streak, Unfinished, Completion Ring, Total Duration)
//   Row 2: 2 EvilCharts Neon Chart Cards (3-Mode Trend/24h/Duration Suite + Cross-Platform Breakdown)
func (a *app) drawHubBentoDashboard(c *ui.Context, items []hub.Item, filter hub.Source, now time.Time) {
	stats := computeHubWatchStats(items, filter, now)
	if stats.TotalCount == 0 {
		return
	}
	u := &a.hubUI
	finRate := float32(0)
	if stats.TotalCount > 0 {
		finRate = clampF32(float32(stats.TotalCount-stats.UnfinishedCount)/float32(stats.TotalCount), 0, 1)
	}
	counts7 := computeHub7DayCounts(items, filter, now)
	max7, sum7 := 1, 0
	for _, v := range counts7 {
		sum7 += v
		if v > max7 {
			max7 = v
		}
	}
	streak := computeHubWatchStreak(items, filter, now)
	breakdown := computePlatformBreakdown(items)
	totalAll := len(items)

	ui.Column(c.Key("hub-bento-root")).Padding(10, 18, 4, 18).Gap(9).Children(func() {
		// Row 1: 4 Interactive Clickable BoardUI Bento KPI Tiles
		ui.Row(c.Key("hub-bento-kpi-row")).Gap(9).Wrap().AlignItems(ui.Stretch).Children(func() {
			kpi := func(k, label, val, sub, tip string, accent ui.Color, lit, selected bool, onClick func(), rightExtra func()) {
				tile := attachTactileSpring(ui.ButtonBase(c.Key("bento-kpi:"+k)).Height(54).Padding(8, 12).Gap(10).Radius(14).
					Row().AlignItems(ui.Center).Grow(1).MinWidth(134).FocusRing(false).Label(tl(label)).Tooltip(tl(tip)), 1.018, 0.975, 1.5)
				applyLiquidGlassCard(tile, accent, lit || selected)
				attachRotatingConicBorder(tile, 14, selected, accent)
				tile.Children(func() {
					ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
						ui.Text(c, tl(label)).FontSize(10.5).FontWeight(500).TextColor(onOff(selected, accent, pal.muted)).SingleLine()
						ui.Row(c).Gap(5).AlignItems(ui.Baseline).Children(func() {
							ui.Text(c, tl(val)).FontSize(16).FontWeight(700).TextColor(onOff(lit || selected, accent, pal.strong)).SingleLine()
							if sub != "" {
								ui.Text(c, tl(sub)).FontSize(10.5).TextColor(pal.faint).SingleLine()
							}
						})
					})
					if rightExtra != nil {
						rightExtra()
					}
				})
				if tile.Clicked() && onClick != nil {
					onClick()
				}
			}

			todaySub := "条"
			if streak >= 2 {
				todaySub = fmt.Sprintf("条 · 连看%d天", streak)
			}
			kpi("today", "今日观看", fmt.Sprintf("%d", stats.TodayCount), todaySub, "点击筛选「今天」的观看记录", pal.accent, stats.TodayCount > 0, u.timeRange == "today", func() {
				if u.timeRange == "today" {
					u.timeRange = ""
				} else {
					u.timeRange = "today"
				}
			}, func() {
				drawAgentOrb(c, "bento-today-orb", 18, pal.accent, stats.TodayCount > 0, stats.TodayCount > 0)
			})
			kpi("unfin", "待续播", fmt.Sprintf("%d", stats.UnfinishedCount), "条", "点击筛选「未看完」待续播列表", ui.Hex("#ff9f43"), stats.UnfinishedCount > 0, u.statusFilter == "unfinished" || u.unfinished, func() {
				if u.statusFilter == "unfinished" {
					u.statusFilter = ""
				} else {
					u.statusFilter = "unfinished"
					u.unfinished = false
				}
			}, nil)
			kpi("rate", "完播率", fmt.Sprintf("%d%%", int(math.Round(float64(finRate*100)))), fmt.Sprintf("共%d条", stats.TotalCount), "点击筛选「已看完」的记录", ui.Hex("#34d399"), finRate >= 0.6, u.statusFilter == "finished", func() {
				if u.statusFilter == "finished" {
					u.statusFilter = ""
				} else {
					u.statusFilter = "finished"
					u.unfinished = false
				}
			}, func() {
				drawMiniRingProgress(c, "bento-fin-ring", 30, finRate, ui.Hex("#34d399"))
			})
			durVal := "< 1m"
			if stats.TotalWatchedDur >= time.Minute {
				durVal = formatTotalWatchDur(stats.TotalWatchedDur)
			}
			kpi("dur", "累计时长", durVal, "", "点击切换「长视频 ≥3m」筛选", ui.Hex("#60a5fa"), u.longOnly, u.longOnly, func() {
				u.longOnly = !u.longOnly
			}, nil)
		})

		// Row 2: Dual EvilCharts Neon Data Visualizations
		ui.Row(c.Key("hub-bento-charts-row")).Gap(9).Wrap().AlignItems(ui.Stretch).Children(func() {
			// Card A: 3-Mode EvilCharts Suite (7-Day Smooth Spline / 24h Rhythm / Duration Profile)
			buckets24, peakBucket := computeHub24hBuckets(items, filter, now.Location())
			max24 := 1
			for _, v := range buckets24 {
				if v > max24 {
					max24 = v
				}
			}
			durBuckets, durPeak := computeHubDurationBuckets(items, filter)
			maxDurB, sumDurB := 1, 0
			for _, v := range durBuckets {
				sumDurB += v
				if v > maxDurB {
					maxDurB = v
				}
			}
			durLabels := [4]string{"<1m 短片", "1-5m 中短", "5-20m 长片", "20m+ 深度"}
			durCols := [4]ui.Color{ui.Hex("#fb7185"), ui.Hex("#a855f7"), ui.Hex("#60a5fa"), ui.Hex("#34d399")}

			trendCard := ui.Column(c.Key("bento-7day-card")).Padding(10, 14).Gap(6).Radius(14).Grow(1).MinWidth(280)
			applyLiquidGlassCard(trendCard, pal.accent, sum7 > 0)
			trendCard.Children(func() {
				ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(6).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						drawAgentOrb(c, "bento-trend-orb", 12, pal.accent, sum7 > 0, false)
						modeBtn := ui.Row(c.Key("bento-chart-seg")).Padding(2).Gap(2).Radius(8).
							Background(onOff(pal.dark, ui.RGBA(0, 0, 0, 0.28), ui.RGBA(15, 23, 42, 0.06))).
							Border(1, pal.hairline)
						modeBtn.Children(func() {
							for idx, lbl := range []string{"7天趋势", "24h分布", "时长画像"} {
								on := u.bentoChartMode == idx
								mb := ui.ButtonBase(c.Key(fmt.Sprintf("bento-cm:%d", idx))).Height(19).PaddingX(7).Radius(6).
									Center().FocusRing(false).Label(tl("切换图表：" + lbl))
								if on {
									mb.Background(pal.tabActiveBg).Border(1, pal.tabActiveBd)
								} else if mb.Hovered() {
									mb.Background(pal.hover)
								}
								mb.Children(func() {
									ui.Text(c, tl(lbl)).FontSize(10).FontWeight(onOff(on, 700, 500)).
										TextColor(onOff(on, pal.strong, pal.muted)).SingleLine()
								})
								if mb.Clicked() {
									u.bentoChartMode = idx
								}
							}
						})
					})
					switch u.bentoChartMode {
					case 1:
						peakLabel := fmt.Sprintf("高峰 %02d:00–%02d:00", peakBucket*3, peakBucket*3+3)
						ui.Text(c, tl(peakLabel)).FontSize(10.5).FontWeight(600).TextColor(pal.accent).SingleLine()
					case 2:
						pref := "偏爱 " + durLabels[durPeak]
						if sumDurB == 0 {
							pref = "暂无时长数据"
						}
						ui.Text(c, tl(pref)).FontSize(10.5).FontWeight(600).TextColor(durCols[durPeak]).SingleLine()
					default:
						ui.Text(c, tl(fmt.Sprintf("合计 %d 条 · 今日 %d", sum7, counts7[6]))).FontSize(10.5).TextColor(pal.muted).SingleLine()
					}
				})

				spark := ui.Box(c.Key("bento-7day-neon")).WidthPercent(100).Height(46)
				accent := pal.accent
				gridCol := onOff(pal.dark, ui.RGBA(255, 255, 255, 0.08), ui.RGBA(15, 23, 42, 0.08))
				barCol := onOff(pal.dark, ui.RGBA(255, 255, 255, 0.22), ui.RGBA(15, 23, 42, 0.20))
				chartMode := u.bentoChartMode
				spark.Draw(func(p *ui.Painter, r ui.Rect) {
					if r.W <= 12 || r.H <= 12 {
						return
					}
					padX, padY := float32(6), float32(5)
					gw := r.W - padX*2
					gh := r.H - padY*2
					p.Line(r.X+padX, r.Y+padY+gh*0.5, r.X+r.W-padX, r.Y+padY+gh*0.5, 0.75, gridCol)
					p.Line(r.X+padX, r.Y+padY+gh, r.X+r.W-padX, r.Y+padY+gh, 0.75, gridCol)

					switch chartMode {
					case 1:
						const nb = 8
						gap := float32(6)
						bw := (gw - gap*(nb-1)) / nb
						for i := 0; i < nb; i++ {
							frac := float32(buckets24[i]) / float32(max24)
							bh := max(3, gh*frac)
							x := r.X + padX + float32(i)*(bw+gap)
							y := r.Y + padY + gh - bh
							if i == peakBucket && buckets24[i] > 0 {
								p.Fill(ui.Rect{X: x - 1.5, Y: y - 1.5, W: bw + 3, H: bh + 1.5}, accent.Alpha(0.26), bw/2+1)
								p.FillGradient(ui.Rect{X: x, Y: y, W: bw, H: bh}, ui.LinearGradient{
									From: accent, To: ui.Hex("#a855f7"), Angle: 180, Oklab: true,
								}, min(bw/2, 4.5))
							} else {
								p.Fill(ui.Rect{X: x, Y: y, W: bw, H: bh}, barCol, min(bw/2, 4))
							}
						}
						return
					case 2:
						const nb = 4
						gap := float32(10)
						bw := (gw - gap*(nb-1)) / nb
						for i := 0; i < nb; i++ {
							frac := float32(durBuckets[i]) / float32(maxDurB)
							bh := max(4, gh*frac)
							x := r.X + padX + float32(i)*(bw+gap)
							y := r.Y + padY + gh - bh
							col := durCols[i]
							if i == durPeak && durBuckets[i] > 0 {
								p.Fill(ui.Rect{X: x - 2, Y: y - 2, W: bw + 4, H: bh + 2}, col.Alpha(0.24), 6)
							}
							p.FillGradient(ui.Rect{X: x, Y: y, W: bw, H: bh}, ui.LinearGradient{
								From: col, To: col.Alpha(0.45), Angle: 180, Oklab: true,
							}, 4.5)
						}
						return
					}

					// Mode 0: True Smooth Catmull-Rom Cubic Bézier Neon Area Spline
					const n = 7
					pts := make([][2]float32, n)
					for i := 0; i < n; i++ {
						x := r.X + padX + gw*float32(i)/float32(n-1)
						frac := float32(counts7[i]) / float32(max7)
						y := r.Y + padY + gh*(1-frac)
						pts[i] = [2]float32{x, y}
					}
					linePath, areaPath := buildSmoothSplinePath(pts, r.Y+r.H-padY)
					p.FillPathGradient(&areaPath, ui.LinearGradient{
						From:  accent.Alpha(0.36),
						To:    accent.Alpha(0.015),
						Angle: 180,
						Oklab: true,
					})
					p.StrokePath(&linePath, 5.4, accent.Alpha(0.22))
					p.StrokePathGradient(&linePath, 2.2, ui.LinearGradient{
						From: ui.Hex("#a855f7"), To: accent, Angle: 90, Oklab: true,
					})
					for i, pt := range pts {
						if i == n-1 {
							p.Fill(ui.Rect{X: pt[0] - 5.5, Y: pt[1] - 5.5, W: 11, H: 11}, accent.Alpha(0.30), 5.5)
							p.Fill(ui.Rect{X: pt[0] - 2.6, Y: pt[1] - 2.6, W: 5.2, H: 5.2}, ui.RGB(255, 255, 255), 2.6)
						} else if counts7[i] > 0 {
							p.Fill(ui.Rect{X: pt[0] - 2.2, Y: pt[1] - 2.2, W: 4.4, H: 4.4}, accent, 2.2)
						}
					}
				})

				// Crisp X-axis caption row below the EvilCharts canvas
				ui.Row(c.Key("bento-chart-axis")).Justify(ui.SpaceBetween).Padding(0, 4, 0, 4).Children(func() {
					switch u.bentoChartMode {
					case 1:
						for _, lbl := range []string{"00h", "06h", "12h", "18h", "24h"} {
							ui.Text(c, tl(lbl)).FontSize(9.5).TextColor(pal.faint).SingleLine()
						}
					case 2:
						for i, lbl := range durLabels {
							pct := 0
							if sumDurB > 0 {
								pct = int(math.Round(float64(durBuckets[i]) / float64(sumDurB) * 100))
							}
							ui.Text(c, tl(fmt.Sprintf("%s %d%%", lbl, pct))).FontSize(9.5).
								TextColor(onOff(i == durPeak && durBuckets[i] > 0, durCols[i], pal.faint)).SingleLine()
						}
					default:
						wdNames := [...]string{"日", "一", "二", "三", "四", "五", "六"}
						for i := 0; i < 7; i++ {
							day := now.AddDate(0, 0, -(6 - i))
							lbl := "周" + wdNames[day.Weekday()]
							if i == 6 {
								lbl = "今天"
							}
							ui.Text(c, tl(lbl)).FontSize(9.5).FontWeight(onOff(i == 6, 700, 400)).
								TextColor(onOff(i == 6, pal.accent, pal.faint)).SingleLine()
						}
					}
				})
			})

			// Card B: EvilCharts Cross-Platform Segmented Distribution Bar
			if len(breakdown) > 0 && totalAll > 0 {
				platCard := ui.Column(c.Key("bento-plat-card")).Padding(10, 14).Gap(8).Radius(14).Grow(1).MinWidth(240)
				applyLiquidGlassCard(platCard, ui.Hex("#60a5fa"), false)
				platCard.Children(func() {
					ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
						ui.Text(c, tl("跨平台观看分布")).FontSize(11.5).FontWeight(600).TextColor(pal.strong).SingleLine()
						rightMeta := fmt.Sprintf("%d 个平台", len(breakdown))
						if streak >= 1 {
							rightMeta = fmt.Sprintf("%d 个平台 · 连续 %d 天", len(breakdown), streak)
						}
						ui.Text(c, tl(rightMeta)).FontSize(10.5).TextColor(pal.muted).SingleLine()
					})
					// Multi-segment neon horizontal bar with soft glow
					bar := ui.Box(c.Key("bento-plat-bar")).WidthPercent(100).Height(10).Radius(5).Clip().
						Background(onOff(pal.dark, ui.RGBA(255, 255, 255, 0.08), ui.RGBA(15, 23, 42, 0.08)))
					bar.Draw(func(p *ui.Painter, r ui.Rect) {
						if r.W <= 2 {
							return
						}
						x := r.X
						for i, seg := range breakdown {
							frac := float32(seg.Count) / float32(totalAll)
							sw := max(5, r.W*frac)
							if i == len(breakdown)-1 || x+sw > r.X+r.W {
								sw = max(0, r.X+r.W-x)
							}
							if sw > 1 {
								sc := a.hubSourceColor(seg.Source)
								p.FillGradient(ui.Rect{X: x, Y: r.Y, W: sw - 1.5, H: r.H}, ui.LinearGradient{
									From: sc.Mix(ui.RGB(255, 255, 255), 0.14), To: sc, Angle: 180, Oklab: true,
								}, 3.5)
							}
							x += sw
						}
					})
					// Clickable platform share legend pills
					ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
						for _, seg := range breakdown[:min(4, len(breakdown))] {
							src := seg.Source
							sc := a.hubSourceColor(src)
							pct := int(math.Round(float64(seg.Count) / float64(totalAll) * 100))
							on := u.filter == src
							lb := attachTactileSpring(ui.ButtonBase(c.Key("bento-pl:"+string(src))).Height(21).PaddingX(8).Gap(4).Radius(10.5).
								Row().Center().FocusRing(false).Label(tl("筛选平台：" + a.hubSourceLabel(src))), 1.04, 0.95, 1)
							lb.Background(onOff(on, sc.Alpha(0.20), pal.pillBg)).Border(1, onOff(on, sc.Alpha(0.55), pal.hairline))
							lb.Children(func() {
								ui.Box(c).Size(5.5, 5.5).Radius(3).Background(sc)
								ui.Text(c, tl(fmt.Sprintf("%s %d%%", a.hubSourceLabel(src), pct))).FontSize(10).
									FontWeight(onOff(on, 700, 500)).TextColor(onOff(on, sc, pal.muted)).SingleLine()
							})
							if lb.Clicked() {
								if on {
									u.filter = ""
								} else {
									u.filter = src
								}
							}
						}
					})
				})
			}
		})

		// Frequent creators quick-filter chips directly below the Bento Dashboard
		if authors := topWatchedAuthors(items, filter, 5); len(authors) > 0 {
			ui.Row(c.Key("hub-top-authors-row")).Padding(1, 0, 0, 0).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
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
	})
}

// drawSettingsBentoHero renders a crisp zero-glass BoardUI live telemetry strip
// at the top of Settings showing Xo Rust Core, SuperRes, 10-band EQ, Sleep Timer,
// and Watch stats.
func (a *app) drawSettingsBentoHero(c *ui.Context) {
	xoActive := xo.Default().Active()
	xoVal := "待机中"
	if xoActive {
		xoVal = "Rust 运行中"
		if v := xo.Default().Version(); v != "" {
			if idx := strings.IndexByte(v, '/'); idx >= 0 {
				rest := v[idx+1:]
				if sp := strings.IndexByte(rest, ' '); sp > 0 {
					rest = rest[:sp]
				}
				xoVal = "Xo " + rest
			}
		}
	}
	srStats := uivideo.ActiveSuperResStats()
	srActive := uivideo.GetSuperResMode() != uivideo.SuperResOff
	srVal := "未启用"
	if srActive {
		if srStats.Badge != "" {
			srVal = srStats.Badge
		} else {
			srVal = "已开启"
		}
	}
	eqVal := "直通原声"
	if a.eq.Enabled {
		eqVal = a.eqPresetName()
	}
	sleepVal := "未开启"
	if s := a.sleepTimerShortLabel(); s != "" {
		sleepVal = s
	}
	todayVal := "0 条"
	if a.hub != nil && !a.hub.Paused() {
		st := computeHubWatchStats(a.hub.Recent(200), "", a.clockNow())
		todayVal = fmt.Sprintf("%d 条", st.TodayCount)
	}

	ui.Row(c.Key("settings-bento-hero")).Padding(10, 22, 10, 22).Gap(8).AlignItems(ui.Stretch).Children(func() {
		tile := func(k, title, val string, col ui.Color, active bool, onClick func()) {
			b := ui.ButtonBase(c.Key("set-hero:"+k)).Height(46).Padding(6, 11).Gap(8).Radius(14).
				Row().AlignItems(ui.Center).Grow(1).Shrink(1).MinWidth(0).FocusRing(false).Label(tl(title + "：" + val))
			baseBg := onOff(pal.dark, ui.Hex("#171c29"), ui.Hex("#f5f7fc"))
			bg := baseBg
			bd := onOff(pal.dark, ui.RGBA(255, 255, 255, 0.08), ui.RGBA(15, 23, 42, 0.08))
			if active {
				bg = baseBg.Mix(col, onOff(pal.dark, float32(0.11), 0.06))
				bd = col.Alpha(onOff(pal.dark, float32(0.36), 0.28))
			}
			if b.Hovered() || b.FocusVisible() {
				bg = bg.Mix(col, onOff(pal.dark, float32(0.08), 0.05))
				bd = onOff(active, col.Alpha(0.60), pal.focusBorder)
			}
			b.Background(bg).Border(1, bd)
			b.Children(func() {
				ui.Box(c).Size(8, 8).Radius(4).Background(onOff(active, col, pal.faint)).Shrink(0)
				ui.Column(c).Gap(1).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Text(c, tl(title)).FontSize(10).TextColor(pal.muted).SingleLine()
					ui.Text(c, tl(val)).FontSize(12).FontWeight(700).TextColor(onOff(active, col, pal.text)).SingleLine()
				})
			})
			if b.Clicked() && onClick != nil {
				onClick()
			}
		}

		tile("xo", "Xo 内核", xoVal, ui.Hex("#22c55e"), xoActive, func() {
			a.settingsPage = settingsAbout
		})
		tile("sr", "GPU 超分", srVal, ui.Hex("#38bdf8"), srActive, func() {
			a.settingsPage = settingsWatch
			a.settingsWatchTab = "enhance"
		})
		tile("eq", "10 段 EQ", eqVal, pal.accent, a.eq.Enabled, func() {
			a.settingsOpen = false
			a.eqOpen = true
		})
		tile("sleep", "睡眠定时", sleepVal, ui.Hex("#a78bfa"), a.sleepTimer.mode != sleepOff, func() {
			if a.sleepTimer.mode == sleepOff {
				a.setSleepTimerMinutes(30)
			} else {
				a.setSleepTimerMinutes(0)
			}
		})
		tile("hist", "今日观影", todayVal, ui.Hex("#34d399"), todayVal != "0 条", func() {
			a.settingsOpen = false
			a.openHubHistory()
		})
	})
}
