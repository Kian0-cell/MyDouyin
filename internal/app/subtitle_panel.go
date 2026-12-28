package app

import (
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/aisub"
	"douyin/internal/ocr"
)

// subPanelTab is 字幕 among a long-video player's drawer tabs (#920).
const subPanelTab = 9

// subPanel is 字幕 beside the video (#920), and the switches in 设置 that it,
// downloads and AI subtitles go by (#921). All three start off.
type subPanel struct {
	sidebar  bool // 启用侧栏字幕列表
	dlSubs   bool // 下载视频时同步下载可用字幕
	aiCache  bool // AI 字幕识别完成后自动缓存为本地 .srt
	unfollow bool // 自动跟随 off: the list stays where it was scrolled
	lang     subLang
	query    string
	box      ui.Handle
	list     ui.ListState
	shown    int    // the cue the list last scrolled to
	kept     string // aiSubStamp of the AI subtitles last cached
}

// subSource is the title, subtitles, playhead, and source label of the player on screen:
// AI subtitles while they are on, else official/local tracks, else zero-AI native OCR hard subtitles.
func (a *app) subSource() (title string, cues []subCue, at time.Duration) {
	title, cues, at, _ = a.subSourceWithKind()
	return title, cues, at
}

func (a *app) subSourceWithKind() (title string, cues []subCue, at time.Duration, kind string) {
	switch a.mode {
	case modeDouyin, modeTikTok:
		if s := a.shownVideo(); s != nil {
			title, at = s.v.Desc, s.at()
			for i, c := range s.subRawCues {
				cue := subCue{Start: c.Start, End: c.End, Text: c.Text}
				if i < len(s.subTransCues) && s.subTransCues[i].Start == c.Start {
					cue.Trans = s.subTransCues[i].Text
				}
				cues = append(cues, cue)
			}
			if len(cues) > 0 {
				kind = onOff(isLocalVideo(s.v), "本地字幕", "官方字幕")
			}
		}
	case modeBili:
		if a.biliPlaying() && a.bili.player != nil {
			bp := a.bili.player
			title, at = bp.video.Title, bp.at()
			for _, c := range bp.subCues {
				cues = append(cues, subCue{Start: c.From, End: c.To, Text: c.Text})
			}
			if len(cues) > 0 {
				kind = "官方字幕"
			}
		}
	case modeYouTube:
		if a.ytPlaying() && a.yt.player != nil {
			yp := a.yt.player
			title, at = yp.video.Title, yp.at()
			for _, c := range yp.subCues {
				cues = append(cues, subCue{Start: c.Start, End: c.End, Text: c.Text, Trans: c.Translated})
			}
			if len(cues) > 0 {
				kind = "官方字幕"
			}
		}
	case modeTVBox:
		if a.tvPlaying() && a.tv.player != nil {
			tp := a.tv.player
			title, at = tp.title(), tp.at()
			for _, c := range tp.cues {
				cues = append(cues, subCue{Start: c.Start, End: c.End, Text: c.Text})
			}
			if len(cues) > 0 {
				kind = "内嵌字幕"
			}
		}
	case modeHongguo:
		if a.hgPlaying() && a.hg.player != nil {
			title, at = a.hg.player.series.Title, a.hg.player.at()
		}
	case modeRenren:
		if a.rrPlaying() && a.rr.player != nil {
			title, at = a.rr.player.drama.Title, a.rr.player.at()
		}
	}
	if ss := a.aiSub.session; a.aiSub.on && ss != nil {
		cues = fromAICues(ss.Cues())
		kind = "AI 字幕"
		return title, cues, at, kind
	}
	vidKey, _, _, _, _ := a.ocrActiveVideoInfo()
	a.ocrEnsureVideo(vidKey)
	if (len(cues) == 0 || a.ocrSub.manualOn) && vidKey != "" && a.ocrSub.videoKey == vidKey && len(a.ocrSub.cues) > 0 {
		cues = a.ocrSub.cues
		kind = "画面 OCR"
	}
	return title, cues, at, kind
}

// activeCue is the last cue begun by at, -1 before the first.
func activeCue(cues []subCue, at time.Duration) int {
	return sort.Search(len(cues), func(i int) bool { return cues[i].Start > at }) - 1
}

