package app

import (
	"fmt"
	"math"
	"math/rand/v2"
	"sort"
	"strings"
	"time"

	"douyin/internal/dy"
	"douyin/internal/hub"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

var orbitReadClipboard = mygo.Clipboard.ReadText

// detectOrbitClipboardLink inspects text for a supported video share URL
// (Douyin, Bilibili, YouTube, TikTok, Hongguo) and returns (platformLabel, url).
func detectOrbitClipboardLink(raw string) (platform, link string) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 1024 {
		return "", ""
	}
	idx := strings.Index(s, "https://")
	if idx < 0 {
		idx = strings.Index(s, "http://")
	}
	if idx < 0 {
		return "", ""
	}
	rest := s[idx:]
	end := strings.IndexAny(rest, " \t\r\n\"'<>，。！？）】》")
	if end > 0 {
		rest = rest[:end]
	}
	low := strings.ToLower(rest)
	switch {
	case strings.Contains(low, "v.douyin.com/") || strings.Contains(low, "douyin.com/video/") || strings.Contains(low, "douyin.com/note/") || strings.Contains(low, "iesdouyin.com/"):
		return "抖音", rest
	case strings.Contains(low, "b23.tv/") || strings.Contains(low, "bilibili.com/video/"):
		return "B 站", rest
	case strings.Contains(low, "youtu.be/") || strings.Contains(low, "youtube.com/watch") || strings.Contains(low, "youtube.com/shorts/"):
		return "YouTube", rest
	case strings.Contains(low, "tiktok.com/"):
		return "TikTok", rest
	default:
		return "", ""
	}
}

// orbitClipboardPill checks the clipboard at most every 1.2s while on Gravity
// Field and surfaces a Liquid Glass one-click playback pill when a supported
// video share link is detected.
func (a *app) orbitClipboardPill(c *ui.Context, hw float32) {
	now := a.clockNow()
	if now.Sub(a.orbit.clipCheckedAt) >= 1200*time.Millisecond {
		a.orbit.clipCheckedAt = now
		if orbitReadClipboard != nil {
			plat, link := detectOrbitClipboardLink(orbitReadClipboard())
			if link != "" && link != a.orbit.clipDismissed {
				a.orbit.clipPlatform, a.orbit.clipLink = plat, link
			} else if link == "" {
				a.orbit.clipPlatform, a.orbit.clipLink = "", ""
			}
		}
	}
	if a.orbit.clipLink == "" || a.orbit.clipLink == a.orbit.clipDismissed {
		return
	}
	link := a.orbit.clipLink
	plat := a.orbit.clipPlatform
	applyLiquidGlassChrome(ui.Row(c.Key("orbit-clip-pill")).Margin(10, 0, 0, 0).MaxWidth(min(hw, 440)).
		Height(32).Padding(0, 6, 0, 11).Gap(7).Radius(16).AlignItems(ui.Center)).Transition(pillTransition).Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(pal.accent).Shrink(0)
		openBtn := ui.ButtonBase(c.Key("orbit-clip-open")).Height(28).Row().AlignItems(ui.Center).Gap(6).
			Grow(1).Shrink(1).MinWidth(0).FocusRing(false).Label(tl("打开剪贴板视频链接"))
		openBtn.Children(func() {
			ui.Text(c, tl("检测到 "+plat+" 链接")).FontSize(11).FontWeight(700).TextColor(pal.accent).SingleLine().Shrink(0)
			ui.Text(c, tl("· 一键直达播放")).FontSize(11.5).FontWeight(500).TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0)
		})
		if openBtn.Clicked() {
			a.orbit.clipDismissed = link
			a.orbit.clipLink = ""
			a.query = link
			a.search(link)
		}
		if iconButton(c.Key("orbit-clip-close"), iconClose, 10, pal.muted, "忽略此链接").Clicked() {
			a.orbit.clipDismissed = link
			a.orbit.clipLink = ""
		}
	})
}

// orbitDepthWeights assigns each of the 8 orbital cards a 3D parallax depth
// factor (near / mid / far) so pointer movement produces subtle VisionOS-style
// depth separation while keeping the center search hub anchored.
var orbitDepthWeights = [orbitRing]float32{
	1.05, 0.65, 0.85, 1.15, 0.78, 1.00, 0.90, 0.70,
}

