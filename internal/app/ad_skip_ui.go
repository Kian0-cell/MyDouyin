package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

var iconAdShield = strokeIcon(`<path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/><path d="m9 12 2 2 4-4"/>`)

// ensureDouyinAdSegments recomputes the 4-layer ad segments for Douyin/TikTok slot s
// only when the video ID, chapter/danmaku/comment/subtitle counts, or user config changes.
func (a *app) ensureDouyinAdSegments(s *slot, dur time.Duration) []adSegment {
	if s == nil || s.v.Live != nil || s.v.IsAlbum() || dur <= 15*time.Second || !a.adSkip.cfg.isEnabled() {
		return nil
	}
	vidKey := "dy:" + s.v.ID
	cmtCount := 0
	if s.comments != nil {
		cmtCount = len(s.comments.items)
	}
	subCount := len(s.subRawCues)
	ocrCues := a.ocrCuesForAdSkip(vidKey)
	sig := fmt.Sprintf("%s|%d|%d|%d|%d|%d|%d|%d", vidKey, dur/time.Second, len(s.v.Chapters), len(s.danmaku), cmtCount, subCount, len(ocrCues), a.adSkip.configGen)
	if a.adSkip.videoKey == vidKey && a.adSkip.cacheSig == sig {
		return a.adSkip.segs
	}
	if a.adSkip.videoKey != vidKey {
		a.adSkip.videoKey = vidKey
		a.adSkip.done = nil
		a.adSkip.offer = nil
		if a.adSkip.undo.videoID != vidKey {
			a.adSkip.undo = adSkipUndo{}
		}
	}

	in := adDetectInput{
		VideoID:   vidKey,
		AuthorKey: authorMemoryKey(modeDouyin, s.v.AuthorID, s.v.Author),
		Duration:  dur,
	}
	if len(s.v.Chapters) > 0 {
		in.Chapters = make([]chapterItem, len(s.v.Chapters))
		for i, ch := range s.v.Chapters {
			in.Chapters[i] = chapterItem{at: ch.At, title: ch.Title}
		}
	}
	if len(s.danmaku) > 0 {
		in.Danmaku = make([]adDanmakuItem, len(s.danmaku))
		for i, dm := range s.danmaku {
			in.Danmaku[i] = adDanmakuItem{At: dm.At, Text: dm.Text}
		}
	}
	if s.comments != nil && len(s.comments.items) > 0 {
		lim := min(40, len(s.comments.items))
		in.Comments = make([]string, 0, lim)
		for _, cm := range s.comments.items[:lim] {
			if txt := strings.TrimSpace(cm.Text); txt != "" {
				in.Comments = append(in.Comments, txt)
			}
		}
	}
	if len(s.subRawCues) > 0 {
		in.Subtitles = make([]adSubCue, len(s.subRawCues))
		for i, cue := range s.subRawCues {
			in.Subtitles[i] = adSubCue{Start: cue.Start, End: cue.End, Text: cue.Text}
		}
	}
	if len(ocrCues) > 0 {
		in.Subtitles = append(in.Subtitles, ocrCues...)
	}

	a.adSkip.segs = detectAllAdSegments(a.adSkip.cfg, in)
	a.adSkip.cacheSig = sig
	return a.adSkip.segs
}

