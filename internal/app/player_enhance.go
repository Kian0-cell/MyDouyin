package app

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	uivideo "github.com/egoist/mygo/ui/video"
)

// 播放器高阶增强模块：
// - 按作者记住倍速（科普/解说博主自动 1.5x，音乐/电影自动 1.0x，可自由开关）
// - 逐帧微调（, 上一帧 / . 下一帧，自适应当前片源帧率）
// - 一键无损高清截图（Shift+S 或工具栏相机图标，异步保存至下载目录）
// - GPU 画面色彩与深夜护眼预设（标准 / 鲜艳通透 / 电影质感 / 深夜护眼，与超分同管线零开销）
// - 字幕时间同步微调（±0.1s 步进，实时生效）

var iconCameraShot = strokeIcon(`<path d="M14.5 4h-5L7 7H4a2 2 0 0 0-2 2v9a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2V9a2 2 0 0 0-2-2h-3l-2.5-3z"/><circle cx="12" cy="13" r="3"/>`)

const (
	colorPresetStandard = "standard"
	colorPresetVivid    = "vivid"
	colorPresetCinema   = "cinema"
	colorPresetEyeCare  = "eyecare"
)

func normalizeVideoColorPreset(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case colorPresetVivid:
		return colorPresetVivid
	case colorPresetCinema:
		return colorPresetCinema
	case colorPresetEyeCare:
		return colorPresetEyeCare
	default:
		return colorPresetStandard
	}
}

func videoColorPresetLabel(v string) string {
	switch normalizeVideoColorPreset(v) {
	case colorPresetVivid:
		return "鲜艳通透"
	case colorPresetCinema:
		return "电影质感"
	case colorPresetEyeCare:
		return "深夜护眼"
	default:
		return "标准原色"
	}
}

func (a *app) applyVideoColorPreset() {
	p := normalizeVideoColorPreset(a.videoColorPreset)
	a.videoColorPreset = p
	switch p {
	case colorPresetVivid:
		uivideo.SetVideoColorPreset(uivideo.VideoColorVivid)
	case colorPresetCinema:
		uivideo.SetVideoColorPreset(uivideo.VideoColorCinema)
	case colorPresetEyeCare:
		uivideo.SetVideoColorPreset(uivideo.VideoColorEyeCare)
	default:
		uivideo.SetVideoColorPreset(uivideo.VideoColorStandard)
	}
	a.syncXoRustPlayer()
}

func (a *app) cycleVideoColorPreset() {
	order := []string{colorPresetStandard, colorPresetVivid, colorPresetCinema, colorPresetEyeCare}
	cur := normalizeVideoColorPreset(a.videoColorPreset)
	next := order[0]
	for i, id := range order {
		if id == cur {
			next = order[(i+1)%len(order)]
			break
		}
	}
	a.videoColorPreset = next
	a.applyVideoColorPreset()
	a.saveSettings()
	a.triggerViewingOSD("画面色彩模式："+videoColorPresetLabel(next), "GPU 实时渲染，与硬件超分零开销协同", 2000*time.Millisecond)
}

func authorMemoryKey(m appMode, authorID, authorName string) string {
	id := strings.TrimSpace(authorID)
	if id == "" || id == "0" {
		id = strings.TrimSpace(authorName)
	}
	if id == "" {
		return ""
	}
	return fmt.Sprintf("%d:%s", m, id)
}

func cloneAuthorSpeeds(m map[string]float64) map[string]float64 {
	if len(m) == 0 {
		return nil
	}
	return maps.Clone(m)
}

func (a *app) activeAuthorInfo() (appMode, string, string) {
	switch {
	case a.isShortVideo():
		if s := a.shownVideo(); s != nil {
			return a.mode, s.v.AuthorID, s.v.Author
		}
	case a.biliPlaying() && a.bili != nil && a.bili.player != nil:
		bp := a.bili.player
		return modeBili, fmt.Sprintf("%d", bp.video.Owner.MID), bp.video.Owner.Name
	case a.ytPlaying() && a.yt != nil && a.yt.player != nil:
		yp := a.yt.player
		return modeYouTube, yp.video.ChannelID, yp.video.Author
	}
	return a.mode, "", ""
}