// orbitTasteReason returns a concise personalized reason badge for v based on
// the user's on-device taste profile (taste-profile.json), or "" if neutral.
func (a *app) orbitTasteReason(v dy.Video) string {
	if a.incognito {
		return ""
	}
	at := a.currentTaste()
	if at == nil || at.TotalEvents == 0 {
		return ""
	}
	now := a.clockNow()
	if w, ok := at.Authors[tasteAuthorKey(v)]; ok && decayScore(w, now) >= 1.4 {
		return "常看作者"
	}
	for _, tag := range dy.ExtractHashtags(v.Desc) {
		if w, ok := at.Tags[tag]; ok && decayScore(w, now) >= 1.2 {
			return "偏好题材"
		}
	}
	return ""
}

// orbitForYouSlots builds a personalized, taste-ranked slice of slots from the
// available orbitPicks + recommend feed pools, filtering out dismissed/muted items.
func (a *app) orbitForYouSlots() []*slot {
	seen := make(map[string]bool, 64)
	var pool []*slot
	appendFrom := func(p *page) {
		if p == nil {
			return
		}
		for _, s := range p.list {
			if s == nil || s.v.ID == "" || seen[s.v.ID] || a.orbit.dismissed[s.v.ID] {
				continue
			}
			seen[s.v.ID] = true
			pool = append(pool, s)
		}
	}
	appendFrom(a.orbitPicks)
	appendFrom(a.feed)
	appendFrom(a.picks)
	if len(pool) <= 1 || a.incognito {
		return pool
	}
	now := a.clockNow()
	at := a.currentTaste()
	if at == nil || (at.TotalEvents == 0 && len(at.MutedUntil) == 0) {
		return pool
	}
	type scored struct {
		s     *slot
		score float64
	}
	out := make([]scored, 0, len(pool))
	for i, s := range pool {
		akey := tasteAuthorKey(s.v)
		if until, ok := at.MutedUntil[akey]; ok && now.Before(until) {
			continue
		}
		sc := float64(len(pool)-i) * 0.08
		if w, ok := at.Authors[akey]; ok {
			sc += math.Max(-4.0, math.Min(5.0, decayScore(w, now)*0.85))
		}
		for _, tag := range dy.ExtractHashtags(s.v.Desc) {
			if w, ok := at.Tags[tag]; ok {
				sc += math.Max(-2.0, math.Min(3.0, decayScore(w, now)*0.55))
			}
		}
		if a.hub != nil && !a.hub.Paused() {
			if rec, ok := a.hub.Get(a.shortVideoSource(), s.v.ID); ok && rec.Finished() {
				sc -= 3.5 // demote already-finished videos in For You
			}
		}
		out = append(out, scored{s: s, score: sc})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].score > out[j].score })
	res := make([]*slot, len(out))
	for i := range out {
		res[i] = out[i].s
	}
	return res
}

// orbitLocalHistorySlots synthesizes orbital cards from local cross-platform
// Douyin watch history when the user is not signed in to Douyin.
func (a *app) orbitLocalHistorySlots() []*slot {
	if a.hub == nil || a.hub.Paused() {
		return nil
	}
	recent := a.hub.Recent(48)
	var out []*slot
	for _, it := range recent {
		if it.Source != hub.Douyin || it.ID == "" || a.orbit.dismissed[it.ID] {
			continue
		}
		out = append(out, &slot{v: dy.Video{
			ID:        it.ID,
			Desc:      it.Title,
			Author:    it.Author,
			AuthorUID: it.UID,
			Cover:     it.Cover,
			Duration:  it.Duration,
		}})
	}
	return out
}

// orbitVisibleSlots returns the filtered slot list and source page for the
// active Gravity Field orbital source, honoring dismissed cards & "只看未看过".
func (a *app) orbitVisibleSlots() (src *page, slots []*slot) {
	switch a.orbit.source {
	case orbitForYou:
		src = a.orbitPicks
		if src == nil {
			src = a.feed
		}
		slots = a.orbitForYouSlots()
	case orbitFeed:
		src = a.feed
		if src != nil {
			slots = src.list
		}
	case orbitHistory:
		src = a.orbitSourcePage(orbitHistory)
		if src != nil && len(src.list) > 0 {
			slots = src.list
		} else {
			slots = a.orbitLocalHistorySlots()
		}
	default:
		src = a.orbitSourcePage(a.orbit.source)
		if src != nil {
			slots = src.list
		}
	}
	if len(slots) == 0 {
		return src, nil
	}
	filtered := make([]*slot, 0, len(slots))
	for _, s := range slots {
		if s == nil || s.v.ID == "" {
			continue
		}
		if a.orbit.dismissed[s.v.ID] {
			continue
		}
		if a.orbit.unwatchedOnly && a.hub != nil && !a.hub.Paused() {
			if rec, ok := a.hub.Get(a.shortVideoSource(), s.v.ID); ok && rec.Finished() {
				continue
			}
		}
		filtered = append(filtered, s)
	}
	return src, filtered
}

