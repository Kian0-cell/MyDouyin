package app

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
)

var iconTimer = strokeIcon(`<circle cx="12" cy="13" r="8"/><path d="M12 9v4l2.5 2.5"/><path d="M5 3 2 6"/><path d="m22 6-3-3"/><path d="M10 2h4"/>`)

type sleepTimerMode int

const (
	sleepOff sleepTimerMode = iota
	sleepCountdown
	sleepAfterVideo
)

type sleepTimerState struct {
	mode       sleepTimerMode
	deadline   time.Time
	slotID     string // for sleepAfterVideo: pause when this video finishes or switches
	warned1Min bool
	menuOpen   bool
}

type abLoopState struct {
	slotID string
	a, b   time.Duration
	hasA   bool
	hasB   bool
}

type viewingOSDState struct {
	title   string
	sub     string
	barFrac float32 // <0 = hidden, 0..1 = glowing Liquid Glass progress bar
	until   time.Time
}

func (a *app) triggerViewingOSD(title, sub string, dur time.Duration) {
	a.triggerViewingOSDBar(title, sub, -1, dur)
}

func (a *app) triggerViewingOSDBar(title, sub string, barFrac float32, dur time.Duration) {
	if dur <= 0 {
		dur = 1800 * time.Millisecond
	}
	a.viewingOSD = viewingOSDState{
		title:   title,
		sub:     sub,
		barFrac: barFrac,
		until:   a.clockNow().Add(dur),
	}
}

func (a *app) setSleepTimerMinutes(mins int) {
	if mins <= 0 {
		a.sleepTimer = sleepTimerState{}
		a.triggerViewingOSD("睡眠定时已关闭", "", 1800*time.Millisecond)
		return
	}
	a.sleepTimer = sleepTimerState{
		mode:     sleepCountdown,
		deadline: a.clockNow().Add(time.Duration(mins) * time.Minute),
	}
	a.triggerViewingOSD(fmt.Sprintf("睡眠定时：%d 分钟后自动暂停", mins), "到点自动静音并暂停播放", 2400*time.Millisecond)
}

func (a *app) setSleepAfterCurrentVideo() {
	id := ""
	if s := a.shownVideo(); s != nil {
		id = s.v.ID
	}
	a.sleepTimer = sleepTimerState{
		mode:   sleepAfterVideo,
		slotID: id,
	}
	a.triggerViewingOSD("睡眠定时：播完当前视频后停止", "当前视频播放结束时自动暂停", 2400*time.Millisecond)
}

func (a *app) sleepTimerShortLabel() string {
	switch a.sleepTimer.mode {
	case sleepCountdown:
		rem := a.sleepTimer.deadline.Sub(a.clockNow())
		if rem <= 0 {
			return "0m"
		}
		mins := int((rem + 59*time.Second) / time.Minute)
		return fmt.Sprintf("%dm", max(1, mins))
	case sleepAfterVideo:
		return "播完停"
	default:
		return ""
	}
}

// tickSleepTimer checks the active sleep timer each frame and pauses playback
// cleanly once the deadline expires or the current video finishes.
func (a *app) tickSleepTimer(c *ui.Context) {
	st := &a.sleepTimer
	if st.mode == sleepOff {
		return
	}
	now := a.clockNow()
	switch st.mode {
	case sleepCountdown:
		rem := st.deadline.Sub(now)
		if rem <= 0 {
			*st = sleepTimerState{}
			a.pauseForSleepTimer()
			return
		}
		if rem <= time.Minute && !st.warned1Min {
			st.warned1Min = true
			a.triggerViewingOSD("睡眠定时还剩 1 分钟", "即将自动暂停播放", 3000*time.Millisecond)
		}
		c.After(min(rem, 10*time.Second))
	case sleepAfterVideo:
		if s := a.shownVideo(); s != nil && s.v.ID != "" {
			if st.slotID == "" {
				st.slotID = s.v.ID
			} else if st.slotID != s.v.ID {
				// Auto-next advanced to a new video -> pause immediately!
				*st = sleepTimerState{}
				a.pauseForSleepTimer()
				return
			}
			dur := slotDuration(s)
			pos := s.at()
			if dur > 5*time.Second && pos >= dur-400*time.Millisecond {
				*st = sleepTimerState{}
				a.pauseForSleepTimer()
				return
			}
		}
	}
}