// matchCues is the cues holding q in either text, all of them for no q.
func matchCues(cues []subCue, q string) []int {
	q = strings.ToLower(strings.TrimSpace(q))
	rows := make([]int, 0, len(cues))
	for i, c := range cues {
		if q == "" || strings.Contains(strings.ToLower(c.Text+"\n"+c.Trans), q) {
			rows = append(rows, i)
		}
	}
	return rows
}

// subtitlePanel is 字幕: every line of the subtitles on screen, the one
// playing marked and followed, each a click from its time, found by a word.
func (a *app) subtitlePanel(c *ui.Context, key string) {
	p := &a.subPanel
	title, cues, at, kind := a.subSourceWithKind()
	hasOfficial := kind == "官方字幕" || kind == "本地字幕" || kind == "内嵌字幕"
	a.tickOCRSubtitle(hasOfficial)

	ui.Row(c.Key(key+"-head")).Padding(8, 12, 2, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Row(c.Key(key+"-find")).Grow(1).MinWidth(0).Height(30).PaddingX(10).Radius(8).AlignItems(ui.Center).
			Background(pal.searchTint).Border(1, onOff(c.Focused(p.box), pal.focusBorder, pal.searchBorder)).Children(func() {
			ui.TextInputBase(c.Key(key+"-q"), &p.query).Bind(&p.box).Grow(1).Placeholder(tl("搜索字幕")).FontSize(12.5).Label(tl("搜索字幕"))
		})
		follow := !p.unfollow
		ui.Text(c, tl("自动跟随")).FontSize(12).TextColor(pal.muted).SingleLine()
		if ui.Switch(c.Key(key+"-follow"), &follow).Label(tl("自动跟随开关")).Changed() {
			p.unfollow = !follow
		}
	})

	// Zero-AI Subtitle Control Strip: source tag + native OCR toggle + full-video prescan + translate.
	if ocr.Available() {
		ui.Row(c.Key(key+"-ocr-bar")).Padding(4, 12, 4, 12).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			srcTag := kind
			if srcTag == "" {
				srcTag = "未检测到"
			}
			ui.Box(c).Height(22).PaddingX(7).Radius(6).Center().Background(pal.pillBg).Children(func() {
				ui.Text(c, tl(srcTag)).FontSize(10.5).FontWeight(700).TextColor(onOff(kind != "", pal.accent, pal.muted)).SingleLine()
			})

			ocrActive := a.ocrShouldRun(hasOfficial)
			ocrBtn := ui.ButtonBase(c.Key(key+"-ocr-toggle")).Height(24).PaddingX(8).Radius(6).Center().FocusRing(false).
				Background(onOff(ocrActive, pal.accent.Alpha(0.18), pal.pillBg)).
				Border(1, onOff(ocrActive, pal.accent.Alpha(0.65), pal.hairline)).
				Label(tl("免 AI 画面硬字幕识别")).Tooltip(tl("零 AI 模型 · 系统原生离线识别画面底部硬字幕"))
			ocrBtn.Children(func() {
				ui.Text(c, tl(onOff(ocrActive, "硬字幕 OCR 开", "免 AI 硬字幕"))).FontSize(11).FontWeight(onOff(ocrActive, 700, 600)).
					TextColor(onOff(ocrActive, pal.accent, pal.text)).SingleLine()
			})
			if ocrBtn.Clicked() {
				a.ocrSub.manualOn = !ocrActive
				if a.ocrSub.manualOn {
					a.ocrSub.lastSampleAt = time.Time{}
				}
			}

			scanLbl := "快扫全片"
			if a.ocrSub.prescanning {
				scanLbl = fmt.Sprintf("预扫 %d/%d", a.ocrSub.prescanDone, max(1, a.ocrSub.prescanTot))
			}
			scanBtn := ui.ButtonBase(c.Key(key+"-ocr-scan")).Height(24).PaddingX(8).Radius(6).Center().FocusRing(false).
				Background(onOff(a.ocrSub.prescanning, ui.Hex("#06b6d4").Alpha(0.20), pal.pillBg)).
				Border(1, onOff(a.ocrSub.prescanning, ui.Hex("#06b6d4").Alpha(0.65), pal.hairline)).
				Label(tl("快速预扫全片硬字幕")).Tooltip(tl("后台扫描整条视频预览图提取全片硬字幕（再次点击可停止）"))
			scanBtn.Children(func() {
				ui.Text(c, tl(scanLbl)).FontSize(11).FontWeight(600).
					TextColor(onOff(a.ocrSub.prescanning, ui.Hex("#06b6d4"), pal.text)).SingleLine()
			})
			if scanBtn.Clicked() {
				a.startOCRPrescan()
			}

			regLbl := ocr.RegionLabel(a.ocrSub.region)
			regBtn := ui.ButtonBase(c.Key(key+"-ocr-reg")).Height(24).PaddingX(7).Radius(6).Center().FocusRing(false).
				Background(pal.pillBg).Label(tl("切换硬字幕检测区域")).Tooltip(tl("循环切换：智能全区（自动追踪博主字幕位置）/ 中下 / 底部 / 中上 / 全屏"))
			regBtn.Children(func() {
				ui.Text(c, tl(regLbl)).FontSize(10.5).FontWeight(500).TextColor(pal.muted).SingleLine()
			})
			if regBtn.Clicked() {
				a.ocrSub.region = ocr.NextRegion(a.ocrSub.region)
				a.ocrSub.hasHash = false
				a.ocrSub.lockedY = 0
				a.ocrSub.emptyStreak = 0
				a.ocrSub.lastSampleAt = time.Time{}
			}

			trBtn := ui.ButtonBase(c.Key(key+"-ocr-tr")).Height(24).PaddingX(7).Radius(6).Center().FocusRing(false).
				Background(onOff(a.ocrSub.translateOn, pal.accent.Alpha(0.18), pal.pillBg)).
				Label(tl("外语硬字幕一键译中")).Tooltip(tl("自动将识别出的英文/外语硬字幕免费译为中文"))
			trBtn.Children(func() {
				ui.Text(c, tl(onOff(a.ocrSub.translating, "翻译中…", "译中"))).FontSize(10.5).FontWeight(onOff(a.ocrSub.translateOn, 700, 500)).
					TextColor(onOff(a.ocrSub.translateOn, pal.accent, pal.muted)).SingleLine()
			})
			if trBtn.Clicked() {
				a.ocrSub.translateOn = !a.ocrSub.translateOn
				if a.ocrSub.translateOn {
					a.scheduleOCRTranslation()
				}
				a.saveSettings()
			}
		})
	}
	a.subExportRow(c, key+"-export", false, title, cues)
	rows := matchCues(cues, p.query)
	if strings.TrimSpace(p.query) != "" {
		ui.Text(c, tl(fmt.Sprintf("%d 条匹配", len(rows)))).FontSize(12).TextColor(pal.faint).Padding(2, 14, 2, 14)
	}
	if len(rows) == 0 {
		emptyMsg := "未检测到官方字幕 · 点上方「免 AI 硬字幕」或「快扫全片」即可零 AI 识别画面硬字幕"
		if len(cues) > 0 {
			emptyMsg = "没有匹配的字幕"
		} else if a.ocrSub.errMsg != "" {
			emptyMsg = a.ocrSub.errMsg
		} else if a.ocrShouldRun(hasOfficial) {
			emptyMsg = "免 AI 画面硬字幕识别运行中… 视频出现字幕将自动实时收录于此"
		}
		ui.Text(c, tl(emptyMsg)).FontSize(12.5).TextColor(pal.faint).Padding(20, 16, 20, 16)
		return
	}
	cur := activeCue(cues, at)
	if len(rows) == len(cues) && !p.unfollow && cur >= 0 && cur != p.shown {
		p.list.ScrollTo(cur, ui.Center)
	}
	p.shown = cur
	a.scrollables.addList(&p.list)
	ui.List(c.Key(key+"-list"), &p.list, len(rows), func(row int) {
		i := rows[row]
		cue, on := cues[i], i == cur
		b := ui.ButtonBase(c.Key(fmt.Sprintf("%s-cue:%d", key, i))).Row().Gap(10).Padding(6, 10, 6, 10).Radius(8).
			FocusRing(false).Cursor(ui.CursorPointer).Label(rawStr(cue.Text))
		if on || b.Hovered() || b.FocusVisible() {
			b.Background(onOff(on, pal.press, pal.hover))
		}
		b.Children(func() {
			ui.Text(c, tl(clock(cue.Start))).FontSize(12).TextColor(onOff(on, pal.accent, pal.faint)).Shrink(0)
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, rawStr(cue.Text)).FontSize(13).FontWeight(boldWeight(onOff(on, 600, 400))).TextColor(onOff(on, pal.strong, pal.text))
				if t := strings.TrimSpace(cue.Trans); t != "" && t != cue.Text {
					ui.Text(c, rawStr(t)).FontSize(12).TextColor(pal.muted)
				}
			})
		})
		if b.Clicked() {
			if seek, _, _ := a.seekBy(); seek != nil {
				seek(cue.Start - at)
			}
		}
	}).Grow(1).Padding(4, 8, 12, 8)
}