func (a *app) dismissOrbitCard(v dy.Video) {
	if v.ID == "" {
		return
	}
	if a.orbit.dismissed == nil {
		a.orbit.dismissed = make(map[string]bool)
	}
	a.orbit.dismissed[v.ID] = true
	a.recordTasteSignal(v, signalNotInterested)
	a.toast = "已标记不感兴趣，将减少此类推荐"
}

func orbitTimeGreeting(now time.Time) string {
	h := now.Hour()
	switch {
	case h < 6:
		return "夜深了"
	case h < 11:
		return "早上好"
	case h < 14:
		return "中午好"
	case h < 18:
		return "下午好"
	default:
		return "晚上好"
	}
}

// orbitGreetingStrip renders a quiet Liquid Glass OrbUI status dock above the
// centered search hub with quantum AI orb, time greeting, today's watch stats +
// watch streak (click -> Watch History), active EQ / Sleep Timer badges, and a
// tactile "随缘看" lucky discovery pill.
func (a *app) orbitGreetingStrip(c *ui.Context) {
	now := a.clockNow()
	greet := orbitTimeGreeting(now)
	var todayCount, streak int
	var todayDur time.Duration
	if a.hub != nil && !a.hub.Paused() {
		recent := a.hub.Recent(240)
		st := computeHubWatchStats(recent, "", now)
		todayCount = st.TodayCount
		todayDur = st.TotalWatchedDur
		streak = computeHubWatchStreak(recent, "", now)
	}
	ui.Row(c.Key("orbit-greeting-strip")).Margin(0, 0, 12, 0).Gap(7).AlignItems(ui.Center).Children(func() {
		brief := greet
		if todayCount > 0 {
			brief += fmt.Sprintf(" · 今日已看 %d 条", todayCount)
			if streak >= 2 {
				brief += fmt.Sprintf(" · 连看 %d 天", streak)
			} else if todayDur >= time.Minute {
				brief += " · " + formatTotalWatchDur(todayDur)
			}
		} else {
			brief += " · 探索今天的精彩"
		}
		gb := attachTactileSpring(applyLiquidGlassChrome(ui.ButtonBase(c.Key("orbit-greet-btn")).Height(26).PaddingX(11).Radius(13).
			Row().Center().Gap(6).FocusRing(false)).Label(tl("打开观看记录")), 1.03, 0.96, 1)
		gb.Children(func() {
			drawAgentOrb(c, "orbit-greet-orb", 16, pal.accent, true, true)
			ui.Text(c, tl(brief)).FontSize(11.5).FontWeight(500).
				TextColor(onOff(gb.Hovered(), pal.strong, pal.muted)).SingleLine()
		})
		if gb.Clicked() {
			a.openHubHistory()
		}

		// Lucky Discovery pill ("随缘看"): picks a random unseen card from the active ring.
		if !a.orbit.hidden {
			if src, slots := a.orbitVisibleSlots(); len(slots) > 0 {
				lb := attachTactileSpring(applyLiquidGlassChrome(ui.ButtonBase(c.Key("orbit-lucky-pill")).Height(26).PaddingX(10).Radius(13).
					Row().Center().Gap(5).FocusRing(false)).Label(tl("随缘盲盒播放")).Tooltip(tl("随机挑一条当前引力场视频立即播放")), 1.04, 0.95, 1)
				lb.Children(func() {
					ui.Icon(c, iconShuffle).Size(11, 11).TextColor(onOff(lb.Hovered(), pal.accent, pal.muted))
					ui.Text(c, tl("随缘看")).FontSize(11).FontWeight(600).
						TextColor(onOff(lb.Hovered(), pal.accent, pal.text)).SingleLine()
				})
				if lb.Clicked() {
					pick := rand.IntN(len(slots))
					chosen := slots[pick]
					if src != nil {
						if realIdx := findSlotIndex(src.list, chosen.v.ID); realIdx >= 0 {
							a.playFromOrbit(src, realIdx)
							return
						}
					}
					a.open(&page{title: a.orbitSpec(a.orbit.source).label, list: slots, idx: pick})
				}
			}
		}

		if a.eq.Enabled {
			eb := attachTactileSpring(applyLiquidGlassChrome(ui.ButtonBase(c.Key("orbit-eq-pill")).Height(26).PaddingX(10).Radius(13).
				Row().Center().Gap(5).FocusRing(false)).Label(tl("打开音频均衡器")), 1.03, 0.96, 1)
			eb.Children(func() {
				ui.Icon(c, iconEQ).Size(11, 11).TextColor(pal.accent)
				ui.Text(c, tl("EQ · "+a.eqPresetName())).FontSize(11).FontWeight(600).TextColor(pal.accent).SingleLine()
			})
			if eb.Clicked() {
				a.eqOpen = true
			}
		}

		if lbl := a.sleepTimerShortLabel(); lbl != "" {
			sb := attachTactileSpring(applyLiquidGlassChrome(ui.ButtonBase(c.Key("orbit-sleep-pill")).Height(26).PaddingX(10).Radius(13).
				Row().Center().Gap(5).FocusRing(false)).Label(tl("睡眠定时："+lbl)), 1.03, 0.96, 1)
			sb.Children(func() {
				drawStatusOrb(c, "orbit-sleep-orb", 10, ui.Hex("#a78bfa"), true)
				ui.Text(c, tl("定时 "+lbl)).FontSize(11).FontWeight(600).TextColor(ui.Hex("#a78bfa")).SingleLine()
			})
			if sb.Clicked() {
				a.sleepTimer.menuOpen = !a.sleepTimer.menuOpen
			}
		}
	})
}