// biliExtraAdSegments computes local chapter/danmaku/subtitle/manual ad segments
// for Bilibili videos so unmarked & chapter-marked ads work even without SponsorBlock entries.
func (a *app) biliExtraAdSegments(bp *biliPlayer, dur time.Duration) []adSegment {
	if bp == nil || dur <= 15*time.Second || !a.adSkip.cfg.isEnabled() {
		return nil
	}
	vidKey := fmt.Sprintf("bili:%s:%d", bp.video.BVID, bp.currentCID())
	ocrCues := a.ocrCuesForAdSkip(vidKey)
	sig := fmt.Sprintf("%s|%d|%d|%d|%d|%d|%d", vidKey, dur/time.Second, len(bp.chapters), len(bp.danmaku), len(bp.subCues), len(ocrCues), a.adSkip.configGen)
	if a.adSkip.videoKey == vidKey && a.adSkip.cacheSig == sig {
		return a.adSkip.segs
	}
	if a.adSkip.videoKey != vidKey {
		a.adSkip.videoKey = vidKey
		a.adSkip.done = nil
		a.adSkip.offer = nil
		if a.adSkip.undo.videoID != vidKey {
			a.adSkip.undo = adSkipUndo{}
		}
	}

	in := adDetectInput{
		VideoID:   vidKey,
		AuthorKey: authorMemoryKey(modeBili, fmt.Sprintf("%d", bp.video.Owner.MID), bp.video.Owner.Name),
		Duration:  dur,
	}
	if len(bp.chapters) > 0 {
		in.Chapters = make([]chapterItem, len(bp.chapters))
		for i, ch := range bp.chapters {
			in.Chapters[i] = chapterItem{at: ch.From, title: ch.Title}
		}
	}
	if len(bp.danmaku) > 0 {
		in.Danmaku = make([]adDanmakuItem, len(bp.danmaku))
		for i, dm := range bp.danmaku {
			in.Danmaku[i] = adDanmakuItem{At: dm.At, Text: dm.Text}
		}
	}
	if len(bp.subCues) > 0 {
		in.Subtitles = make([]adSubCue, len(bp.subCues))
		for i, cue := range bp.subCues {
			in.Subtitles[i] = adSubCue{Start: cue.From, End: cue.To, Text: cue.Text}
		}
	}
	if len(ocrCues) > 0 {
		in.Subtitles = append(in.Subtitles, ocrCues...)
	}

	a.adSkip.segs = detectAllAdSegments(a.adSkip.cfg, in)
	a.adSkip.cacheSig = sig
	return a.adSkip.segs
}

// ytExtraAdSegments computes local chapter/comment/subtitle/manual ad segments
// for YouTube videos in addition to SponsorBlock.
func (a *app) ytExtraAdSegments(yp *ytPlayer, dur time.Duration) []adSegment {
	if yp == nil || yp.isLive() || dur <= 15*time.Second || !a.adSkip.cfg.isEnabled() {
		return nil
	}
	vidKey := "yt:" + yp.video.ID
	cmtCount := 0
	if yp.comments != nil {
		cmtCount = len(yp.comments.items)
	}
	sig := fmt.Sprintf("%s|%d|%d|%d|%d|%d", vidKey, dur/time.Second, len(yp.detail.Chapters), cmtCount, len(yp.subCues), a.adSkip.configGen)
	if a.adSkip.videoKey == vidKey && a.adSkip.cacheSig == sig {
		return a.adSkip.segs
	}
	if a.adSkip.videoKey != vidKey {
		a.adSkip.videoKey = vidKey
		a.adSkip.done = nil
		a.adSkip.offer = nil
		if a.adSkip.undo.videoID != vidKey {
			a.adSkip.undo = adSkipUndo{}
		}
	}

	in := adDetectInput{
		VideoID:   vidKey,
		AuthorKey: authorMemoryKey(modeYouTube, yp.video.ChannelID, yp.video.Author),
		Duration:  dur,
	}
	if len(yp.detail.Chapters) > 0 {
		in.Chapters = make([]chapterItem, len(yp.detail.Chapters))
		for i, ch := range yp.detail.Chapters {
			in.Chapters[i] = chapterItem{at: time.Duration(ch.StartSec) * time.Second, title: ch.Title}
		}
	}
	if yp.comments != nil && len(yp.comments.items) > 0 {
		lim := min(40, len(yp.comments.items))
		in.Comments = make([]string, 0, lim)
		for _, cm := range yp.comments.items[:lim] {
			if txt := strings.TrimSpace(cm.Text); txt != "" {
				in.Comments = append(in.Comments, txt)
			}
		}
	}
	if len(yp.subCues) > 0 {
		in.Subtitles = make([]adSubCue, len(yp.subCues))
		for i, cue := range yp.subCues {
			in.Subtitles[i] = adSubCue{Start: cue.Start, End: cue.End, Text: cue.Text}
		}
	}

	a.adSkip.segs = detectAllAdSegments(a.adSkip.cfg, in)
	a.adSkip.cacheSig = sig
	return a.adSkip.segs
}

