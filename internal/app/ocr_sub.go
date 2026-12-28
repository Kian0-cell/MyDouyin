package app

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
	uivideo "github.com/egoist/mygo/ui/video"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"douyin/internal/media"
	"douyin/internal/ocr"
	"douyin/internal/tiktok"
)

// 免 AI 三层字幕自动检测引擎 2.0：
// - 默认策略：平台官方字幕直取（抖音 cla_info / B站 CC / YouTube CC / TikTok / 本地外挂）
// - 可在设置自由切换为：官方优先 + 自动画面硬字幕 OCR（Windows 原生 WinRT OcrEngine，零模型/零 API）
// - 画面采集升级：Windows 优先直读 Media Foundation D3D11 解码帧（零 HUD/零控件/零弹幕/零水印干扰）
// - 识别内核升级：强制优先中文语言包 + OcrLine 几何边界过滤 + 双通道（原图锐化 + 描边字提纯黑字白底）+ 全画幅自适应跟踪 + 多帧稳定投票
// - 右侧「字幕」面板支持一键开关、快扫全片、智能/中下/底部/中上/全屏区域切换与外语一键译中

const (
	subDetectOfficial = "official" // 默认：平台官方字幕直取（硬字幕在侧栏一键按需开启）
	subDetectAutoOCR  = "auto_ocr" // 官方优先，无官方字幕时自动启 Windows 原生硬字幕 OCR
	subDetectOff      = "off"      // 关闭自动字幕检测
)

func normalizeSubDetectMode(m string) string {
	switch strings.ToLower(strings.TrimSpace(m)) {
	case subDetectAutoOCR:
		return subDetectAutoOCR
	case subDetectOff:
		return subDetectOff
	default:
		return subDetectOfficial
	}
}

func subDetectModeLabel(m string) string {
	switch normalizeSubDetectMode(m) {
	case subDetectAutoOCR:
		return "官方优先 + 自动硬字幕 OCR"
	case subDetectOff:
		return "关闭自动检测"
	default:
		return "平台官方字幕直取（默认）"
	}
}

type ocrSubState struct {
	manualOn    bool // user explicitly toggled "免 AI 硬字幕" ON in the right-hand 字幕 panel
	manualOff   bool // user explicitly toggled "免 AI 硬字幕" OFF (overrides auto_ocr until re-enabled!)
	region      ocr.Region
	translateOn bool // one-click Chinese translation for non-Chinese hard subtitles

	videoKey     string
	cues         []subCue
	lastHash     uint64
	hasHash      bool
	lastSampleAt time.Time
	busy         bool
	errMsg       string

	// Dynamic subtitle band tracking (RegionAuto locks onto the blogger's vertical subtitle strip).
	lockedY     float64
	emptyStreak int

	// Multi-frame stability confirmation buffer for borderline/short OCR detections.
	pendingText string
	pendingAt   time.Duration

	// Background full-video sprite prescan state.
	prescanning bool
	prescanDone int
	prescanTot  int
	prescanGen  int
	prescanStop context.CancelFunc

	// Async translation tracking.
	translating bool
	transGen    int
}

func unwrapUIPlayer(vp videoPlayer) *ui.VideoPlayer {
	if vp == nil {
		return nil
	}
	if uvp, ok := vp.(*ui.VideoPlayer); ok {
		return uvp
	}
	if sp, ok := vp.(*streamPlayer); ok {
		if uvp, ok := sp.engine.(*ui.VideoPlayer); ok {
			return uvp
		}
	}
	return nil
}

