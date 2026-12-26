package app

import (
	"fmt"
	"math"
	"time"

	"douyin/internal/media"
	"github.com/egoist/mygo/ui"
)

var iconEQ = strokeIcon(`<line x1="4" y1="21" x2="4" y2="14"/><line x1="4" y1="10" x2="4" y2="3"/><line x1="12" y1="21" x2="12" y2="12"/><line x1="12" y1="8" x2="12" y2="3"/><line x1="20" y1="21" x2="20" y2="16"/><line x1="20" y1="12" x2="20" y2="3"/><line x1="1" y1="14" x2="7" y2="14"/><line x1="9" y1="8" x2="15" y2="8"/><line x1="17" y1="16" x2="23" y2="16"/>`)

func (a *app) eqPresetName() string {
	if !a.eq.Enabled {
		return "关闭"
	}
	if p, ok := media.FindEQPreset(a.eq.Preset); ok {
		return p.Name
	}
	if a.eq.Preset == "custom" {
		return "自定义"
	}
	return "平直"
}

func (a *app) setEQConfig(cfg media.EQConfig, save bool) {
	a.eq = media.SanitizeEQConfig(cfg)
	media.SetGlobalEQ(a.eq)
	if save {
		a.saveSettings()
	}
}

func (a *app) applyEQPreset(id string) {
	p, ok := media.FindEQPreset(id)
	if !ok {
		return
	}
	cfg := media.EQConfig{
		Enabled:  true,
		Preset:   p.ID,
		PreampDB: p.PreampDB,
		Bands:    p.Bands,
	}
	a.setEQConfig(cfg, true)
}

func (a *app) resetEQFlat() {
	cfg := media.EQConfig{
		Enabled:  a.eq.Enabled,
		Preset:   "flat",
		PreampDB: 0,
	}
	a.setEQConfig(cfg, true)
}

// eqTopButton renders the top-bar Equalizer icon with an active accent dot
// whenever the 10-band EQ is enabled.
func (a *app) eqTopButton(c *ui.Context) {
	active := a.eq.Enabled || a.eqOpen
	tip := "音频均衡器 (Alt+E)"
	if a.eq.Enabled {
		tip = "音频均衡器：" + a.eqPresetName() + " (Alt+E)"
	}
	ui.Box(c.Key("eq-top-wrap")).Children(func() {
		col := onOff(a.eqOpen, pal.strong, onOff(a.eq.Enabled, pal.accent, pal.muted))
		if iconButton(c.Key("eq-top"), iconEQ, 16, col, tip).Clicked() {
			a.eqOpen = !a.eqOpen
		}
		if active && a.eq.Enabled {
			ui.Box(c).Absolute().Top(3).Right(3).HitTest(func(float32, float32, ui.Rect) bool { return false }).Children(func() {
				drawStatusOrb(c, "eq-top-orb", 10, pal.accent, true)
			})
		}
	})
}