// tickDouyinAdSkip runs once per frame during Douyin/TikTok playback.
func (a *app) tickDouyinAdSkip(s *slot, at, dur time.Duration) {
	if s == nil || a.paused || a.dragging || s.seeking || dur <= 15*time.Second || !a.adSkip.cfg.isEnabled() {
		a.adSkip.offer = nil
		return
	}
	segs := a.ensureDouyinAdSegments(s, dur)
	a.adSkip.offer = nil
	for i := range segs {
		sg := segs[i]
		if at < sg.Start || at >= sg.End || a.adSkip.done[sg.ID] {
			continue
		}
		switch a.adSkip.cfg.policyFor(sg) {
		case adActionAuto:
			a.performDouyinAdSkip(s, sg, at, dur)
			return
		case adActionPrompt:
			copySeg := sg
			a.adSkip.offer = &copySeg
			return
		}
	}
}

func (a *app) performDouyinAdSkip(s *slot, sg adSegment, at, dur time.Duration) {
	a.adSkip.markDone(sg.ID)
	a.adSkip.offer = nil
	saved := max(time.Second, sg.End-at)
	a.adSkip.undo = adSkipUndo{
		videoID: "dy:" + s.v.ID,
		back:    at,
		saved:   saved,
		label:   sg.Label,
		until:   a.clockNow().Add(sponsorUndoFor),
	}
	a.recordAdSkipStat(saved)
	target := sg.End
	if dur > 0 && target >= dur-sponsorEndMargin {
		if a.autoNext {
			a.step(1)
			return
		}
		target = max(0, dur-time.Second)
	}
	a.seek(s, target)
}

func (a *app) undoDouyinAdSkip(s *slot) {
	if s == nil || a.adSkip.undo.videoID != "dy:"+s.v.ID {
		return
	}
	back := a.adSkip.undo.back
	a.adSkip.undo = adSkipUndo{}
	a.seek(s, back)
	a.triggerViewingOSD("已撤销跳过广告", "回到 "+formatResumeClock(back), 1800*time.Millisecond)
}

// quickSkipAd performs a smart one-click/hotkey skip ("Shift+K") for Douyin/TikTok:
// jumps past the active ad segment if inside one, otherwise jumps to the next
// chapter (if within 3 min) or +30s forward — always with 5-second Undo.
func (a *app) quickSkipAd(s *slot) {
	if s == nil || s.v.Live != nil || s.v.IsAlbum() {
		return
	}
	dur := slotDuration(s)
	if dur <= 10*time.Second {
		return
	}
	at := s.at()
	segs := a.ensureDouyinAdSegments(s, dur)
	for _, sg := range segs {
		if at >= sg.Start-2*time.Second && at < sg.End {
			a.performDouyinAdSkip(s, sg, at, dur)
			return
		}
	}
	// No active detected ad -> smart jump to next chapter within 3m or +30s.
	target := min(dur-time.Second, at+30*time.Second)
	label := "快跳恰饭 (+30s)"
	for _, ch := range s.v.Chapters {
		if ch.At > at+5*time.Second && ch.At <= at+3*time.Minute {
			target = ch.At
			label = "跳至下一章节"
			break
		}
	}
	if target <= at+time.Second {
		return
	}
	saved := target - at
	a.adSkip.undo = adSkipUndo{
		videoID: "dy:" + s.v.ID,
		back:    at,
		saved:   saved,
		label:   label,
		until:   a.clockNow().Add(sponsorUndoFor),
	}
	a.recordAdSkipStat(saved)
	a.seek(s, target)
}

// tickBiliExtraAdSkip applies the 4-layer local detector to Bilibili videos
// on top of existing SponsorBlock segments.
func (a *app) tickBiliExtraAdSkip(bp *biliPlayer, at, dur time.Duration) bool {
	if bp == nil || bp.paused || bp.dragging || dur <= 15*time.Second || !a.adSkip.cfg.isEnabled() {
		return false
	}
	segs := a.biliExtraAdSegments(bp, dur)
	a.adSkip.offer = nil
	for i := range segs {
		sg := segs[i]
		if at < sg.Start || at >= sg.End || a.adSkip.done[sg.ID] {
			continue
		}
		switch a.adSkip.cfg.policyFor(sg) {
		case adActionAuto:
			a.performBiliExtraAdSkip(bp, sg, at, dur)
			return true
		case adActionPrompt:
			copySeg := sg
			a.adSkip.offer = &copySeg
			return false
		}
	}
	return false
}