func (a *app) pauseForSleepTimer() {
	a.paused = true
	if s := a.shownVideo(); s != nil {
		s.pause()
	}
	a.triggerViewingOSD("睡眠定时已到", "已为你自动暂停播放，晚安", 5000*time.Millisecond)
}

// sleepTimerTopButton renders a compact top-bar Sleep Timer button with live
// countdown badge and a Liquid Glass quick picker popover.
func (a *app) sleepTimerTopButton(c *ui.Context) {
	active := a.sleepTimer.mode != sleepOff
	lbl := a.sleepTimerShortLabel()
	tip := "睡眠定时"
	if active {
		tip = "睡眠定时：" + lbl
	}
	var anchor ui.Element
	if active {
		btn := attachTactileSpring(ui.ButtonBase(c.Key("sleep-top-active")).Height(26).PaddingX(8).Radius(13).Row().Center().Gap(4).
			FocusRing(false).Background(pal.accent.Alpha(0.16)).Border(1, pal.accent.Alpha(0.45)).
			Label(tl(tip)).Tooltip(tl(tip)), 1.03, 0.96, 1)
		btn.Children(func() {
			drawAgentOrb(c, "sleep-top-orb", 13, pal.accent, true, true)
			ui.Text(c, tl(lbl)).FontSize(11).FontWeight(700).TextColor(pal.accent).SingleLine()
		})
		if btn.Clicked() {
			a.sleepTimer.menuOpen = !a.sleepTimer.menuOpen
		}
		anchor = btn
	} else {
		btn := iconButton(c.Key("sleep-top"), iconTimer, 15.5, pal.muted, tip)
		if btn.Clicked() {
			a.sleepTimer.menuOpen = !a.sleepTimer.menuOpen
		}
		anchor = btn
	}
	if a.sleepTimer.menuOpen {
		ui.PopoverBase(c.Key("sleep-menu"), anchor, &a.sleepTimer.menuOpen, func(panel ui.Element) {
			applyLiquidGlassChrome(panel.AttachTo(anchor, ui.AnchorBottom, ui.AnchorTop).Margin(6, 0, 0, 0).
				Width(188).Padding(6).Gap(2).Radius(14)).Transition(popoverTransition)
			panel.Children(func() {
				ui.Row(c).Padding(4, 8, 4, 8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Text(c, tl("睡眠定时")).FontSize(11).FontWeight(700).TextColor(pal.muted)
					if a.sleepTimer.mode == sleepCountdown {
						rem := max(0, a.sleepTimer.deadline.Sub(a.clockNow()))
						ui.Text(c, tl("剩余 "+formatResumeClock(rem))).FontSize(10.5).FontWeight(700).TextColor(pal.accent)
					} else if a.sleepTimer.mode == sleepAfterVideo {
						ui.Text(c, tl("播完即停")).FontSize(10.5).FontWeight(700).TextColor(pal.accent)
					}
				})
				opt := func(key, text string, selected bool, fn func()) {
					b := ui.ButtonBase(c.Key("sleep-opt:"+key)).Height(30).PaddingX(10).Radius(8).Row().AlignItems(ui.Center).
						Justify(ui.SpaceBetween).FocusRing(false).Label(tl(text))
					if selected {
						b.Background(pal.accent.Alpha(0.18))
					} else if b.Hovered() {
						b.Background(pal.hover)
					}
					b.Children(func() {
						ui.Text(c, tl(text)).FontSize(12.5).FontWeight(onOff(selected, 600, 500)).
							TextColor(onOff(selected, pal.accent, pal.text)).SingleLine()
						if selected {
							drawStatusOrb(c, "sleep-sel:"+key, 10, pal.accent, true)
						}
					})
					if b.Clicked() {
						a.sleepTimer.menuOpen = false
						fn()
					}
				}
				opt("15", "15 分钟后暂停", false, func() { a.setSleepTimerMinutes(15) })
				opt("30", "30 分钟后暂停", false, func() { a.setSleepTimerMinutes(30) })
				opt("45", "45 分钟后暂停", false, func() { a.setSleepTimerMinutes(45) })
				opt("60", "60 分钟后暂停", false, func() { a.setSleepTimerMinutes(60) })
				opt("after", "播完当前视频停止", a.sleepTimer.mode == sleepAfterVideo, func() { a.setSleepAfterCurrentVideo() })
				if active {
					ui.Box(c).Height(1).Margin(3, 6).Background(pal.hairline)
					opt("off", "关闭睡眠定时", false, func() { a.setSleepTimerMinutes(0) })
				}
			})
		})
	}
}