func (a *app) ocrActiveVideoInfo() (vidKey string, at, dur time.Duration, paused bool, thumbs *media.Frames) {
	switch a.mode {
	case modeDouyin, modeTikTok:
		if s := a.shownVideo(); s != nil && s.v.Live == nil && !s.v.IsAlbum() {
			return "dy:" + s.v.ID, s.at(), slotDuration(s), a.paused, s.v.Thumbs
		}
	case modeBili:
		if a.biliPlaying() && a.bili != nil && a.bili.player != nil {
			bp := a.bili.player
			return fmt.Sprintf("bili:%s:%d", bp.video.BVID, bp.currentCID()), bp.at(), bp.duration(), bp.paused, bp.frames
		}
	case modeYouTube:
		if a.ytPlaying() && a.yt != nil && a.yt.player != nil && !a.yt.player.isLive() {
			yp := a.yt.player
			return "yt:" + yp.video.ID, yp.at(), yp.duration(), yp.paused, nil
		}
	case modeHongguo:
		if a.hgPlaying() && a.hg != nil && a.hg.player != nil {
			hp := a.hg.player
			return fmt.Sprintf("hg:%s:%d", hp.series.ID, hp.epIdx), hp.at(), hp.duration(), hp.paused, nil
		}
	}
	return "", 0, 0, true, nil
}

func (a *app) ocrActiveUIPlayer() *ui.VideoPlayer {
	if uvp := unwrapUIPlayer(a.mainVideo.activeVP); uvp != nil {
		return uvp
	}
	switch a.mode {
	case modeDouyin, modeTikTok:
		if s := a.shownVideo(); s != nil {
			return unwrapUIPlayer(s.vp)
		}
	}
	return nil
}

func (a *app) ocrShouldRun(hasOfficial bool) bool {
	if !ocr.Available() || a.ocrSub.prescanning || a.ocrSub.manualOff {
		return false
	}
	if a.ocrSub.manualOn {
		return true
	}
	return normalizeSubDetectMode(a.subDetectMode) == subDetectAutoOCR && !hasOfficial
}

func (a *app) setOCRManualActive(on bool) {
	st := &a.ocrSub
	if on {
		st.manualOff = false
		st.manualOn = true
		st.lastSampleAt = time.Time{}
		return
	}
	st.manualOn = false
	st.manualOff = true
	st.pendingText = ""
	st.pendingAt = 0
	if st.prescanStop != nil {
		st.prescanStop()
		st.prescanStop = nil
	}
	st.prescanning = false
	trimWorkingSet(true)
}

func (a *app) ocrEnsureVideo(vidKey string) {
	st := &a.ocrSub
	if st.videoKey == vidKey {
		return
	}
	if st.prescanStop != nil {
		st.prescanStop()
		st.prescanStop = nil
	}
	st.videoKey = vidKey
	st.cues = nil
	st.lastHash = 0
	st.hasHash = false
	st.lockedY = 0
	st.emptyStreak = 0
	st.pendingText = ""
	st.pendingAt = 0
	st.errMsg = ""
	st.prescanning = false
	st.prescanDone = 0
	st.prescanTot = 0
	st.prescanGen++
	st.transGen++
	st.translating = false
	// Gently trim Go heap + Windows Working Set when switching videos.
	trimWorkingSet(false)

	// Load disk-cached hard subtitles for this video instantly if already scanned before!
	if vidKey != "" {
		if cached := loadAISubCache("ocr:" + vidKey); len(cached) > 0 {
			st.cues = fromAICues(cached)
		}
	}
}