func (a *app) performBiliExtraAdSkip(bp *biliPlayer, sg adSegment, at, dur time.Duration) {
	a.adSkip.markDone(sg.ID)
	a.adSkip.offer = nil
	saved := max(time.Second, sg.End-at)
	vidKey := fmt.Sprintf("bili:%s:%d", bp.video.BVID, bp.currentCID())
	a.adSkip.undo = adSkipUndo{
		videoID: vidKey,
		back:    at,
		saved:   saved,
		label:   sg.Label,
		until:   a.clockNow().Add(sponsorUndoFor),
	}
	a.recordAdSkipStat(saved)
	if dur > 0 && sg.End >= dur-sponsorEndMargin {
		a.biliFinish(bp, at, dur)
		return
	}
	bp.jump(sg.End)
	bp.dm = dmField{}
}

// tickYTExtraAdSkip applies the 4-layer local detector to YouTube videos on top
// of SponsorBlock segments.
func (a *app) tickYTExtraAdSkip(yp *ytPlayer, at, dur time.Duration) bool {
	if yp == nil || yp.paused || yp.dragging || yp.isLive() || dur <= 15*time.Second || !a.adSkip.cfg.isEnabled() {
		return false
	}
	segs := a.ytExtraAdSegments(yp, dur)
	a.adSkip.offer = nil
	for i := range segs {
		sg := segs[i]
		if at < sg.Start || at >= sg.End || a.adSkip.done[sg.ID] {
			continue
		}
		switch a.adSkip.cfg.policyFor(sg) {
		case adActionAuto:
			a.performYTExtraAdSkip(yp, sg, at, dur)
			return true
		case adActionPrompt:
			copySeg := sg
			a.adSkip.offer = &copySeg
			return false
		}
	}
	return false
}

func (a *app) performYTExtraAdSkip(yp *ytPlayer, sg adSegment, at, dur time.Duration) {
	a.adSkip.markDone(sg.ID)
	a.adSkip.offer = nil
	saved := max(time.Second, sg.End-at)
	a.adSkip.undo = adSkipUndo{
		videoID: "yt:" + yp.video.ID,
		back:    at,
		saved:   saved,
		label:   sg.Label,
		until:   a.clockNow().Add(sponsorUndoFor),
	}
	a.recordAdSkipStat(saved)
	to := sg.End
	if dur > 0 {
		to = min(to, dur)
	}
	yp.jump(to)
	a.ytCheckpoint()
}

// drawAdSegmentsOnBar paints colored ad/intro/outro spans directly onto any
// canvas progress bar (main bar or mini bar).
func drawAdSegmentsOnBar(p *ui.Painter, r ui.Rect, y, h float32, dur time.Duration, segs []adSegment) {
	if dur <= 0 || len(segs) == 0 {
		return
	}
	for _, sg := range segs {
		from := clampF32(float32(sg.Start)/float32(dur), 0, 1)
		to := clampF32(float32(sg.End)/float32(dur), from, 1)
		col := adSegmentColor(sg)
		w := max(3, r.W*(to-from))
		p.Fill(ui.Rect{X: r.X + r.W*from, Y: y - 0.5, W: w, H: h + 1}, col.Alpha(0.92), (h+1)/2)
	}
}

func adSegmentAtTime(segs []adSegment, t time.Duration) (adSegment, bool) {
	for _, sg := range segs {
		if t >= sg.Start && t < sg.End {
			return sg, true
		}
	}
	return adSegment{}, false
}

// adSkipOverlayMarks converts []adSegment into []biliSponsorMark so Bilibili
// and YouTube progress bars seamlessly display both SponsorBlock AND local 4-layer marks.
func adSegmentsToSponsorMarks(segs []adSegment, dur time.Duration) []biliSponsorMark {
	if dur <= 0 || len(segs) == 0 {
		return nil
	}
	out := make([]biliSponsorMark, 0, len(segs))
	for _, sg := range segs {
		out = append(out, biliSponsorMark{
			from:  clampF32(float32(sg.Start)/float32(dur), 0, 1),
			to:    clampF32(float32(sg.End)/float32(dur), 0, 1),
			color: adSegmentColor(sg),
			name:  sg.Label,
		})
	}
	return out
}