// abLoopKeys registers [ (set A), ] (set B), and \ (clear A-B loop) shortcuts
// during short-video playback.
func (a *app) abLoopKeys(c *ui.Context, blocked bool) {
	if blocked || !a.isShortVideo() {
		return
	}
	s := a.shownVideo()
	if s == nil || s.v.Live != nil || s.v.IsAlbum() {
		return
	}
	c.OnShortcut(0, ui.KeyBracketLeft, func() {
		if c.ShortcutRepeated() {
			return
		}
		pos := s.at()
		a.abLoop.slotID = s.v.ID
		a.abLoop.a = pos
		a.abLoop.hasA = true
		if a.abLoop.hasB && a.abLoop.b <= pos+500*time.Millisecond {
			a.abLoop.hasB = false
		}
		a.triggerViewingOSD("已设循环起点 A · "+formatResumeClock(pos), "按 ] 设置终点 B，按 \\ 取消循环", 2200*time.Millisecond)
	})
	c.OnShortcut(0, ui.KeyBracketRight, func() {
		if c.ShortcutRepeated() {
			return
		}
		pos := s.at()
		if !a.abLoop.hasA || a.abLoop.slotID != s.v.ID {
			a.abLoop.slotID = s.v.ID
			a.abLoop.a = 0
			a.abLoop.hasA = true
		}
		if pos <= a.abLoop.a+500*time.Millisecond {
			a.triggerViewingOSD("终点 B 需晚于起点 A", "请播放一段后再按 ]", 1800*time.Millisecond)
			return
		}
		a.abLoop.b = pos
		a.abLoop.hasB = true
		a.seek(s, a.abLoop.a)
		a.triggerViewingOSD(
			fmt.Sprintf("A-B 循环开启 · %s → %s", formatResumeClock(a.abLoop.a), formatResumeClock(a.abLoop.b)),
			"按 \\ 键可随时退出循环", 2400*time.Millisecond,
		)
	})
	c.OnShortcut(0, ui.KeyBackslash, func() {
		if !c.ShortcutRepeated() && (a.abLoop.hasA || a.abLoop.hasB) {
			a.abLoop = abLoopState{}
			a.triggerViewingOSD("已关闭 A-B 片段循环", "", 1600*time.Millisecond)
		}
	})
	c.OnShortcut(0, ui.KeyL, func() {
		if c.ShortcutRepeated() {
			return
		}
		a.autoNext = !a.autoNext
		a.saveSettings()
		if a.autoNext {
			a.triggerViewingOSD("▶ 已切换为自动连播", "播完当前视频自动切下一条", 1800*time.Millisecond)
		} else {
			a.triggerViewingOSD("🔁 单集循环已开启", "当前视频将循环播放（按 L 切回连播）", 1800*time.Millisecond)
		}
	})
}

// tickABLoop enforces seamless A->B looping on the active short video.
func (a *app) tickABLoop() {
	if !a.abLoop.hasA && !a.abLoop.hasB {
		return
	}
	s := a.shownVideo()
	if s == nil || s.v.ID != a.abLoop.slotID {
		a.abLoop = abLoopState{}
		return
	}
	if a.abLoop.hasA && a.abLoop.hasB && !a.paused {
		if pos := s.at(); pos >= a.abLoop.b {
			a.seek(s, a.abLoop.a)
		}
	}
}