// drawEQCurve paints the real-time 10-band biquad frequency response curve with
// logarithmic frequency gridlines, gradient area fill, glowing spline stroke,
// and interactive band nodes.
func (a *app) drawEQCurve(c *ui.Context) {
	card := ui.Box(c.Key("eq-curve-box")).WidthPercent(100).Height(152).Radius(16).Clip()
	applyLiquidGlassCard(card, pal.accent, a.eq.Enabled)
	attachRotatingConicBorder(card, 16, a.eq.Enabled, pal.accent)

	cfg := a.eq
	// Morph all 10 EQ bands & preamp smoothly with spring physics whenever the
	// user switches between the 15 flagship presets or hits Reset Flat.
	animCfg := cfg
	for i := 0; i < media.EQBandCount; i++ {
		target := float32(0)
		if cfg.Enabled {
			target = float32(cfg.Bands[i])
		}
		animCfg.Bands[i] = float64(card.AnimateTo(fmt.Sprintf("eq-b-%d", i), target, springCurve))
	}
	preTarget := float32(0)
	if cfg.Enabled {
		preTarget = float32(cfg.PreampDB)
	}
	animCfg.PreampDB = float64(card.AnimateTo("eq-pre", preTarget, springCurve))
	animCfg.Enabled = true

	accent := pal.accent
	dark := pal.dark
	card.Draw(func(p *ui.Painter, r ui.Rect) {
		padL, padR, padT, padB := float32(38), float32(18), float32(14), float32(22)
		gx := r.X + padL
		gy := r.Y + padT
		gw := max(r.W-padL-padR, 1)
		gh := max(r.H-padT-padB, 1)

		const (
			minFreq = 24.0
			maxFreq = 20000.0
			maxDB   = 14.0
		)
		logMin := math.Log10(minFreq)
		logSpan := math.Log10(maxFreq) - logMin
		freqToX := func(hz float64) float32 {
			t := (math.Log10(hz) - logMin) / logSpan
			if t < 0 {
				t = 0
			} else if t > 1 {
				t = 1
			}
			return gx + float32(t)*gw
		}
		dbToY := func(db float64) float32 {
			if db > maxDB {
				db = maxDB
			} else if db < -maxDB {
				db = -maxDB
			}
			t := (maxDB - db) / (2 * maxDB)
			return gy + float32(t)*gh
		}

		gridCol := onOff(dark, ui.RGBA(255, 255, 255, 0.08), ui.RGBA(15, 23, 42, 0.08))
		zeroCol := onOff(dark, ui.RGBA(255, 255, 255, 0.22), ui.RGBA(15, 23, 42, 0.22))

		// Horizontal dB gridlines (+12, +6, 0, -6, -12)
		for _, db := range []float64{12, 6, 0, -6, -12} {
			y := dbToY(db)
			col := gridCol
			w := float32(1)
			if db == 0 {
				col = zeroCol
				w = 1.25
			}
			p.Line(gx, y, gx+gw, y, w, col)
		}

		// Vertical band frequency guides
		for _, hz := range media.EQBandFreqs {
			x := freqToX(hz)
			p.Line(x, gy, x, gy+gh, 0.75, gridCol)
		}

		// Sample exact biquad cascade frequency response across 72 log-spaced points
		const samples = 72
		pts := make([][2]float32, samples)
		zeroY := dbToY(0)
		var fillPath ui.Path
		for i := 0; i < samples; i++ {
			t := float64(i) / float64(samples-1)
			hz := math.Pow(10, logMin+t*logSpan)
			db := media.EvaluateEQResponseDB(animCfg, hz)
			x := gx + float32(t)*gw
			y := dbToY(db)
			pts[i] = [2]float32{x, y}
			if i == 0 {
				fillPath.MoveTo(x, zeroY)
				fillPath.LineTo(x, y)
			} else {
				fillPath.LineTo(x, y)
			}
		}
		fillPath.LineTo(gx+gw, zeroY)
		fillPath.Close()

		lineCol := onOff(cfg.Enabled, accent, onOff(dark, ui.RGBA(180, 195, 220, 0.45), ui.RGBA(100, 116, 139, 0.45)))
		fillTop := onOff(cfg.Enabled, accent.Alpha(0.32), lineCol.Alpha(0.14))
		fillBot := onOff(cfg.Enabled, accent.Alpha(0.03), lineCol.Alpha(0.02))
		p.FillPathGradient(&fillPath, ui.LinearGradient{
			From:  fillTop,
			To:    fillBot,
			Angle: 180,
		})

		// Outer glow + EvilCharts multi-stop neon spectrum gradient curve core
		var curvePath ui.Path
		for i, pt := range pts {
			if i == 0 {
				curvePath.MoveTo(pt[0], pt[1])
			} else {
				curvePath.LineTo(pt[0], pt[1])
			}
		}
		if cfg.Enabled {
			p.StrokePolyline(pts, 6.5, accent.Alpha(0.24))
			p.StrokePathGradient(&curvePath, 2.4, ui.LinearGradient{
				Angle: 90,
				Oklab: true,
				Stops: []ui.GradientStop{
					{Color: accent, At: 0},
					{Color: ui.Hex("#38bdf8"), At: 0.52},
					{Color: ui.Hex("#a855f7"), At: 1},
				},
			})
		} else {
			p.StrokePolyline(pts, 2.2, lineCol)
		}

		// EvilCharts-style luminous vertical beam under boosted/cut bands + glowing nodes
		for i, hz := range media.EQBandFreqs {
			x := freqToX(hz)
			y := dbToY(media.EvaluateEQResponseDB(animCfg, hz))
			if cfg.Enabled && math.Abs(animCfg.Bands[i]) >= 0.4 {
				p.Line(x, zeroY, x, y, 2.2, accent.Alpha(0.20))
			}
			if cfg.Enabled {
				p.Fill(ui.Rect{X: x - 6, Y: y - 6, W: 12, H: 12}, accent.Alpha(0.28), 6)
			}
			dotCol := onOff(cfg.Enabled && math.Abs(cfg.Bands[i]) >= 0.1, ui.RGB(255, 255, 255), lineCol)
			p.Fill(ui.Rect{X: x - 3, Y: y - 3, W: 6, H: 6}, dotCol, 3)
			if cfg.Enabled {
				p.Stroke(ui.Rect{X: x - 3.5, Y: y - 3.5, W: 7, H: 7}, accent, 3.5, 1.2)
			}
		}
	})

	// Left dB axis labels overlaid cleanly inside the chart card
	card.Children(func() {
		ui.Column(c).Absolute().Left(6).Top(8).Height(124).Justify(ui.SpaceBetween).HitTest(func(float32, float32, ui.Rect) bool { return false }).Children(func() {
			for _, lbl := range []string{"+12", "+6", " 0", "-6", "-12"} {
				ui.Text(c, lbl).FontSize(10).TextColor(pal.faint).SingleLine()
			}
		})
		// Bottom frequency axis tick labels
		ui.Row(c).Absolute().Left(36).Right(14).Bottom(4).Justify(ui.SpaceBetween).HitTest(func(float32, float32, ui.Rect) bool { return false }).Children(func() {
			for _, lbl := range []string{"31Hz", "125Hz", "500Hz", "1kHz", "4kHz", "16kHz"} {
				ui.Text(c, lbl).FontSize(9.5).TextColor(pal.faint).SingleLine()
			}
		})
	})
}

