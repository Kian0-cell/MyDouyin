package app

import (
	"fmt"
	"math"
	"sort"
	"time"

	"douyin/internal/hub"
	"github.com/egoist/mygo/ui"
	uivideo "github.com/egoist/mygo/ui/video"
)

// ui_craft.go brings 9 flagship web-craft visual design systems natively to
// mygo/ui's GPU painter with zero web overhead:
//   - shaders.paper.design : dynamic breathing 3-blob GPU Aurora Mesh + dot-matrix grid
//   - hover.dev            : cursor-following radial Spotlight Sheen + rotating Conic border
//   - orbui.dev            : multi-ring breathing luminous status orb
//   - evilcharts.com       : glowing neon spline/area charts, radial rings, segmented bars
//   - boardui.com/awesmos  : modular 2-row Bento KPI & telemetry dashboards
//   - bencho/originkit/transitions : tactile spring micro-interactions & Oklab color glides

// attachAuroraMesh paints a living, ultra-slow breathing 3-blob GPU Aurora Mesh
// overlaid with an awesmos/paper-shaders radial-masked micro dot-matrix grid.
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
					{Color: accent.Alpha(0.125), At: 0},
					{Color: accent.Alpha(0.038), At: 0.46},
					{Color: ui.Transparent, At: 1},
				},
			}, 0)
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: cx2, Y: cy2}, Radius: rad * 1.05, Oklab: true,
				Stops: []ui.GradientStop{
					{Color: ui.RGBA(76, 130, 255, 0.115), At: 0},
					{Color: ui.RGBA(62, 102, 224, 0.035), At: 0.48},
					{Color: ui.Transparent, At: 1},
				},
			}, 0)
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: cx3, Y: cy3}, Radius: rad * 0.85, Oklab: true,
				Stops: []ui.GradientStop{
					{Color: ui.RGBA(168, 85, 247, 0.09), At: 0},
					{Color: ui.RGBA(120, 70, 220, 0.024), At: 0.50},
					{Color: ui.Transparent, At: 1},
				},
			}, 0)
		} else {
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: cx1, Y: cy1}, Radius: rad, Oklab: true,
				Stops: []ui.GradientStop{
					{Color: accent.Alpha(0.065), At: 0},
					{Color: ui.Transparent, At: 1},
				},
			}, 0)
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: cx2, Y: cy2}, Radius: rad, Oklab: true,
				Stops: []ui.GradientStop{
					{Color: ui.RGBA(96, 145, 255, 0.07), At: 0},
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
		angle := float32(math.Mod(t*58.0, 360.0))
		var rim ui.Path
		// Stroke outer rounded rim with a rotating conic gradient.
		p.StrokePathConicGradient(roundedRectPath(&rim, r, radius), 1.6, ui.ConicGradient{
			Center: ui.Point{X: 0.5, Y: 0.5},
			Angle:  angle,
			Stops: []ui.GradientStop{
				{Color: accent.Alpha(0.88 * vis), At: 0},
				{Color: ui.RGBA(120, 175, 255, 0.72*vis), At: 0.25},
				{Color: ui.RGBA(255, 255, 255, 0.14*vis), At: 0.52},
				{Color: ui.RGBA(185, 110, 255, 0.75*vis), At: 0.78},
				{Color: accent.Alpha(0.88 * vis), At: 1},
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
	orb := ui.Box(c.Key(key)).Size(size, size).Shrink(0)
	orb.Draw(func(p *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		pulse := float32(0)
		if active {
			t := float64(p.Now().UnixNano()) / 1e9
			pulse = float32(0.5 + 0.5*math.Sin(t*2.6))
			p.AnimationFrameRate(24)
		}
		haloR := (r.W * 0.5) * (0.82 + 0.18*pulse)
		if active {
			p.Fill(ui.Rect{X: cx - haloR, Y: cy - haloR, W: haloR * 2, H: haloR * 2}, color.Alpha(0.18+0.14*pulse), haloR)
		}
		coreR := r.W * 0.30
		p.Fill(ui.Rect{X: cx - coreR, Y: cy - coreR, W: coreR * 2, H: coreR * 2}, onOff(active, color, pal.faint), coreR)
		if active {
			gR := coreR * 0.42
			p.Fill(ui.Rect{X: cx - coreR*0.35 - gR, Y: cy - coreR*0.35 - gR, W: gR * 2, H: gR * 2}, ui.RGBA(255, 255, 255, 0.78), gR)
		}
	})
}

// drawMiniRingProgress paints an EvilCharts-style circular completion ring arc.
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
		bgPts := make([][2]float32, segs+1)
		for i := 0; i <= segs; i++ {
			a := -math.Pi/2 + 2*math.Pi*float64(i)/segs
			bgPts[i] = [2]float32{cx + rad*float32(math.Cos(a)), cy + rad*float32(math.Sin(a))}
		}
		p.StrokePolyline(bgPts, 2.4, trackCol)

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

// drawHubBentoDashboard renders a full 2-row BoardUI + EvilCharts Bento
// Analytics Dashboard at the top of Watch History:
//   Row 1: 4 Bento KPI Tiles (Today + Orb, Unfinished, Completion Ring, Total Duration)
//   Row 2: 2 EvilCharts Neon Chart Cards (7-Day Area Trend + Cross-Platform Breakdown)
func (a *app) drawHubBentoDashboard(c *ui.Context, items []hub.Item, filter hub.Source, now time.Time) {
	stats := computeHubWatchStats(items, filter, now)
	if stats.TotalCount == 0 {
		return
	}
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
	breakdown := computePlatformBreakdown(items)
	totalAll := len(items)

	ui.Column(c.Key("hub-bento-root")).Padding(10, 18, 4, 18).Gap(9).Children(func() {
		// Row 1: 4 Bento KPI Tiles
		ui.Row(c.Key("hub-bento-kpi-row")).Gap(9).Wrap().AlignItems(ui.Stretch).Children(func() {
			kpi := func(k, label, val, sub string, accent ui.Color, active bool, rightExtra func()) {
				tile := ui.Row(c.Key("bento-kpi:"+k)).Height(52).Padding(8, 12).Gap(10).Radius(14).
					AlignItems(ui.Center).Grow(1).MinWidth(130)
				applyLiquidGlassCard(tile, accent, active)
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
		})

		// Row 2: Dual EvilCharts Neon Data Visualizations
		ui.Row(c.Key("hub-bento-charts-row")).Gap(9).Wrap().AlignItems(ui.Stretch).Children(func() {
			// Card A: Toggleable EvilCharts 7-Day Trend Area Chart <-> 24h Hourly Rhythm Bar Chart
			u := &a.hubUI
			buckets24, peakBucket := computeHub24hBuckets(items, filter, now.Location())
			max24 := 1
			for _, v := range buckets24 {
				if v > max24 {
					max24 = v
				}
			}
			trendCard := ui.Column(c.Key("bento-7day-card")).Padding(10, 14).Gap(6).Radius(14).Grow(1).MinWidth(260)
			applyLiquidGlassCard(trendCard, pal.accent, sum7 > 0)
			trendCard.Children(func() {
				ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(6).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						drawStatusOrb(c, "bento-trend-orb", 10, pal.accent, sum7 > 0)
						modeBtn := ui.Row(c.Key("bento-chart-seg")).Padding(2).Gap(2).Radius(8).
							Background(onOff(pal.dark, ui.RGBA(0, 0, 0, 0.28), ui.RGBA(15, 23, 42, 0.06))).
							Border(1, pal.hairline)
						modeBtn.Children(func() {
							for idx, lbl := range []string{"7天趋势", "24h分布"} {
								on := u.bentoChartMode == idx
								mb := ui.ButtonBase(c.Key(fmt.Sprintf("bento-cm:%d", idx))).Height(19).PaddingX(7).Radius(6).
									Center().FocusRing(false).Label(tl("切换图表：" + lbl))
								if on {
									mb.Background(pal.tabActiveBg).Border(1, pal.tabActiveBd)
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
					if u.bentoChartMode == 0 {
						ui.Text(c, tl(fmt.Sprintf("合计 %d 条 · 今日 %d", sum7, counts7[6]))).FontSize(10.5).TextColor(pal.muted).SingleLine()
					} else {
						peakLabel := fmt.Sprintf("高峰 %02d:00–%02d:00", peakBucket*3, peakBucket*3+3)
						ui.Text(c, tl(peakLabel)).FontSize(10.5).TextColor(pal.accent).SingleLine()
					}
				})
				spark := ui.Box(c.Key("bento-7day-neon")).WidthPercent(100).Height(42)
				accent := pal.accent
				gridCol := onOff(pal.dark, ui.RGBA(255, 255, 255, 0.08), ui.RGBA(15, 23, 42, 0.08))
				barCol := onOff(pal.dark, ui.RGBA(255, 255, 255, 0.24), ui.RGBA(15, 23, 42, 0.22))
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

					if chartMode == 1 {
						const nb = 8
						gap := float32(6)
						bw := (gw - gap*(nb-1)) / nb
						for i := 0; i < nb; i++ {
							frac := float32(buckets24[i]) / float32(max24)
							bh := max(3, gh*frac)
							x := r.X + padX + float32(i)*(bw+gap)
							y := r.Y + padY + gh - bh
							if i == peakBucket && buckets24[i] > 0 {
								p.Fill(ui.Rect{X: x - 1.5, Y: y - 1.5, W: bw + 3, H: bh + 1.5}, accent.Alpha(0.24), bw/2+1)
								p.FillGradient(ui.Rect{X: x, Y: y, W: bw, H: bh}, ui.LinearGradient{
									From: accent, To: ui.Hex("#a855f7"), Angle: 180,
								}, min(bw/2, 4))
							} else {
								p.Fill(ui.Rect{X: x, Y: y, W: bw, H: bh}, barCol, min(bw/2, 4))
							}
						}
						return
					}

					const n = 7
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
						From:  accent.Alpha(0.34),
						To:    accent.Alpha(0.02),
						Angle: 180,
					})
					p.StrokePolyline(pts, 5.0, accent.Alpha(0.22))
					p.StrokePolyline(pts, 2.0, accent)
					for i, pt := range pts {
						if i == n-1 {
							p.Fill(ui.Rect{X: pt[0] - 5, Y: pt[1] - 5, W: 10, H: 10}, accent.Alpha(0.28), 5)
							p.Fill(ui.Rect{X: pt[0] - 2.5, Y: pt[1] - 2.5, W: 5, H: 5}, ui.RGB(255, 255, 255), 2.5)
						} else if counts7[i] > 0 {
							p.Fill(ui.Rect{X: pt[0] - 2.2, Y: pt[1] - 2.2, W: 4.4, H: 4.4}, accent, 2.2)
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
						ui.Text(c, tl(fmt.Sprintf("%d 个平台", len(breakdown)))).FontSize(10.5).TextColor(pal.muted).SingleLine()
					})
					// Multi-segment neon horizontal bar
					bar := ui.Box(c.Key("bento-plat-bar")).WidthPercent(100).Height(9).Radius(4.5).Clip().
						Background(onOff(pal.dark, ui.RGBA(255, 255, 255, 0.08), ui.RGBA(15, 23, 42, 0.08)))
					bar.Draw(func(p *ui.Painter, r ui.Rect) {
						if r.W <= 2 {
							return
						}
						x := r.X
						for i, seg := range breakdown {
							frac := float32(seg.Count) / float32(totalAll)
							sw := max(4, r.W*frac)
							if i == len(breakdown)-1 || x+sw > r.X+r.W {
								sw = max(0, r.X+r.W-x)
							}
							if sw > 0 {
								p.Fill(ui.Rect{X: x, Y: r.Y, W: sw - 1, H: r.H}, a.hubSourceColor(seg.Source), 3)
							}
							x += sw
						}
					})
					// Clickable platform share legend pills
					ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
						u := &a.hubUI
						for _, seg := range breakdown[:min(4, len(breakdown))] {
							src := seg.Source
							sc := a.hubSourceColor(src)
							pct := int(math.Round(float64(seg.Count) / float64(totalAll) * 100))
							on := u.filter == src
							lb := attachTactileSpring(ui.ButtonBase(c.Key("bento-pl:"+string(src))).Height(20).PaddingX(7).Gap(4).Radius(10).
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
			u := &a.hubUI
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

// drawSettingsBentoHero renders a BoardUI live telemetry Bento strip at the
// top of Settings showing SuperRes, 10-band EQ, Sleep Timer, and Watch stats.
func (a *app) drawSettingsBentoHero(c *ui.Context) {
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

	ui.Row(c.Key("settings-bento-hero")).Padding(10, 22, 4, 22).Gap(8).Wrap().AlignItems(ui.Stretch).Children(func() {
		tile := func(k, title, val string, col ui.Color, active bool, onClick func()) {
			b := attachTactileSpring(ui.ButtonBase(c.Key("set-hero:"+k)).Height(48).Padding(7, 11).Gap(8).Radius(13).
				Row().AlignItems(ui.Center).Grow(1).MinWidth(132).FocusRing(false).Label(tl(title+"："+val)), 1.02, 0.97, 1.5)
			applyLiquidGlassCard(b, col, active)
			b.Children(func() {
				drawStatusOrb(c, "set-hero-orb:"+k, 13, col, active)
				ui.Column(c).Gap(1).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, tl(title)).FontSize(10).TextColor(pal.muted).SingleLine()
					ui.Text(c, tl(val)).FontSize(12).FontWeight(700).TextColor(onOff(active, col, pal.text)).SingleLine()
				})
			})
			if b.Clicked() && onClick != nil {
				onClick()
			}
		}

		tile("sr", "GPU 超分", srVal, ui.Hex("#38bdf8"), srActive, func() {
			a.settingsPage = settingsLook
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