// rememberAuthorSpeed records the user's preferred speed for the currently playing author.
func (a *app) rememberAuthorSpeed(speed float64) {
	if !a.authorSpeedOn || speed <= 0 {
		return
	}
	m, aid, name := a.activeAuthorInfo()
	key := authorMemoryKey(m, aid, name)
	if key == "" {
		return
	}
	if a.authorSpeeds == nil {
		a.authorSpeeds = map[string]float64{}
	}
	if len(a.authorSpeeds) >= 200 {
		for k := range a.authorSpeeds {
			if k != key {
				delete(a.authorSpeeds, k)
				break
			}
		}
	}
	a.authorSpeeds[key] = speed
}

// syncAuthorSpeed restores the remembered speed when switching onto a new video
// by an author with a saved speed preference.
func (a *app) syncAuthorSpeed(videoID string) {
	if !a.authorSpeedOn || videoID == "" || a.lastAuthorSpeedVid == videoID {
		return
	}
	a.lastAuthorSpeedVid = videoID
	m, aid, name := a.activeAuthorInfo()
	key := authorMemoryKey(m, aid, name)
	if key == "" {
		return
	}
	sp, ok := a.authorSpeeds[key]
	if !ok || sp <= 0 || sp == a.speedOf(m) {
		return
	}
	a.setSpeedNoAuthorSave(m, sp)
	if name != "" {
		a.triggerViewingOSD(fmt.Sprintf("已恢复 @%s 专属倍速 %.2gx", name, sp), "可在「设置 → 播放」关闭按作者记住倍速", 2000*time.Millisecond)
	}
}

func (a *app) setSpeedNoAuthorSave(m appMode, sp float64) {
	prev := a.authorSpeedOn
	a.authorSpeedOn = false
	a.setSpeed(m, sp)
	a.authorSpeedOn = prev
}

// stepVideoFrame moves playback forward (+1) or backward (-1) by one frame duration
// (auto-pausing first so the user can inspect frames precisely).
func (a *app) stepVideoFrame(dir int) {
	fps := uivideo.ActiveVideoFPS()
	if fps < 15 || fps > 240 {
		fps = 30
	}
	delta := time.Duration(float64(time.Second) / fps)
	if dir < 0 {
		delta = -delta
	}
	arrow := "+1 帧"
	if dir < 0 {
		arrow = "-1 帧"
	}

	switch {
	case a.isShortVideo():
		s := a.shownVideo()
		if s == nil || s.v.Live != nil || s.v.IsAlbum() {
			return
		}
		if !a.paused {
			a.toggle()
		}
		dur := slotDuration(s)
		target := max(0, min(max(0, dur-50*time.Millisecond), s.at()+delta))
		a.seek(s, target)
		a.triggerViewingOSD(fmt.Sprintf("逐帧微调 %s · %s", arrow, formatFrameClock(target)), "按 , 上一帧 · 按 . 下一帧", 1500*time.Millisecond)
	case a.biliPlaying() && a.bili != nil && a.bili.player != nil:
		bp := a.bili.player
		if !bp.paused {
			a.biliTogglePlayFor(bp)
		}
		dur := bp.duration()
		target := max(0, min(max(0, dur-50*time.Millisecond), bp.currentPos()+delta))
		a.biliSeek(bp, target)
		a.triggerViewingOSD(fmt.Sprintf("逐帧微调 %s · %s", arrow, formatFrameClock(target)), "按 , 上一帧 · 按 . 下一帧", 1500*time.Millisecond)
	case a.ytPlaying() && a.yt != nil && a.yt.player != nil && !a.yt.player.isLive():
		yp := a.yt.player
		if !yp.paused {
			a.ytTogglePlay()
		}
		dur := yp.duration()
		target := max(0, min(max(0, dur-50*time.Millisecond), yp.at()+delta))
		yp.jump(target)
		a.triggerViewingOSD(fmt.Sprintf("逐帧微调 %s · %s", arrow, formatFrameClock(target)), "按 , 上一帧 · 按 . 下一帧", 1500*time.Millisecond)
	}
}