// subExportRow is 下载字幕 as .srt, .vtt or .txt and 复制全文, then
// 原文 / 译文 / 双语 for translated cues: in a subtitle menu, or atop 字幕.
func (a *app) subExportRow(c *ui.Context, key string, menu bool, title string, cues []subCue) {
	if len(cues) == 0 {
		return
	}
	pill := func(k, label, name string, on bool) bool {
		b := ui.ButtonBase(c.Key(key + ":" + k)).Label(tl(name)).Height(24).PaddingX(7).Radius(6).Center().FocusRing(false)
		hot := on || b.Hovered() || b.FocusVisible()
		if menu && hot {
			b.Background(vid.press)
		} else if !menu {
			b.Background(onOff(hot, pal.pillHoverBg, pal.pillBg))
		}
		b.Children(func() {
			color := onOff(on, onOff(menu, vid.accent, pal.accent), onOff(menu, vid.text, pal.muted))
			ui.Text(c, tl(label)).FontSize(11.5).FontWeight(boldWeight(onOff(on, 700, 500))).TextColor(color).SingleLine()
		})
		return b.Clicked()
	}
	if menu {
		ui.Box(c).FillWidth().Height(1).Margin(3, 0, 3, 0).Background(ui.RGBA(255, 255, 255, 0.12))
	}
	row := func(k string, items func()) {
		ui.Row(c.Key(key+k)).Gap(3).Wrap().Justify(ui.Center).Padding(2, 8, 2, 8).Children(items)
	}
	row("-files", func() {
		for _, ext := range []string{"srt", "vtt", "txt"} {
			if pill(ext, strings.ToUpper(ext), "下载字幕 ."+ext, false) {
				a.saveSubs(title, cues, ext)
			}
		}
		if pill("copy", "复制全文", "复制字幕全文", false) {
			a.copySubs(cues, false)
		}
		if pill("copy-at", "带时间复制", "复制带时间戳的字幕全文", false) {
			a.copySubs(cues, true)
		}
	})
	if hasTrans(cues) {
		row("-lang", func() {
			for l, label := range subLangLabels {
				if pill(label, label, "导出字幕："+label, a.subPanel.lang == subLang(l)) {
					a.subPanel.lang = subLang(l)
				}
			}
		})
	}
}