// tickOCRSubtitle runs lightweight real-time burned-in hard-subtitle sampling
// (~2 Hz frame-hash check; prefers zero-HUD direct D3D11 decoder snapshots so
// bottom controls, danmaku, and author captions NEVER pollute OCR output).
func (a *app) tickOCRSubtitle(hasOfficial bool) {
	vidKey, at, dur, paused, _ := a.ocrActiveVideoInfo()
	a.ocrEnsureVideo(vidKey)
	st := &a.ocrSub
	if vidKey == "" || paused || dur <= 0 || !a.ocrShouldRun(hasOfficial) || st.busy {
		return
	}
	uvp := a.ocrActiveUIPlayer()
	if uvp == nil && a.win == nil {
		return
	}
	now := a.clockNow()
	if !st.lastSampleAt.IsZero() && now.Sub(st.lastSampleAt) < 700*time.Millisecond {
		return
	}
	st.lastSampleAt = now
	st.busy = true

	win := a.win
	frameRect := a.mainVideo.frame
	rootRect := a.mainVideo.root
	region := st.region
	prevHash := st.lastHash
	hadHash := st.hasHash
	lockedY := st.lockedY
	probeSecondary := st.emptyStreak >= 4
	gen := st.prescanGen

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("ocr: recovered panic: %v", r)
			}
			a.post(func() { a.ocrSub.busy = false })
		}()

		// 1. Prefer compact zero-HUD D3D11 band snapshot (only reads back the needed
		// vertical slice at <=960px wide and releases staging texture immediately — ~1 MiB
		// instead of 33 MiB per sample!).
		var videoImg image.Image
		var directBand *image.RGBA
		var directBandSpec ocr.BandSpec
		if uvp != nil {
			vw, vh := uvp.Size()
			if vw > 32 && vh > 32 {
				bands := ocr.BandsForFrame(vw, vh, region, lockedY, probeSecondary)
				if len(bands) == 1 {
					directBandSpec = bands[0]
					directBand = uivideo.SnapshotBand(uvp, directBandSpec.Y0, directBandSpec.Y1, 960)
				} else {
					videoImg = rgbaToImage(uivideo.SnapshotBand(uvp, 0, 1, 960))
				}
			} else {
				videoImg = rgbaToImage(uivideo.SnapshotBand(uvp, 0, 1, 960))
			}
		}
		// 2. Fallback to window capture only if native decoder snapshot isn't available.
		if directBand == nil && videoImg == nil && win != nil && frameRect.W >= 64 && frameRect.H >= 64 {
			if rawPNG, err := win.CapturePage(); err == nil && len(rawPNG) > 0 {
				if fullImg, err := decodeAnyImage(rawPNG); err == nil {
					videoImg = cropVideoFrameRect(fullImg, frameRect, rootRect)
				}
			}
		}
		if directBand == nil && videoImg == nil {
			return
		}

		var bands []ocr.BandSpec
		var primaryBand *image.RGBA
		var primaryHash uint64
		if directBand != nil {
			bands = []ocr.BandSpec{directBandSpec}
			primaryBand, primaryHash = ocr.CropBand(directBand, ocr.BandSpec{X0: directBandSpec.X0, X1: directBandSpec.X1, Y0: 0, Y1: 1})
		} else {
			b := videoImg.Bounds()
			bands = ocr.BandsForFrame(b.Dx(), b.Dy(), region, lockedY, probeSecondary)
			if len(bands) == 0 {
				return
			}
			primaryBand, primaryHash = ocr.CropBand(videoImg, bands[0])
		}
		if primaryBand == nil {
			return
		}
		if hadHash && !probeSecondary && ocr.HammingDistance(primaryHash, prevHash) < 3 {
			// Primary subtitle zone visually unchanged -> skip OCR (~0% CPU!).
			return
		}

		eng, err := ocr.Default()
		if err != nil {
			a.post(func() { a.ocrSub.errMsg = err.Error() })
			return
		}

		var bestTxt string
		var bestScore float64
		var bestAbsY float64

		for i, spec := range bands {
			var band *image.RGBA
			if i == 0 {
				band = primaryBand
			} else {
				band, _ = ocr.CropBand(videoImg, spec)
			}
			if band == nil {
				continue
			}
			txt, sc, relY, rerr := eng.RecognizeBandSmart(band)
			if rerr != nil || txt == "" || sc < 0.48 {
				continue
			}
			absY := spec.Y0 + relY*(spec.Y1-spec.Y0)
			if sc > bestScore {
				bestTxt, bestScore, bestAbsY = txt, sc, absY
			}
			// Found a clean, high-confidence blogger subtitle -> no need to scan secondary bands!
			if bestScore >= 0.74 && region != ocr.RegionFullFrame {
				break
			}
		}

		a.post(func() {
			if a.ocrSub.videoKey != vidKey || a.ocrSub.prescanGen != gen {
				return
			}
			a.ocrSub.lastHash = primaryHash
			a.ocrSub.hasHash = true
			a.ocrSub.errMsg = ""

			if bestTxt == "" {
				a.ocrSub.emptyStreak++
				if a.ocrSub.emptyStreak >= 8 {
					// Unlock band after sustained silence so we catch subtitles that move.
					a.ocrSub.lockedY = 0
				}
				return
			}
			a.ocrSub.emptyStreak = 0
			if a.ocrSub.region == ocr.RegionAuto && bestAbsY > 0.05 && bestAbsY < 0.95 {
				if a.ocrSub.lockedY == 0 {
					a.ocrSub.lockedY = bestAbsY
				} else {
					// Smooth EMA tracking of blogger's subtitle baseline.
					a.ocrSub.lockedY = a.ocrSub.lockedY*0.7 + bestAbsY*0.3
				}
			}
			a.acceptOrVoteOCRCue(at, bestTxt, bestScore)
		})
	}()
}