func formatFrameClock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	ms := (d % time.Second) / (10 * time.Millisecond)
	return fmt.Sprintf("%s.%02d", formatResumeClock(d), ms)
}

// takeVideoScreenshot saves a lossless PNG capture of the current frame to the
// user's download directory without blocking the UI thread.
func (a *app) takeVideoScreenshot() {
	if a.win == nil || a.screenshotBusy {
		return
	}
	a.screenshotBusy = true
	w := a.win
	dir, err := downloadsDir()
	if err != nil || strings.TrimSpace(dir) == "" {
		if home, hErr := os.UserHomeDir(); hErr == nil {
			dir = filepath.Join(home, "Downloads")
		} else {
			dir = os.TempDir()
		}
	}
	go func() {
		data, err := a.capture(w)
		var savedName string
		if err == nil && len(data) > 0 {
			if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
				err = mkErr
			} else {
				savedName = "XoDouyin_" + time.Now().Format("20060102_150405") + ".png"
				err = os.WriteFile(filepath.Join(dir, savedName), data, 0o644)
			}
		}
		a.post(func() {
			a.screenshotBusy = false
			if err != nil {
				a.triggerViewingOSD("截图失败", err.Error(), 2400*time.Millisecond)
				return
			}
			a.triggerViewingOSD("已保存高清截图", savedName+"（位于下载目录）", 2600*time.Millisecond)
		})
	}()
}

// playerEnhanceKeys wires global playback-stage shortcuts:
// - Shift+K: Quick-skip active ad / jump to next chapter / +30s
// - , / . : Frame-by-frame backward / forward
// - Shift+S: Lossless screenshot
func (a *app) playerEnhanceKeys(c *ui.Context, blocked bool) {
	if blocked {
		return
	}
	inPlayer := a.isShortVideo() || a.biliPlaying() || a.ytPlaying()
	if !inPlayer {
		return
	}
	c.OnShortcut(ui.Shift, ui.KeyK, func() {
		if c.ShortcutRepeated() {
			return
		}
		if a.isShortVideo() {
			a.quickSkipAd(a.shownVideo())
		}
	})
	c.OnShortcut(0, ui.KeyComma, func() {
		a.stepVideoFrame(-1)
	})
	c.OnShortcut(0, ui.KeyPeriod, func() {
		a.stepVideoFrame(1)
	})
	c.OnShortcut(ui.Shift, ui.KeyS, func() {
		if c.ShortcutRepeated() {
			return
		}
		a.takeVideoScreenshot()
	})
}

func (a *app) subtitleOffsetDuration() time.Duration {
	return time.Duration(a.subtitleOffsetMs) * time.Millisecond
}