// eqDialog renders the Liquid Glass 10-Band Audio Equalizer modal.
func (a *app) eqDialog(c *ui.Context) {
	if !a.eqOpen {
		return
	}
	panelW, _, topPad := dialogSafeSize(c, 760, 660, 24, 36)
	ui.DialogBase(c.Key("eq-studio"), &a.eqOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, onOff[float32](pal.dark, 0.58, 0.28)))
		if topPad > 0 {
			back.Padding(topPad, 0, 16, 0)
		}
		applyLiquidGlassPanel(panel.Width(panelW).Radius(22).Padding(20, 24).Gap(12).Clip()).
			Transition(modalTransition).Label(tl("音频均衡器"))
		panel.Children(func() {
			// Header
			ui.Row(c).WidthPercent(100).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(12).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
					badge := ui.Box(c).Size(34, 34).Radius(11).Justify(ui.Center).AlignItems(ui.Center).
						Background(onOff(a.eq.Enabled, pal.accent.Alpha(0.20), pal.raised)).
						Border(1, onOff(a.eq.Enabled, pal.accent.Alpha(0.50), pal.hairline))
					badge.Children(func() {
						ui.Icon(c, iconEQ).Size(17, 17).TextColor(onOff(a.eq.Enabled, pal.accent, pal.muted))
					})
					ui.Column(c).Gap(2).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c, "音频均衡器").FontSize(17).FontWeight(700).TextColor(pal.strong)
							pillBg := onOff(a.eq.Enabled, pal.accent.Alpha(0.18), pal.raised)
							pillBorder := onOff(a.eq.Enabled, pal.accent.Alpha(0.45), pal.hairline)
							ui.Row(c).Padding(2, 8).Radius(99).Gap(5).AlignItems(ui.Center).Background(pillBg).Border(1, pillBorder).Children(func() {
								drawStatusOrb(c, "eq-status-orb", 12, pal.accent, a.eq.Enabled)
								txt := onOff(a.eq.Enabled, "实时生效 · "+a.eqPresetName(), "直通原声")
								ui.Text(c, txt).FontSize(11).FontWeight(600).TextColor(onOff(a.eq.Enabled, pal.accent, pal.muted)).SingleLine()
							})
						})
						ui.Text(c, "10 段 Biquad IIR 实时调音 · 软限幅防破音 · 拖动即时生效").FontSize(11.5).TextColor(pal.muted)
					})
				})
				ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
					on := a.eq.Enabled
					if ui.Switch(c.Key("eq-master-switch"), &on).Label(tl("启用音频均衡器")).Changed() {
						cfg := a.eq
						cfg.Enabled = on
						a.setEQConfig(cfg, true)
					}
					closeBtn := ui.ButtonBase(c.Key("eq-close")).Size(30, 30).Radius(10).Justify(ui.Center).AlignItems(ui.Center).FocusRing(false).Label(tl("关闭均衡器"))
					closeBtn.Background(onOff(closeBtn.Hovered(), pal.raised, ui.Color{})).Border(1, onOff(closeBtn.Hovered(), pal.hairline, ui.Color{}))
					closeBtn.Children(func() { ui.Icon(c, iconClose).Size(14, 14).TextColor(pal.muted) })
					if closeBtn.Clicked() {
						a.eqOpen = false
					}
				})
			})

			// Top One-Click Flagship Presets Showcase (for effortless 1-click tuning)
			presetCard := ui.Column(c.Key("eq-presets-card")).WidthPercent(100).Radius(16).Padding(12, 14).Gap(8)
			applyLiquidGlassCard(presetCard, pal.accent, a.eq.Enabled)
			presetCard.Children(func() {
				ui.Row(c).WidthPercent(100).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(c, "顶级大师调音预设").FontSize(12.5).FontWeight(700).TextColor(pal.strong).SingleLine()
						ui.Text(c, "· 不会调直接点选，一键切换即时生效").FontSize(11).TextColor(pal.faint).SingleLine()
					})
					if a.eq.Enabled && a.eq.Preset == "custom" {
						ui.Box(c).Height(22).PaddingX(9).Radius(99).AlignItems(ui.Center).Justify(ui.Center).
							Background(pal.accent.Alpha(0.18)).Border(1, pal.accent.Alpha(0.55)).Children(func() {
							ui.Text(c, "当前：自定义微调").FontSize(10.5).FontWeight(600).TextColor(pal.strong).SingleLine()
						})
					}
				})
				ui.Row(c).WidthPercent(100).Gap(6).Wrap().Children(func() {
					for _, preset := range media.EQPresets {
						active := a.eq.Enabled && a.eq.Preset == preset.ID
						featured := preset.Tag != ""
						btn := attachTactileSpring(ui.ButtonBase(c.Key("eq-preset:"+preset.ID)).Height(28).PaddingX(10).Radius(99).
							AlignItems(ui.Center).Gap(5).FocusRing(false).Label(tl("均衡器预设：" + preset.Name)), 1.03, 0.96, 1)
						if active {
							btn.Background(pal.accent.Alpha(0.24)).Border(1, pal.accent.Alpha(0.70))
						} else if btn.Hovered() {
							btn.Background(pal.raised).Border(1, onOff(featured, pal.accent.Alpha(0.38), pal.hairline))
						} else if featured {
							btn.Background(pal.accent.Alpha(0.08)).Border(1, pal.accent.Alpha(0.26))
						} else {
							btn.Background(pal.pillBg).Border(1, pal.hairline)
						}
						btn.Children(func() {
							ui.Text(c, preset.Name).FontSize(12).FontWeight(onOff(active || featured, 600, 500)).
								TextColor(onOff(active, pal.strong, pal.text)).SingleLine()
							if featured {
								tagCol := onOff(preset.Tag == "旗舰", pal.accent, pal.muted)
								if active {
									tagCol = pal.accent
								}
								ui.Box(c).Padding(1, 5).Radius(99).Background(tagCol.Alpha(0.18)).Children(func() {
									ui.Text(c, preset.Tag).FontSize(9.5).FontWeight(700).TextColor(tagCol).SingleLine()
								})
							}
						})
						if btn.Clicked() {
							a.applyEQPreset(preset.ID)
							a.toast = "已切换音效：" + preset.Name
						}
					}
				})
				if p, ok := media.FindEQPreset(a.eq.Preset); ok {
					ui.Text(c, "✨ "+p.Name+"："+p.Desc).FontSize(11.5).TextColor(pal.muted)
				} else if a.eq.Preset == "custom" {
					ui.Text(c, "🎛 自定义曲线：可自由拖动下方 10 段推子微调，或点击上方任意大师预设一键切换").FontSize(11.5).TextColor(pal.muted)
				}
			})

			// Live Frequency Response Curve
			a.drawEQCurve(c)

			// 10-Band Vertical Liquid Glass Sliders
			bandCard := ui.Row(c.Key("eq-bands-card")).WidthPercent(100).Radius(16).Padding(14, 12).Justify(ui.SpaceBetween).AlignItems(ui.Center)
			applyLiquidGlassCard(bandCard, pal.accent, false)
			bandCard.Children(func() {
				for i := 0; i < media.EQBandCount; i++ {
					bandIdx := i
					val := a.eq.Bands[bandIdx]
					ui.Column(c.Key(fmt.Sprintf("eq-band-col-%d", bandIdx))).Width(56).AlignItems(ui.Center).Gap(6).Children(func() {
						valTxt := "0.0"
						if val > 0.05 {
							valTxt = fmt.Sprintf("+%.1f", val)
						} else if val < -0.05 {
							valTxt = fmt.Sprintf("%.1f", val)
						}
						valCol := pal.muted
						if a.eq.Enabled && math.Abs(val) >= 0.1 {
							valCol = pal.accent
						}
						ui.Text(c, valTxt).FontSize(11).FontWeight(600).TextColor(valCol).SingleLine()

						sl := ui.SliderBase(c.Key(fmt.Sprintf("eq-band-sl-%d", bandIdx)), &val, media.EQMinGainDB, media.EQMaxGainDB).
							Vertical().Size(32, 128).PaddingY(7).Step(0.5).FocusRing(false).
							Label(tl(media.EQBandLabels[bandIdx] + " Hz 增益"))
						frac := float32((val - media.EQMinGainDB) / (media.EQMaxGainDB - media.EQMinGainDB))
						sliderAccent := onOff(a.eq.Enabled, pal.accent, pal.faint)
						attachLiquidSliderV(sl, frac, sliderAccent)
						if sl.Changed() {
							cfg := a.eq
							cfg.Enabled = true
							cfg.Preset = "custom"
							cfg.Bands[bandIdx] = math.Round(val*2) / 2
							a.setEQConfig(cfg, true)
						}

						freqLbl := media.EQBandLabels[bandIdx]
						ui.Text(c, freqLbl).FontSize(11.5).FontWeight(600).TextColor(pal.text).SingleLine()
						if bandIdx == 0 {
							ui.Text(c, "低架").FontSize(9.5).TextColor(pal.faint).SingleLine()
						} else if bandIdx == media.EQBandCount-1 {
							ui.Text(c, "高架").FontSize(9.5).TextColor(pal.faint).SingleLine()
						} else {
							ui.Text(c, "Hz").FontSize(9.5).TextColor(pal.faint).SingleLine()
						}
					})
				}
			})

			// Footer: Preamp Liquid Glass slider + Reset + Done
			ui.Row(c).WidthPercent(100).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(12).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
					ui.Text(c, "前置增益").FontSize(12.5).FontWeight(600).TextColor(pal.text).SingleLine()
					pre := a.eq.PreampDB
					sl := ui.SliderBase(c.Key("eq-preamp-sl"), &pre, media.EQMinPreampDB, media.EQMaxPreampDB).
						Size(150, 26).PaddingX(8).Step(0.5).FocusRing(false).Label(tl("前置增益"))
					frac := float32((pre - media.EQMinPreampDB) / (media.EQMaxPreampDB - media.EQMinPreampDB))
					attachLiquidSliderH(sl, frac, onOff(a.eq.Enabled, pal.accent, pal.faint))
					if sl.Changed() {
						cfg := a.eq
						cfg.Enabled = true
						cfg.PreampDB = math.Round(pre*2) / 2
						a.setEQConfig(cfg, true)
					}
					preTxt := fmt.Sprintf("%+.1f dB", a.eq.PreampDB)
					if math.Abs(a.eq.PreampDB) < 0.05 {
						preTxt = "0.0 dB"
					}
					ui.Text(c, preTxt).FontSize(12).FontWeight(600).TextColor(pal.muted).Width(56).SingleLine()
				})

				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					resetBtn := ui.ButtonBase(c.Key("eq-reset")).Height(32).PaddingX(13).Radius(10).
						AlignItems(ui.Center).FocusRing(false).Label(tl("重置均衡器"))
					resetBtn.Background(onOff(resetBtn.Hovered(), pal.raised, pal.pillBg)).Border(1, pal.hairline)
					resetBtn.Children(func() { ui.Text(c, "一键归零").FontSize(12.5).TextColor(pal.text) })
					if resetBtn.Clicked() {
						a.resetEQFlat()
						a.toast = "均衡器已归零"
					}

					doneBtn := ui.ButtonBase(c.Key("eq-done")).Height(32).PaddingX(16).Radius(10).
						AlignItems(ui.Center).FocusRing(false).Label(tl("完成"))
					doneBtn.Background(onOff(doneBtn.Hovered(), pal.accent.Mix(ui.RGB(255, 255, 255), 0.12), pal.accent))
					doneBtn.Children(func() { ui.Text(c, "完成").FontSize(12.5).FontWeight(600).TextColor(ui.RGB(255, 255, 255)) })
					if doneBtn.Clicked() {
						a.eqOpen = false
					}
				})
			})
		})
	})
	_ = time.Millisecond
}