// acceptOrVoteOCRCue requires 2-frame temporal consensus for short or borderline
// readings (eliminating mid-fade/half-rendered misreads) while committing very
// clean full sentences immediately and upgrading them in place if a cleaner read arrives.
func (a *app) acceptOrVoteOCRCue(at time.Duration, txt string, score float64) {
	st := &a.ocrSub
	// Very high-confidence complete sentence (>=6 runes, score >= 0.90) commits directly.
	if score >= 0.90 && len([]rune(txt)) >= 6 {
		st.pendingText = ""
		a.appendOrMergeOCRCue(at, txt)
		return
	}
	// If it already matches an active recent cue, merge directly (and upgrade if cleaner).
	for i := range st.cues {
		c := &st.cues[i]
		if at >= c.Start-2*time.Second && at <= c.End+3500*time.Millisecond &&
			(ocr.TextSimilarity(c.Text, txt) >= 0.58 || ocr.TextOverlap(c.Text, txt) >= 0.72) {
			st.pendingText = ""
			a.appendOrMergeOCRCue(at, txt)
			return
		}
	}
	// Require 2 consecutive matching samples within 3.5s before committing.
	if st.pendingText != "" && at-st.pendingAt <= 3500*time.Millisecond && at >= st.pendingAt-time.Second {
		if ocr.TextSimilarity(st.pendingText, txt) >= 0.58 || ocr.TextOverlap(st.pendingText, txt) >= 0.70 {
			chosen := txt
			if ocr.ScoreSubtitleText(st.pendingText) > ocr.ScoreSubtitleText(txt)+0.03 ||
				(len([]rune(st.pendingText)) > len([]rune(txt)) && ocr.ScoreSubtitleText(st.pendingText) >= ocr.ScoreSubtitleText(txt)-0.02) {
				chosen = st.pendingText
			}
			st.pendingText = ""
			a.appendOrMergeOCRCue(at, chosen)
			return
		}
	}
	st.pendingText = txt
	st.pendingAt = at
}

// appendOrMergeOCRCue merges consecutive frame detections of the same subtitle
// sentence into a single clean cue and keeps the list chronologically sorted.
func (a *app) appendOrMergeOCRCue(at time.Duration, txt string) {
	txt = strings.TrimSpace(txt)
	if txt == "" {
		return
	}
	st := &a.ocrSub
	// Check nearby cues within ±3.5s for smart dedup/merge (bigram Dice OR character overlap).
	for i := range st.cues {
		c := &st.cues[i]
		if at >= c.Start-2*time.Second && at <= c.End+3500*time.Millisecond {
			if ocr.TextSimilarity(c.Text, txt) >= 0.58 || ocr.TextOverlap(c.Text, txt) >= 0.72 {
				if at+2*time.Second > c.End {
					c.End = at + 2*time.Second
				}
				if ocr.ScoreSubtitleText(txt) > ocr.ScoreSubtitleText(c.Text)+0.04 ||
					(len([]rune(txt)) > len([]rune(c.Text)) && ocr.ScoreSubtitleText(txt) >= ocr.ScoreSubtitleText(c.Text)-0.03) {
					c.Text = txt
					c.Trans = ""
				}
				a.saveOCRCacheAsync(st.videoKey, st.cues)
				if st.translateOn {
					a.scheduleOCRTranslation()
				}
				return
			}
		}
	}
	st.cues = append(st.cues, subCue{
		Start: max(0, at-250*time.Millisecond),
		End:   at + 2500*time.Millisecond,
		Text:  txt,
	})
	sort.Slice(st.cues, func(i, j int) bool { return st.cues[i].Start < st.cues[j].Start })
	a.adSkip.configGen++ // Notify Layer 3 ad-skip engine immediately!
	a.saveOCRCacheAsync(st.videoKey, st.cues)
	if st.translateOn {
		a.scheduleOCRTranslation()
	}
}