// drawABLoopPill displays a sleek Liquid Glass + OrbUI pill when A-B loop is set,
// complete with a live animated A→B loop progress track and rotating shimmer rim.
func (a *app) drawABLoopPill(c *ui.Context) {
	if !a.abLoop.hasA && !a.abLoop.hasB {
		return
	}
	s := a.shownVideo()
	if s == nil || s.v.ID != a.abLoop.slotID || !a.isShortVideo() {
		return
	}
	label := "A 点 " + formatResumeClock(a.abLoop.a) + " · 按 ] 设 B 点"
	loopFrac := float32(-1)
	if a.abLoop.hasB {
		label = fmt.Sprintf("A-B 循环 %s → %s", formatResumeClock(a.abLoop.a), formatResumeClock(a.abLoop.b))
		if span := a.abLoop.b - a.abLoop.a; span > 0 {
			loopFrac = clampF32(float32(s.at()-a.abLoop.a)/float32(span), 0, 1)
		}
	}
	ui.Box(c.Key("ab-loop-pill")).Absolute().Left(18).Bottom(148).ZIndex(23).Transition(pillTransition).Children(func() {
		pill := applyLiquidGlassChrome(ui.Column(c.Key("ab-loop-shell")).Padding(5, 8, 5, 11).Gap(4).Radius(15))
		attachRotatingConicBorder(pill, 15, a.abLoop.hasB, pal.accent)
		pill.Children(func() {
			ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
				drawAgentOrb(c, "ab-loop-orb", 13, pal.accent, true, a.abLoop.hasB && !a.paused)
				ui.Text(c, tl(label)).FontSize(11.5).FontWeight(600).TextColor(pal.text).SingleLine()
				if iconButton(c.Key("ab-loop-clear"), iconClose, 10, pal.muted, "关闭 A-B 循环").Clicked() {
					a.abLoop = abLoopState{}
				}
			})
			if loopFrac >= 0 {
				ui.Box(c.Key("ab-loop-track")).WidthPercent(100).Height(3).Radius(1.5).
					Background(onOff(pal.dark, ui.RGBA(255, 255, 255, 0.14), ui.RGBA(15, 23, 42, 0.12))).Clip().Children(func() {
					ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).WidthPercent(loopFrac * 100).Radius(1.5).
						Gradient(pal.accent.Mix(ui.Hex("#38bdf8"), 0.28), pal.accent, 90)
				})
			}
		})
	})
}

// drawViewingOSD renders a centered Apple Liquid Glass + OrbUI floating OSD
// capsule for viewing actions (Volume, Speed, Seek, Sleep Timer, A-B Loop).
func (a *app) drawViewingOSD(c *ui.Context) {
	if a.viewingOSD.title == "" {
		return
	}
	left := a.viewingOSD.until.Sub(a.clockNow())
	if left <= 0 {
		a.viewingOSD = viewingOSDState{}
		return
	}
	c.After(left)
	ui.Row(c.Key("viewing-osd-wrap")).Absolute().Top(64).Left(0).Right(0).Justify(ui.Center).ZIndex(135).
		HitTest(func(float32, float32, ui.Rect) bool { return false }).Children(func() {
		osd := applyLiquidGlassChrome(ui.Column(c.Key("viewing-osd-card")).Padding(10, 18).Gap(6).Radius(17).AlignItems(ui.Center)).
			Transition(osdTransition)
		attachRotatingConicBorder(osd, 17, true, pal.accent)
		osd.Children(func() {
			ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
				drawAgentOrb(c, "viewing-osd-orb", 14, pal.accent, true, false)
				ui.Text(c, tl(a.viewingOSD.title)).FontSize(13).FontWeight(700).TextColor(pal.strong).SingleLine()
			})
			if a.viewingOSD.barFrac >= 0 {
				targetFrac := clampF32(a.viewingOSD.barFrac, 0, 1)
				animFrac := clampF32(osd.AnimateTo("osd-bar-frac", targetFrac, springTactile), 0, 1)
				accent := pal.accent
				trackCol := onOff(pal.dark, ui.RGBA(255, 255, 255, 0.16), ui.RGBA(15, 23, 42, 0.14))
				ui.Box(c.Key("viewing-osd-bar")).Width(160).Height(6).Radius(3).Draw(func(p *ui.Painter, r ui.Rect) {
					p.Fill(r, trackCol, 3)
					fw := r.W * animFrac
					if fw > 1 {
						p.FillGradient(ui.Rect{X: r.X, Y: r.Y, W: fw, H: r.H}, ui.LinearGradient{
							From: ui.Hex("#a855f7"), To: accent, Angle: 90, Oklab: true,
						}, 3)
						cx := r.X + fw
						cy := r.Y + r.H/2
						p.Fill(ui.Rect{X: cx - 3.5, Y: cy - 3.5, W: 7, H: 7}, accent.Alpha(0.35), 3.5)
						p.Fill(ui.Rect{X: cx - 1.8, Y: cy - 1.8, W: 3.6, H: 3.6}, ui.RGB(255, 255, 255), 1.8)
					}
				})
			}
			if a.viewingOSD.sub != "" {
				ui.Text(c, tl(a.viewingOSD.sub)).FontSize(11).TextColor(pal.muted).SingleLine()
			}
		})
	})
}