// drawDouyinAdSkipOverlay renders dark obsidian Liquid Glass floating capsules
// over the video stage: Undo after auto-skip, or One-Click Skip for detected unmarked ads.
func (a *app) drawDouyinAdSkipOverlay(c *ui.Context, s *slot, at, dur time.Duration, controls bool) {
	if s == nil || a.pipOn || !a.adSkip.cfg.isEnabled() {
		a.adSkip.hovered = false
		return
	}
	a.drawUnifiedAdSkipOverlay(c, "dy:"+s.v.ID, at, dur, controls,
		func(sg adSegment) { a.performDouyinAdSkip(s, sg, at, dur) },
		func() { a.undoDouyinAdSkip(s) },
	)
}

func (a *app) drawBiliExtraAdSkipOverlay(c *ui.Context, bp *biliPlayer, at, dur time.Duration, controls bool) {
	if bp == nil || (bp.owner == nil && a.pipOn) || !a.adSkip.cfg.isEnabled() {
		return
	}
	vidKey := fmt.Sprintf("bili:%s:%d", bp.video.BVID, bp.currentCID())
	a.drawUnifiedAdSkipOverlay(c, vidKey, at, dur, controls,
		func(sg adSegment) { a.performBiliExtraAdSkip(bp, sg, at, dur) },
		func() {
			back := a.adSkip.undo.back
			a.adSkip.undo = adSkipUndo{}
			a.biliSeek(bp, back)
		},
	)
}

func (a *app) drawYTExtraAdSkipOverlay(c *ui.Context, yp *ytPlayer, at, dur time.Duration, controls bool) {
	if yp == nil || yp.isLive() || !a.adSkip.cfg.isEnabled() {
		return
	}
	a.drawUnifiedAdSkipOverlay(c, "yt:"+yp.video.ID, at, dur, controls,
		func(sg adSegment) { a.performYTExtraAdSkip(yp, sg, at, dur) },
		func() {
			back := a.adSkip.undo.back
			a.adSkip.undo = adSkipUndo{}
			yp.jump(back)
			a.ytCheckpoint()
		},
	)
}