func (a *app) saveOCRCacheAsync(vidKey string, cues []subCue) {
	if vidKey == "" || len(cues) == 0 {
		return
	}
	snap := make([]subCue, len(cues))
	copy(snap, cues)
	go func() {
		path := aiSubCachePath("ocr:" + vidKey)
		if path == "" {
			return
		}
		_ = os.WriteFile(path, []byte(formatSubs(snap, "srt", subLangBoth, false)), 0o644)
	}()
}

var ocrSpriteHTTP = &http.Client{Timeout: 10 * time.Second}

// startOCRPrescan scans the video's preview sprite sheets (big_thumbs / videoshot)
// across the entire timeline on a background goroutine to extract full-video hard
// subtitles in seconds without seeking playback!
func (a *app) startOCRPrescan() {
	if !ocr.Available() {
		a.toast = "当前系统暂不支持 Windows 原生 OCR"
		return
	}
	vidKey, _, dur, _, thumbs := a.ocrActiveVideoInfo()
	if vidKey == "" {
		a.toast = "当前没有正在播放的视频"
		return
	}
	a.ocrEnsureVideo(vidKey)
	st := &a.ocrSub
	if st.prescanning {
		if st.prescanStop != nil {
			st.prescanStop()
			st.prescanStop = nil
		}
		st.prescanning = false
		return
	}
	if thumbs == nil || len(thumbs.URLs) == 0 || thumbs.N <= 0 {
		st.manualOn = true
		a.toast = "该视频无预扫预览图，已为你开启实时边播边识别硬字幕"
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	st.prescanStop = cancel
	st.prescanning = true
	st.manualOn = true
	st.prescanDone = 0
	st.prescanTot = min(thumbs.N, 80)
	st.prescanGen++
	gen := st.prescanGen
	region := st.region
	fr := *thumbs

	go func() {
		defer func() {
			a.post(func() {
				if a.ocrSub.prescanGen == gen {
					a.ocrSub.prescanning = false
					a.ocrSub.prescanStop = nil
				}
			})
		}()
		eng, err := ocr.Default()
		if err != nil {
			a.post(func() { a.toast = err.Error() })
			return
		}
		perSheet := fr.Cols * fr.Rows
		if perSheet <= 0 {
			return
		}
		// Pick up to 80 evenly spaced cells across the full video.
		totalCells := fr.N
		step := 1
		if totalCells > 80 {
			step = int(math.Ceil(float64(totalCells) / 80.0))
		}
		sheetCache := map[string]image.Image{}
		doneCount := 0
		var prevHash uint64
		hasPrev := false
		var lockedY float64

		for idx := 0; idx < totalCells; idx += step {
			if ctx.Err() != nil {
				return
			}
			sheetIdx := idx / perSheet
			if sheetIdx >= len(fr.URLs) {
				break
			}
			u := fr.URLs[sheetIdx]
			sheetImg, ok := sheetCache[u]
			if !ok {
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
				if err != nil {
					continue
				}
				req.Header.Set("User-Agent", "Mozilla/5.0")
				resp, err := ocrSpriteHTTP.Do(req)
				if err != nil {
					continue
				}
				raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
				resp.Body.Close()
				img, err := decodeAnyImage(raw)
				if err != nil {
					continue
				}
				sheetImg = img
				sheetCache[u] = img
			}

			cellIdx := idx % perSheet
			cx := (cellIdx % fr.Cols) * fr.W
			cy := (cellIdx / fr.Cols) * fr.H
			cellRect := image.Rect(cx, cy, cx+fr.W, cy+fr.H).Intersect(sheetImg.Bounds())
			if cellRect.Dx() < 40 || cellRect.Dy() < 40 {
				continue
			}
			// Smooth CatmullRom 3.0x upscale so tiny sprite hard-sub glyphs are crisp for WinRT OCR.
			cellRGBA := scaleSubImage(sheetImg, cellRect, 3.0)
			bands := ocr.BandsForFrame(cellRGBA.Bounds().Dx(), cellRGBA.Bounds().Dy(), region, lockedY, false)
			doneCount++
			at := time.Duration(idx) * fr.Interval
			if len(fr.Times) > idx {
				at = fr.Times[idx]
			}
			if at > dur && dur > 0 {
				at = dur - time.Second
			}

			var bestTxt string
			var bestScore float64
			if len(bands) > 0 {
				primaryBand, hash := ocr.CropBand(cellRGBA, bands[0])
				if primaryBand != nil && (!hasPrev || ocr.HammingDistance(hash, prevHash) >= 3) {
					prevHash, hasPrev = hash, true
					for bi, spec := range bands {
						band := primaryBand
						if bi > 0 {
							band, _ = ocr.CropBand(cellRGBA, spec)
						}
						if band == nil {
							continue
						}
						txt, sc, relY, _ := eng.RecognizeBandSmart(band)
						if txt != "" && sc >= 0.58 && sc > bestScore {
							bestTxt, bestScore = txt, sc
							if region == ocr.RegionAuto {
								lockedY = spec.Y0 + relY*(spec.Y1-spec.Y0)
							}
						}
						if bestScore >= 0.76 && region != ocr.RegionFullFrame {
							break
						}
					}
				}
			}

			curDone := doneCount
			curTxt := bestTxt
			curAt := at
			a.post(func() {
				if a.ocrSub.prescanGen != gen || a.ocrSub.videoKey != vidKey {
					return
				}
				a.ocrSub.prescanDone = curDone
				if curTxt != "" {
					a.appendOrMergeOCRCue(curAt, curTxt)
				}
			})
		}
		a.post(func() {
			if a.ocrSub.prescanGen == gen {
				a.toast = fmt.Sprintf("全片硬字幕预扫完成，共提取 %d 条字幕", len(a.ocrSub.cues))
			}
		})
	}()
}

// scheduleOCRTranslation translates non-Chinese OCR hard subtitles to Chinese
// using the built-in free translation pipeline (no API key required).
func (a *app) scheduleOCRTranslation() {
	st := &a.ocrSub
	if !st.translateOn || st.translating || len(st.cues) == 0 {
		return
	}
	var idxList []int
	var rawCues []tiktok.SubtitleCue
	for i, c := range st.cues {
		if c.Trans == "" && hasNonChineseLetters(c.Text) {
			idxList = append(idxList, i)
			rawCues = append(rawCues, tiktok.SubtitleCue{Start: c.Start, End: c.End, Text: c.Text})
		}
	}
	if len(rawCues) == 0 {
		return
	}
	st.translating = true
	gen := st.transGen
	vidKey := st.videoKey
	target := a.subtitleTranslateTarget()

	go func() {
		client := a.tt
		if client == nil {
			var err error
			client, err = tiktok.New()
			if err != nil {
				a.post(func() { a.ocrSub.translating = false })
				return
			}
		}
		translated, err := client.TranslateSubtitle(vidKey, "", rawCues, target)
		a.post(func() {
			if a.ocrSub.transGen != gen || a.ocrSub.videoKey != vidKey {
				return
			}
			a.ocrSub.translating = false
			if err != nil || len(translated) != len(idxList) {
				return
			}
			for k, idx := range idxList {
				if idx < len(a.ocrSub.cues) {
					a.ocrSub.cues[idx].Trans = strings.TrimSpace(translated[k].Text)
				}
			}
			a.saveOCRCacheAsync(vidKey, a.ocrSub.cues)
		})
	}()
}

func hasNonChineseLetters(s string) bool {
	han, latin := 0, 0
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			han++
		} else if unicode.IsLetter(r) {
			latin++
		}
	}
	return latin >= 3 && latin > han
}