// orbitHoverInspectorPill renders a sleek Awesmos/BoardUI live telemetry capsule
// right beneath the source tabs whenever the user hovers an orbital card,
// revealing full author, likes, duration, taste reason, and numeric shortcut.
func (a *app) orbitHoverInspectorPill(c *ui.Context, hw float32) bool {
	idx := a.orbit.hoveredIdx
	if idx < 0 || a.orbit.hidden {
		return false
	}
	_, slots := a.orbitVisibleSlots()
	if len(slots) == 0 {
		return false
	}
	slotIdx := (a.orbit.offset + idx) % len(slots)
	v := slots[slotIdx].v
	if v.ID == "" {
		return false
	}
	meta := fmt.Sprintf("#%d", idx+1)
	if v.Author != "" {
		meta += " · @" + v.Author
	}
	if v.Likes > 0 {
		meta += " · " + count(v.Likes) + "赞"
	}
	if v.Duration > 0 {
		meta += " · " + lengthLabel(v)
	}
	if reason := a.orbitTasteReason(v); reason != "" {
		meta += " · " + reason
	}
	title := strings.TrimSpace(v.Desc)
	pill := applyLiquidGlassChrome(ui.Row(c.Key("orbit-hover-inspector")).Margin(10, 0, 0, 0).
		MaxWidth(min(hw, 460)).Height(32).Padding(0, 12, 0, 10).Gap(7).Radius(16).
		AlignItems(ui.Center)).Transition(pillTransition)
	pill.Children(func() {
		drawAgentOrb(c, "orbit-insp-orb", 12, pal.accent, true, false)
		ui.Text(c, tl(meta)).FontSize(11).FontWeight(700).TextColor(pal.accent).SingleLine().Shrink(0)
		if title != "" {
			ui.Text(c, tl("· "+title)).FontSize(11.5).FontWeight(500).TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0)
		}
	})
	return true
}

// orbitKeys registers fast keyboard shortcuts active on the Gravity Field home:
// 1-8 play card, R cycle batch, Tab cycle source, H toggle pure-search mode.
func (a *app) orbitKeys(c *ui.Context, blocked bool) {
	if blocked || a.mode != modeDouyin || !a.isHome(a.cur()) {
		return
	}
	c.OnShortcut(0, ui.KeyR, func() {
		if !c.ShortcutRepeated() && !a.orbit.hidden && !a.orbit.pendingAdvance {
			a.cycleOrbit()
		}
	})
	c.OnShortcut(0, ui.KeyH, func() {
		if !c.ShortcutRepeated() {
			a.orbit.hidden = !a.orbit.hidden
		}
	})
	c.OnShortcut(0, ui.KeyTab, func() {
		if !c.ShortcutRepeated() {
			next := (int(a.orbit.source) + 1) % len(orbitSources)
			a.setOrbitSource(orbitSources[next].id)
		}
	})
	numKeys := [orbitRing]ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8}
	for idx, k := range numKeys {
		cardIdx := idx
		c.OnShortcut(0, k, func() {
			if c.ShortcutRepeated() || a.orbit.hidden {
				return
			}
			src, slots := a.orbitVisibleSlots()
			if len(slots) == 0 {
				return
			}
			pos := (a.orbit.offset + cardIdx) % len(slots)
			chosen := slots[pos]
			if src != nil {
				if realIdx := findSlotIndex(src.list, chosen.v.ID); realIdx >= 0 {
					a.playFromOrbit(src, realIdx)
					return
				}
			}
			a.open(&page{title: a.orbitSpec(a.orbit.source).label, list: slots, idx: pos})
		})
	}
}