// aiSubStamp tells one state of AI subtitles from another: their stream,
// how many lines, and how many of them translated.
func aiSubStamp(key string, cues []subCue) string {
	n := 0
	for _, c := range cues {
		if c.Trans != "" {
			n++
		}
	}
	return fmt.Sprint(key, "|", len(cues), "|", n)
}

// keptAISubs is src's AI subtitles cached on disk, as a finished session,
// for AI 字幕自动缓存: nil when off, live, or none were kept.
func (a *app) keptAISubs(src aisub.StreamSource) aisub.Session {
	if !a.subPanel.aiCache || src.Live {
		return nil
	}
	cues := loadAISubCache(src.Key)
	if len(cues) == 0 {
		return nil
	}
	store := aisub.NewCueStore()
	store.Append(cues...)
	a.subPanel.kept = aiSubStamp(src.Key, fromAICues(store.Cues()))
	return cachedAISubs{store}
}

// keepAISubs caches src's AI subtitles once they cover the video, and again
// as more lines or translations come.
func (a *app) keepAISubs(src aisub.StreamSource, at time.Duration) {
	ss := a.aiSub.session
	if !a.subPanel.aiCache || src.Live || ss == nil || src.Duration <= 0 || at < src.Duration-3*time.Second {
		return
	}
	cues := fromAICues(ss.Cues())
	stamp := aiSubStamp(src.Key, cues)
	if stamp == a.subPanel.kept || !aiSubsDone(cues, at, src.Duration) {
		return
	}
	a.subPanel.kept = stamp
	path, data := aiSubCachePath(src.Key), formatSubs(cues, "srt", subLangBoth, false)
	if path == "" || len(data) == 0 {
		return
	}
	go func() {
		if err := writeSidecarAtomic(path, data); err != nil {
			log.Printf("aisub: cache %s: %v", path, err)
		}
	}()
}