// subtitleOffsetRow adds ±0.1s subtitle timing fine-tuning inside the subtitle popover.
func (a *app) subtitleOffsetRow(c *ui.Context, key string) {
	ui.Box(c).FillWidth().Height(1).Margin(3, 0, 3, 0).Background(ui.RGBA(255, 255, 255, 0.12))
	ui.Row(c.Key(key)).Gap(4).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Text(c, tl("同步")).FontSize(11.5).TextColor(vid.muted).SingleLine()
		btn := func(id, txt string, fn func()) {
			b := ui.ButtonBase(c.Key(key+":"+id)).Height(24).PaddingX(7).Radius(6).Center().FocusRing(false).Label(tl("字幕同步 " + txt))
			if b.Hovered() {
				b.Background(vid.press)
			}
			b.Children(func() {
				ui.Text(c, tl(txt)).FontSize(11.5).FontWeight(600).TextColor(vid.text).SingleLine()
			})
			if b.Clicked() {
				fn()
			}
		}
		btn("sub", "-0.1s", func() {
			a.subtitleOffsetMs = max(-10000, a.subtitleOffsetMs-100)
			a.saveSettings()
		})
		cur := fmt.Sprintf("%+.1fs", float64(a.subtitleOffsetMs)/1000.0)
		if a.subtitleOffsetMs == 0 {
			cur = "0.0s"
		}
		valBtn := ui.ButtonBase(c.Key(key+":val")).Height(24).PaddingX(7).Radius(6).Center().FocusRing(false).
			Tooltip(tl("点击重置字幕时间偏移")).Label(tl("当前字幕偏移 " + cur))
		if a.subtitleOffsetMs != 0 {
			valBtn.Background(vid.accent.Alpha(0.22))
		}
		valBtn.Children(func() {
			ui.Text(c, tl(cur)).FontSize(11.5).FontWeight(700).FontFeatures("tnum").
				TextColor(onOff(a.subtitleOffsetMs != 0, vid.accent, vid.text)).SingleLine()
		})
		if valBtn.Clicked() && a.subtitleOffsetMs != 0 {
			a.subtitleOffsetMs = 0
			a.saveSettings()
		}
		btn("add", "+0.1s", func() {
			a.subtitleOffsetMs = min(10000, a.subtitleOffsetMs+100)
			a.saveSettings()
		})
	})
}

// playerEnhanceSettingsSection exposes all new player enhancements in Settings -> 播放
// so users can freely enable/disable and customize every option.
func (a *app) playerEnhanceSettingsSection(c *ui.Context, group func(string, func()), row func(string, string, func()), seg func(string, string, string, []string, func(string))) {
	group("播放器高阶观影增强", func() {
		if runtime.GOOS == "windows" {
			colorLabels := []string{"标准原色", "鲜艳通透", "电影质感", "深夜护眼"}
			row("画面色彩与护眼预设", "GPU 渲染管线零额外开销色彩调校，支持深夜暖色滤蓝光护眼；即使关闭超分也可独立生效", func() {
				seg("player-color-preset", "画面色彩预设", videoColorPresetLabel(a.videoColorPreset), colorLabels, func(v string) {
					switch v {
					case "鲜艳通透":
						a.videoColorPreset = colorPresetVivid
					case "电影质感":
						a.videoColorPreset = colorPresetCinema
					case "深夜护眼":
						a.videoColorPreset = colorPresetEyeCare
					default:
						a.videoColorPreset = colorPresetStandard
					}
					a.applyVideoColorPreset()
					a.saveSettings()
				})
			})
		}
		row("按作者记住播放倍速", "为常看的知识/解说博主自动记住专属倍速（如 1.5x），切回同一作者时自动恢复；音乐/影视博主保持原速", func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if ui.Switch(c.Key("author-speed-on"), &a.authorSpeedOn).Label(tl("按作者记住倍速")).Changed() {
					a.saveSettings()
				}
				if len(a.authorSpeeds) > 0 {
					if ui.Button(c.Key("author-speed-clear"), tl(fmt.Sprintf("清空记忆 (%d)", len(a.authorSpeeds)))).Clicked() {
						a.authorSpeeds = nil
						a.saveSettings()
						a.toast = "已清空按作者记住的倍速记录"
					}
				}
			})
		})
		row("逐帧微调与高清截图快捷键", "暂停或播放时按「,」上一帧、「.」下一帧精准定位；按「Shift+S」或点工具栏相机图标一键无损截图保存至下载目录；按「Shift+K」一键快跳恰饭", func() {
			ui.Text(c, tl(", / . 逐帧 · Shift+S 截图 · Shift+K 快跳")).FontSize(12).TextColor(pal.muted).SingleLine()
		})
	})
}