// ocrCuesForAdSkip exports live/cached hard-subtitle OCR cues into Layer 3
// of our 4-layer Ad-Skip engine so unmarked hard-subtitle ads are caught too!
func (a *app) ocrCuesForAdSkip(vidKey string) []adSubCue {
	if a.ocrSub.videoKey != vidKey || len(a.ocrSub.cues) == 0 {
		return nil
	}
	out := make([]adSubCue, len(a.ocrSub.cues))
	for i, c := range a.ocrSub.cues {
		out[i] = adSubCue{Start: c.Start, End: c.End, Text: c.Text}
	}
	return out
}

// rgbaToImage converts a concrete *image.RGBA to image.Image without producing
// a Go typed-nil interface value when img is nil.
func rgbaToImage(img *image.RGBA) image.Image {
	if img == nil {
		return nil
	}
	return img
}

func decodeAnyImage(raw []byte) (image.Image, error) {
	img, _, err := image.Decode(bytes.NewReader(raw))
	return img, err
}

func cropVideoFrameRect(full image.Image, frame, root ui.Rect) image.Image {
	if full == nil || root.W <= 0 || root.H <= 0 || frame.W <= 0 || frame.H <= 0 {
		return full
	}
	b := full.Bounds()
	sx := float64(b.Dx()) / float64(root.W)
	sy := float64(b.Dy()) / float64(root.H)
	r := image.Rect(
		b.Min.X+int(math.Round(float64(frame.X-root.X)*sx)),
		b.Min.Y+int(math.Round(float64(frame.Y-root.Y)*sy)),
		b.Min.X+int(math.Round(float64(frame.X+frame.W-root.X)*sx)),
		b.Min.Y+int(math.Round(float64(frame.Y+frame.H-root.Y)*sy)),
	).Intersect(b)
	if r.Dx() < 64 || r.Dy() < 64 {
		return full
	}
	type subImager interface {
		SubImage(r image.Rectangle) image.Image
	}
	if si, ok := full.(subImager); ok {
		return si.SubImage(r)
	}
	return full
}