func (a *app) drawUnifiedAdSkipOverlay(
	c *ui.Context,
	vidKey string,
	at, dur time.Duration,
	controls bool,
	onSkip func(adSegment),
	onUndo func(),
) {
	now := a.clockNow()
	showUndo := a.adSkip.undo.videoID == vidKey && a.adSkip.undo.until.After(now)
	if showUndo {
		c.After(a.adSkip.undo.until.Sub(now))
	}
	offer := a.adSkip.offer
	if offer != nil && a.adSkip.videoKey != vidKey {
		offer = nil
	}
	if !showUndo && offer == nil {
		a.adSkip.hovered = false
		return
	}

	bottomY := float32(onOff(controls, float32(118), 28))
	col := ui.Column(c.Key("adskip-stage-pop")).Absolute().Right(18).Bottom(bottomY).Gap(8).AlignItems(ui.End).ZIndex(26)
	col.Children(func() {
		if showUndo {
			sec := max(1, int(a.adSkip.undo.saved.Round(time.Second)/time.Second))
			pill := applyVideoLiquidGlassChrome(ui.Row(c.Key("adskip-undo-card")).Height(36).Padding(0, 8, 0, 12).Gap(10).Radius(18).AlignItems(ui.Center)).
				Transition(pillTransition)
			attachRotatingConicBorder(pill, 18, true, ui.Hex("#f59e0b"))
			pill.Children(func() {
				drawStatusOrb(c, "adskip-undo-orb", 9, ui.Hex("#f59e0b"), true)
				ui.Text(c, tl(fmt.Sprintf("已跳过「%s」省 %ds", a.adSkip.undo.label, sec))).FontSize(12).FontWeight(600).TextColor(white).SingleLine()
				undoBtn := attachTactileSpring(ui.ButtonBase(c.Key("adskip-undo-btn")).Height(24).PaddingX(10).Radius(12).
					Center().Background(pal.accent.Alpha(0.32)).Border(1, pal.accent.Alpha(0.85)).
					FocusRing(false).Label(tl("撤销跳过")), 1.04, 0.95, 1)
				undoBtn.Children(func() {
					ui.Text(c, tl("撤销")).FontSize(11.5).FontWeight(700).TextColor(white).SingleLine()
				})
				if undoBtn.Clicked() {
					onUndo()
				}
			})
		}
		if offer != nil {
			seg := *offer
			remSec := max(1, int((seg.End-at).Round(time.Second)/time.Second))
			accentCol := adSegmentColor(seg)
			card := applyVideoLiquidGlassChrome(ui.Row(c.Key("adskip-offer-card")).Height(40).Padding(0, 8, 0, 13).Gap(9).Radius(20).AlignItems(ui.Center)).
				Transition(pillTransition)
			attachRotatingConicBorder(card, 20, true, accentCol)
			card.Children(func() {
				drawAgentOrb(c, "adskip-offer-orb", 14, accentCol, true, true)
				ui.Column(c).Gap(1).Children(func() {
					ui.Text(c, tl(seg.Label)).FontSize(12).FontWeight(700).TextColor(white).SingleLine()
					ui.Text(c, tl(fmt.Sprintf("%s · 约 %ds", seg.Reason, remSec))).FontSize(10).TextColor(ui.RGBA(255, 255, 255, 0.68)).SingleLine()
				})
				skipBtn := attachTactileSpring(ui.ButtonBase(c.Key("adskip-offer-go")).Height(26).PaddingX(11).Radius(13).
					Center().Background(accentCol.Alpha(0.28)).Border(1, accentCol.Alpha(0.85)).
					FocusRing(false).Label(tl("一键跳过广告")), 1.04, 0.95, 1)
				skipBtn.Children(func() {
					ui.Text(c, tl("一键跳过")).FontSize(11.5).FontWeight(700).TextColor(white).SingleLine()
				})
				if skipBtn.Clicked() {
					onSkip(seg)
				}
				ignBtn := attachTactileSpring(ui.ButtonBase(c.Key("adskip-offer-ignore")).Height(26).PaddingX(9).Radius(13).
					Center().Background(ui.RGBA(255, 255, 255, 0.08)).Border(1, ui.RGBA(255, 255, 255, 0.14)).
					FocusRing(false).Label(tl("忽略此段广告")), 1.03, 0.96, 1)
				ignBtn.Children(func() {
					ui.Text(c, tl("忽略")).FontSize(11).FontWeight(500).TextColor(ui.RGBA(255, 255, 255, 0.76)).SingleLine()
				})
				if ignBtn.Clicked() {
					a.adSkip.markDone(seg.ID)
					a.adSkip.offer = nil
				}
			})
		}
	})
	a.adSkip.hovered = col.Hovered()
}