func findSlotIndex(list []*slot, id string) int {
	for i, s := range list {
		if s != nil && s.v.ID == id {
			return i
		}
	}
	return -1
}

// orbitUpdateParallax computes normalized pointer coordinates [-1, 1] for
// smooth 3-layer card parallax on the Gravity Field canvas.
func (a *app) orbitUpdateParallax(canvas ui.Element, w, h float32) (nx, ny float32) {
	if w <= 0 || h <= 0 {
		return 0, 0
	}
	px, py, over := canvas.PointerPosition()
	var tx, ty float32
	if over {
		tx = clampF32((px/w-0.5)*2, -1, 1)
		ty = clampF32((py/h-0.5)*2, -1, 1)
	}
	nx = canvas.AnimateTo("orb-px", tx, springCard)
	ny = canvas.AnimateTo("orb-py", ty, springCard)
	return nx, ny
}

func clampF32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// orbitCardQuickActions renders the 3-button Liquid Glass hover pill on an
// orbital card: Watch Later, Not Interested, and Open Author Profile.
// Returns true if any quick action was clicked (so card click is suppressed).
func (a *app) orbitCardQuickActions(c *ui.Context, src *page, v dy.Video, hovered bool) bool {
	if !hovered || v.ID == "" {
		return false
	}
	consumed := false
	applyLiquidGlassChrome(ui.Row(c.Key("qa:"+v.ID)).Absolute().Top(10).Right(48).Height(28).Padding(0, 4).Gap(2).Radius(14).
		AlignItems(ui.Center).ZIndex(5)).Transition(pillTransition).Children(func() {
		laterBtn := ui.ButtonBase(c.Key("qa-later:"+v.ID)).Size(24, 24).Radius(12).Center().FocusRing(false).
			Label(tl("稍后再看")).Tooltip(tl("加入稍后再看"))
		if laterBtn.Hovered() {
			laterBtn.Background(ui.RGBA(255, 255, 255, 0.16))
		}
		laterBtn.Children(func() {
			ui.Icon(c, iconLater).Size(12, 12).TextColor(white)
		})
		if laterBtn.Clicked() {
			a.toggleLater(v)
			consumed = true
		}

		if v.Author != "" && v.AuthorUID != "" {
			auBtn := ui.ButtonBase(c.Key("qa-author:"+v.ID)).Size(24, 24).Radius(12).Center().FocusRing(false).
				Label(tl("作者主页")).Tooltip(tl("进入 @" + v.Author + " 主页"))
			if auBtn.Hovered() {
				auBtn.Background(ui.RGBA(255, 255, 255, 0.16))
			}
			auBtn.Children(func() {
				ui.Icon(c, iconUser).Size(12, 12).TextColor(white)
			})
			if auBtn.Clicked() {
				a.openAuthor(src, v.Author, v.AuthorUID)
				consumed = true
			}
		}

		disBtn := ui.ButtonBase(c.Key("qa-dismiss:"+v.ID)).Size(24, 24).Radius(12).Center().FocusRing(false).
			Label(tl("不感兴趣")).Tooltip(tl("不感兴趣（减少此类推荐）"))
		if disBtn.Hovered() {
			disBtn.Background(ui.RGBA(255, 80, 95, 0.28))
		}
		disBtn.Children(func() {
			ui.Icon(c, iconClose).Size(11, 11).TextColor(ui.RGBA(255, 255, 255, 0.90))
		})
		if disBtn.Clicked() {
			a.dismissOrbitCard(v)
			consumed = true
		}
	})
	return consumed
}

// formatWatchRemaining formats remaining time (e.g. "剩 4:12") for Watch History cards.
func formatWatchRemaining(pos, dur time.Duration) string {
	if dur <= 0 || pos <= 0 {
		return ""
	}
	if pos >= dur-3*time.Second || float64(pos)/float64(dur) >= 0.96 {
		return "已看完"
	}
	rem := dur - pos
	pct := int(math.Round(float64(pos) / float64(dur) * 100))
	return fmt.Sprintf("%d%% · 剩 %s", pct, formatResumeClock(rem))
}

// hubFilterLabel returns the localized label for the Watch History status filter.
func hubStatusMatch(it hub.Item, status string) bool {
	switch status {
	case "unfinished":
		return it.Unfinished()
	case "finished":
		return it.Source != hub.Fanqie && it.Finished()
	default:
		return true
	}
}