func scaleSubImage(src image.Image, rect image.Rectangle, factor float64) *image.RGBA {
	outW := max(16, int(math.Round(float64(rect.Dx())*factor)))
	outH := max(16, int(math.Round(float64(rect.Dy())*factor)))
	dst := image.NewRGBA(image.Rect(0, 0, outW, outH))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, rect, draw.Src, nil)
	return dst
}

// subtitleDetectSettingsSection exposes the Zero-AI subtitle detection controls
// inside Settings -> 播放与弹幕 so users can freely choose default mode.
func (a *app) subtitleDetectSettingsSection(c *ui.Context, group func(string, func()), row func(string, string, func()), seg func(string, string, string, []string, func(string))) {
	group("免 AI 智能字幕检测 2.0（官方直取 + 原生硬字幕 OCR）", func() {
		modes := []string{"平台官方字幕直取（默认）", "官方优先 + 自动硬字幕 OCR", "关闭自动检测"}
		row("字幕自动检测策略", "默认直取抖音/B站/YouTube/TikTok 平台官方字幕（0 CPU、0 延迟）；切为自动硬字幕 OCR 后将直读解码器纯净视频帧（避开控件/弹幕干扰），自适应追踪博主任意位置的自加字幕（零 AI 模型、完全离线免费）", func() {
			seg("sub-detect-mode", "字幕自动检测策略", subDetectModeLabel(a.subDetectMode), modes, func(v string) {
				switch v {
				case "官方优先 + 自动硬字幕 OCR":
					a.subDetectMode = subDetectAutoOCR
				case "关闭自动检测":
					a.subDetectMode = subDetectOff
				default:
					a.subDetectMode = subDetectOfficial
				}
				a.ocrSub.manualOff = false
				a.ocrSub.manualOn = false
				a.saveSettings()
			})
		})
		row("硬字幕 OCR 外语自动译中", "开启后，系统原生 OCR 识别出的英文/外语画面硬字幕将自动免费翻译为中文并同步展示双语", func() {
			if ui.Switch(c.Key("ocr-sub-translate"), &a.ocrSub.translateOn).Label(tl("硬字幕外语自动译中")).Changed() {
				if a.ocrSub.translateOn {
					a.scheduleOCRTranslation()
				}
				a.saveSettings()
			}
		})
	})
}