// douyinAdSkipBarButton draws the sleek bottom-bar "去广告" chip and its
// dark obsidian Liquid Glass popover (segment list, quick skip, manual mark, author intro/outro).
func (a *app) douyinAdSkipBarButton(c *ui.Context, s *slot, at, dur time.Duration) {
	if s == nil || s.v.Live != nil || s.v.IsAlbum() {
		return
	}
	segs := a.ensureDouyinAdSegments(s, dur)
	on := a.adSkip.cfg.isEnabled()
	lbl := "跳广告"
	if on && len(segs) > 0 {
		lbl = fmt.Sprintf("跳广告 %d", len(segs))
	}
	btn := chip(c.Key("dy-adskip-btn"), lbl, on && (len(segs) > 0 || a.adSkip.menuOpen))
	btn.Tooltip(tl("智能跳过广告 · 快捷键 Shift+K 一键快跳恰饭"))
	if btn.Clicked() {
		a.adSkip.menuOpen = !a.adSkip.menuOpen
		if a.adSkip.menuOpen {
			a.qualityOpen, a.speedOpen, a.volumeOpen, a.dmSettingsOpen, a.subtitleOpen, a.chaptersOpen, a.scaleOpen = false, false, false, false, false, false, false
		}
	}
	vidKey := "dy:" + s.v.ID
	authorKey := authorMemoryKey(modeDouyin, s.v.AuthorID, s.v.Author)

	if a.adSkip.menuOpen {
		a.barPopover(c, "dy-adskip-menu", &a.adSkip.menuOpen, func() ui.Element {
			return ui.PopoverBase(c.Key("dy-adskip-menu"), btn, &a.adSkip.menuOpen, func(panel ui.Element) {
				panel.AttachTo(btn, ui.AnchorTop, ui.AnchorBottom).Margin(0, 0, 10, 0).
					Width(286).Padding(12, 14).Gap(8).Radius(14).
					Background(ui.RGBA(20, 22, 28, 0.94)).
					Border(1, ui.RGBA(255, 255, 255, 0.14)).
					Shadow(0, 12, 32, -6, ui.RGBA(0, 0, 0, 0.55)).
					Transition(popoverTransition)
			panel.Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
					drawAgentOrb(c, "adskip-pop-orb", 14, ui.Hex("#f59e0b"), on, on && len(segs) > 0)
					ui.Text(c, tl("全场景智能跳过广告")).FontSize(12.5).FontWeight(700).TextColor(white).Grow(1)
					sw := on
					if ui.Switch(c.Key("adskip-pop-sw"), &sw).Label(tl("智能跳过广告总开关")).Changed() {
						a.adSkip.cfg.Enabled = boolPtrVal(sw)
						a.adSkip.configGen++
						a.saveSettings()
					}
				})
				ui.Text(c, tl(fmt.Sprintf("已累计跳过 %d 次 · 节省 %s", a.adSkip.cfg.StatsSkipped, formatAdSavedDuration(a.adSkip.cfg.StatsSavedSec)))).
					FontSize(10.5).TextColor(ui.RGBA(255, 255, 255, 0.65)).SingleLine()

				// Quick action buttons row: Quick Skip (+30s / next chapter) + Manual Mark.
				ui.Row(c).Gap(6).Children(func() {
					qBtn := attachTactileSpring(ui.ButtonBase(c.Key("adskip-pop-quick")).Height(28).Grow(1).Radius(8).
						Center().Background(ui.Hex("#f59e0b").Alpha(0.24)).Border(1, ui.Hex("#f59e0b").Alpha(0.75)).
						FocusRing(false).Label(tl("快跳恰饭")), 1.03, 0.96, 1)
					qBtn.Children(func() {
						ui.Text(c, tl("⚡ 快跳恰饭 (Shift+K)")).FontSize(11).FontWeight(700).TextColor(white).SingleLine()
					})
					if qBtn.Clicked() {
						a.adSkip.menuOpen = false
						a.quickSkipAd(s)
					}

					marking := a.adSkip.hasMark && a.adSkip.markVid == vidKey
					mLabel := "标记广告起点"
					if marking {
						mLabel = "设为终点并跳过"
					}
					mBtn := attachTactileSpring(ui.ButtonBase(c.Key("adskip-pop-mark")).Height(28).Grow(1).Radius(8).
						Center().Background(onOff(marking, pal.accent.Alpha(0.32), ui.RGBA(255, 255, 255, 0.08))).
						Border(1, onOff(marking, pal.accent.Alpha(0.85), ui.RGBA(255, 255, 255, 0.14))).
						FocusRing(false).Label(tl(mLabel)), 1.03, 0.96, 1)
					mBtn.Children(func() {
						ui.Text(c, tl(mLabel)).FontSize(11).FontWeight(600).TextColor(white).SingleLine()
					})
					if mBtn.Clicked() {
						if !marking {
							a.adSkip.markVid = vidKey
							a.adSkip.markStart = at
							a.adSkip.hasMark = true
							a.triggerViewingOSD("已记下广告起点 · "+formatResumeClock(at), "播完广告后再次点击「设为终点」永久记住", 2400*time.Millisecond)
						} else {
							st, en := a.adSkip.markStart, at
							if en <= st+2*time.Second {
								en = min(dur, st+30*time.Second)
							}
							a.adSkip.hasMark = false
							a.addManualAdMark(vidKey, st, en)
							a.triggerViewingOSD(fmt.Sprintf("已永久标记广告 %s–%s", formatResumeClock(st), formatResumeClock(en)), "下次观看将按你的策略自动处理", 2400*time.Millisecond)
							if at < en {
								a.seek(s, en)
							}
						}
					}
				})

				// Detected segments list.
				ui.Box(c).FillWidth().Height(1).Background(ui.RGBA(255, 255, 255, 0.10))
				if len(segs) == 0 {
					ui.Text(c, tl("当前视频暂未检测到广告段（支持章节/弹幕/评论/字幕自动识别，也可手动快跳或标记）")).
						FontSize(11).TextColor(ui.RGBA(255, 255, 255, 0.62))
				} else {
					ui.Text(c, tl(fmt.Sprintf("已识别 %d 个片段（点击直接跳过该段）", len(segs)))).FontSize(11).FontWeight(600).TextColor(ui.RGBA(255, 255, 255, 0.80))
					ui.Scroll(c.Key("adskip-seg-list:"+vidKey)).MaxHeight(140).Gap(4).Children(func() {
						for i, sg := range segs {
							col := adSegmentColor(sg)
							row := ui.ButtonBase(c.Key(fmt.Sprintf("adskip-seg:%d", i))).Height(30).PaddingX(8).Radius(8).
								Row().Gap(7).AlignItems(ui.Center).Background(ui.RGBA(255, 255, 255, 0.06)).
								Border(1, col.Alpha(0.32)).FocusRing(false).Label(tl(sg.Label))
							row.Children(func() {
								ui.Box(c).Padding(1, 5).Radius(4).Background(col.Alpha(0.24)).Children(func() {
									ui.Text(c, tl(adSourceBadge(sg.Source))).FontSize(9.5).FontWeight(700).TextColor(white).SingleLine()
								})
								ui.Text(c, tl(clock(sg.Start)+"–"+clock(sg.End))).FontSize(11).FontWeight(600).FontFeatures("tnum").TextColor(ui.RGBA(255, 255, 255, 0.85)).SingleLine()
								ui.Text(c, tl(sg.Label)).FontSize(11).TextColor(ui.RGBA(255, 255, 255, 0.72)).SingleLine().Grow(1).MinWidth(0)
							})
							if row.Clicked() {
								a.adSkip.menuOpen = false
								a.performDouyinAdSkip(s, sg, at, dur)
							}
						}
					})
				}

				// Author Intro/Outro quick memory row.
				if authorKey != "" {
					ui.Box(c).FillWidth().Height(1).Background(ui.RGBA(255, 255, 255, 0.10))
					curIntro := a.adSkip.cfg.AuthorIntroSec[authorKey]
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tl("作者片头记忆")).FontSize(10.5).TextColor(ui.RGBA(255, 255, 255, 0.72)).Grow(1)
						for _, sec := range []int{0, 10, 15, 30} {
							active := curIntro == sec
							txt := "关"
							if sec > 0 {
								txt = fmt.Sprintf("%ds", sec)
							}
							b := ui.ButtonBase(c.Key(fmt.Sprintf("adskip-au-in:%d", sec))).Height(22).PaddingX(7).Radius(6).
								Center().FocusRing(false).
								Background(onOff(active, ui.Hex("#a855f7").Alpha(0.32), ui.RGBA(255, 255, 255, 0.07))).
								Border(1, onOff(active, ui.Hex("#a855f7").Alpha(0.85), ui.RGBA(255, 255, 255, 0.12))).
								Label(tl("作者片头 " + txt))
							b.Children(func() {
								ui.Text(c, tl(txt)).FontSize(10).FontWeight(onOff(active, 700, 500)).TextColor(white).SingleLine()
							})
							if b.Clicked() {
								if sec > 0 && !a.adSkip.cfg.SkipIntroOutro {
									a.adSkip.cfg.SkipIntroOutro = true
								}
								a.setAuthorIntroOutro(authorKey, sec, -1)
								a.toast = onOff(sec > 0, fmt.Sprintf("已为 @%s 记住跳过片头 %d 秒", s.v.Author, sec), "已清除该作者片头记忆")
							}
						}
					})
				}

				// Jump to full Ad-Skip Control Center in Settings.
				cfgBtn := ui.ButtonBase(c.Key("adskip-open-settings")).Height(26).FillWidth().Radius(7).Center().
					Background(ui.RGBA(255, 255, 255, 0.07)).Border(1, ui.RGBA(255, 255, 255, 0.12)).FocusRing(false).Label(tl("打开完整广告跳过设置"))
				cfgBtn.Children(func() {
					ui.Text(c, tl("完整策略 / 四层开关 / 自定义词库设置…")).FontSize(11).FontWeight(600).TextColor(ui.RGBA(255, 255, 255, 0.85)).SingleLine()
				})
				if cfgBtn.Clicked() {
					a.adSkip.menuOpen = false
					a.adSkip.reveal = true
					a.openSettings(settingsWatch)
				}
			})
			})
		})
	}
}
