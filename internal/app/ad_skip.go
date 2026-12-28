package app

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// 四层全场景智能跳过广告引擎：
// 1. 进度条章节识别（抖音 / B站 / YouTube，本地零延迟，支持自定义词库）
// 2. 弹幕 + 评论区「恰饭/空降雷达」（专治无进度条标记的口播植入广告）
// 3. 字幕 / AI 字幕口播广告扫描（识别带货/赞助话术段落）
// 4. 社区空降库联动（B站空降助手 + YouTube SponsorBlock）+ 本地手动标记与作者片头片尾记忆

const (
	adActionAuto   = "auto"   // 自动跳过（带 5 秒撤销胶囊）
	adActionPrompt = "prompt" // 弹出液态玻璃一键跳过胶囊
	adActionMark   = "mark"   // 仅在进度条高亮标色，不自动跳
)

type adSegKind string

const (
	adKindAd    adSegKind = "ad"
	adKindIntro adSegKind = "intro"
	adKindOutro adSegKind = "outro"
)

type adSegSource string

const (
	adSrcChapter   adSegSource = "chapter"
	adSrcDanmaku   adSegSource = "danmaku"
	adSrcComment   adSegSource = "comment"
	adSrcSubtitle  adSegSource = "subtitle"
	adSrcCommunity adSegSource = "community"
	adSrcManual    adSegSource = "manual"
)

type adConfidence int

const (
	adConfMedium adConfidence = 1
	adConfHigh   adConfidence = 2
)

type adSegment struct {
	ID         string
	Start, End time.Duration
	Kind       adSegKind
	Source     adSegSource
	Confidence adConfidence
	Label      string
	Reason     string
}

type adSkipRangeJSON struct {
	StartSec int    `json:"startSec"`
	EndSec   int    `json:"endSec"`
	Label    string `json:"label,omitempty"`
}

// adSkipConfig is persisted inside settings.json under "adSkip".
type adSkipConfig struct {
	Enabled        *bool                        `json:"enabled,omitempty"`        // nil or true = on
	LayerChapters  *bool                        `json:"layerChapters,omitempty"`  // nil or true = on
	LayerDanmaku   *bool                        `json:"layerDanmaku,omitempty"`   // nil or true = on
	LayerSubtitles *bool                        `json:"layerSubtitles,omitempty"` // nil or true = on
	LayerCommunity *bool                        `json:"layerCommunity,omitempty"` // nil or true = on
	SkipIntroOutro bool                         `json:"skipIntroOutro,omitempty"` // default false
	MarkedAction   string                       `json:"markedAction,omitempty"`   // "auto" (default), "prompt", "mark"
	UnmarkedAction string                       `json:"unmarkedAction,omitempty"` // "prompt" (default), "auto", "mark"
	CustomKeywords string                       `json:"customKeywords,omitempty"`
	StatsSkipped   int                          `json:"statsSkipped,omitempty"`
	StatsSavedSec  int                          `json:"statsSavedSec,omitempty"`
	UserMarked     map[string][]adSkipRangeJSON `json:"userMarked,omitempty"`
	AuthorIntroSec map[string]int               `json:"authorIntroSec,omitempty"`
	AuthorOutroSec map[string]int               `json:"authorOutroSec,omitempty"`
}

func (c adSkipConfig) isEnabled() bool        { return c.Enabled == nil || *c.Enabled }
func (c adSkipConfig) useChapters() bool      { return c.LayerChapters == nil || *c.LayerChapters }
func (c adSkipConfig) useDanmaku() bool       { return c.LayerDanmaku == nil || *c.LayerDanmaku }
func (c adSkipConfig) useSubtitles() bool     { return c.LayerSubtitles == nil || *c.LayerSubtitles }
func (c adSkipConfig) useCommunity() bool     { return c.LayerCommunity == nil || *c.LayerCommunity }
func (c adSkipConfig) markedPolicy() string   { return normalizeAdAction(c.MarkedAction, adActionAuto) }
func (c adSkipConfig) unmarkedPolicy() string { return normalizeAdAction(c.UnmarkedAction, adActionPrompt) }

func normalizeAdAction(v, def string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case adActionAuto:
		return adActionAuto
	case adActionPrompt:
		return adActionPrompt
	case adActionMark:
		return adActionMark
	default:
		return def
	}
}

func cloneAdSkipConfig(c adSkipConfig) adSkipConfig {
	out := c
	if c.Enabled != nil {
		v := *c.Enabled
		out.Enabled = &v
	}
	if c.LayerChapters != nil {
		v := *c.LayerChapters
		out.LayerChapters = &v
	}
	if c.LayerDanmaku != nil {
		v := *c.LayerDanmaku
		out.LayerDanmaku = &v
	}
	if c.LayerSubtitles != nil {
		v := *c.LayerSubtitles
		out.LayerSubtitles = &v
	}
	if c.LayerCommunity != nil {
		v := *c.LayerCommunity
		out.LayerCommunity = &v
	}
	if len(c.UserMarked) > 0 {
		out.UserMarked = make(map[string][]adSkipRangeJSON, len(c.UserMarked))
		for k, list := range c.UserMarked {
			out.UserMarked[k] = slices.Clone(list)
		}
	}
	if len(c.AuthorIntroSec) > 0 {
		out.AuthorIntroSec = maps.Clone(c.AuthorIntroSec)
	}
	if len(c.AuthorOutroSec) > 0 {
		out.AuthorOutroSec = maps.Clone(c.AuthorOutroSec)
	}
	return out
}

func eqAdSkipConfig(a, b adSkipConfig) bool {
	if a.isEnabled() != b.isEnabled() ||
		a.useChapters() != b.useChapters() ||
		a.useDanmaku() != b.useDanmaku() ||
		a.useSubtitles() != b.useSubtitles() ||
		a.useCommunity() != b.useCommunity() ||
		a.SkipIntroOutro != b.SkipIntroOutro ||
		a.markedPolicy() != b.markedPolicy() ||
		a.unmarkedPolicy() != b.unmarkedPolicy() ||
		strings.TrimSpace(a.CustomKeywords) != strings.TrimSpace(b.CustomKeywords) ||
		a.StatsSkipped != b.StatsSkipped ||
		a.StatsSavedSec != b.StatsSavedSec ||
		!maps.Equal(a.AuthorIntroSec, b.AuthorIntroSec) ||
		!maps.Equal(a.AuthorOutroSec, b.AuthorOutroSec) {
		return false
	}
	if len(a.UserMarked) != len(b.UserMarked) {
		return false
	}
	for k, va := range a.UserMarked {
		vb, ok := b.UserMarked[k]
		if !ok || !slices.Equal(va, vb) {
			return false
		}
	}
	return true
}

func boolPtrVal(v bool) *bool { return &v }

type adSkipUndo struct {
	videoID string
	back    time.Duration
	saved   time.Duration
	label   string
	until   time.Time
}

// adSkipState holds both persisted settings and live per-video detection cache.
type adSkipState struct {
	cfg       adSkipConfig
	configGen uint64

	// Cached analysis for the currently active video.
	videoKey   string
	cacheSig   string
	segs       []adSegment
	done       map[string]bool
	offer      *adSegment
	undo       adSkipUndo
	hovered    bool
	menuOpen   bool
	kwBox      ui.Handle
	reveal     bool
	markVid    string
	markStart  time.Duration
	hasMark    bool
	lastStepID string
}

// adDanmakuItem is a platform-neutral danmaku item fed to Layer 2 radar.
type adDanmakuItem struct {
	At   time.Duration
	Text string
}

// adSubCue is a platform-neutral subtitle cue fed to Layer 3 scanner.
type adSubCue struct {
	Start, End time.Duration
	Text       string
}

// adDetectInput gathers all available signals for a playing video.
type adDetectInput struct {
	VideoID   string
	AuthorKey string
	Duration  time.Duration
	Chapters  []chapterItem
	Danmaku   []adDanmakuItem
	Comments  []string
	Subtitles []adSubCue
}

var (
	defaultChapterAdKeywords = []string{
		"广告", "恰饭", "商单", "商务", "推广", "赞助", "金主", "甲方", "带货",
		"中场休息", "中场广告", "中场时间", "课间休息", "休息一下", "中插", "插播",
		"好物推荐", "产品推荐", "产品介绍", "种草", "福利", "抽奖", "优惠券",
		"团购", "植入", "硬广", "软广", "特约", "冠名", "特别鸣谢", "百亿补贴",
		"转转", "找靓机", "得物", "官方验",
		"sponsor", "sponsored", "advertisement", "paid promotion", "promo",
		"promotion", "ad read", "brand deal", "commercial", "intermission",
	}
	defaultChapterIntroKeywords = []string{
		"片头", "开场", "前情回顾", "片头曲", "intro", "opening",
	}
	defaultChapterOutroKeywords = []string{
		"片尾", "结尾", "片尾曲", "下期预告", "求三连", "鸣谢", "outro", "ending",
	}
	danmakuAdTriggers = []string{
		"恰饭", "金主", "甲方", "广告", "广子", "接广", "打广告", "硬广", "软广", "商单",
		"赞助", "带货", "推广", "空降", "跳过", "省流", "防不胜防",
		"猝不及防", "丝滑转场", "转场太丝滑", "打钱", "感谢转转", "转转", "找靓机",
		"得物", "百亿补贴", "官方验", "报销", "sponsor",
	}
	danmakuReturnTriggers = []string{
		"正片", "回来了", "广告结束", "空降成功", "感谢指挥部", "指挥部", "落地", "安全着陆",
	}
	subtitleStrongSponsor = []string{
		"本期视频由", "本视频由", "本期由", "感谢金主", "感谢甲方", "感谢品牌", "赞助播出",
		"今天给大家推荐", "给大家安利一款", "安利一个好物", "商务合作",
		"转转上买", "转转官方验", "转转有几千名", "质检工程师", "找靓机", "得物app",
		"上转转", "来转转", "转转二手", "官方质检", "官方验机",
		"sponsored by", "this video is sponsored", "brought to you by",
		"thanks to our sponsor", "partnered with",
	}
	subtitleCommerceCTA = []string{
		"点击下方链接", "左下角链接", "点开左下角", "评论区置顶", "置顶链接", "置顶评论",
		"小黄车", "官方旗舰店", "领券", "优惠券", "专属优惠", "专属折扣",
		"下单立减", "立减", "扫码领取", "粉丝专属", "限量福利", "福利价",
		"买二手", "更划算", "比新款便宜", "便宜了接近", "查的清清楚楚", "查得清清楚楚",
		"七天无理由", "一年质保", "正品保障", "百亿补贴", "免费上门", "顺丰包邮",
		"转转", "二手手机", "质检报告",
		"promo code", "discount code", "use code", "link in the description",
		"link below", "check out the link", "get a discount",
	}
	reTimeRange = regexp.MustCompile(`(\d{1,2})\s*[:：分]\s*(\d{1,2})\s*秒?\s*(?:[-~～—–到至])\s*(\d{1,2})\s*[:：分]\s*(\d{1,2})\s*秒?`)
	reTimePoint = regexp.MustCompile(`(?:(\d{1,2})\s*[:：]\s*(\d{1,2})(?:\s*[:：]\s*(\d{1,2}))?|(\d{1,2})\s*分\s*(\d{1,2})\s*秒?)`)
)

func splitCustomKeywords(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == ';' || r == '；' || r == '\n' || r == '\t' || r == ' '
	})
	var out []string
	for _, f := range fields {
		s := strings.ToLower(strings.TrimSpace(f))
		if len([]rune(s)) >= 2 || s == "ad" || s == "op" || s == "ed" {
			out = append(out, s)
		}
	}
	return out
}

func containsAnyLower(low string, keywords []string) (string, bool) {
	for _, kw := range keywords {
		if kw != "" && strings.Contains(low, kw) {
			return kw, true
		}
	}
	return "", false
}

func matchExactTokenWord(low, word string) bool {
	if low == word {
		return true
	}
	for _, tok := range strings.FieldsFunc(low, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}) {
		if tok == word {
			return true
		}
	}
	return false
}

// detectAllAdSegments runs all enabled detection layers and merges/deduplicates segments.
func detectAllAdSegments(cfg adSkipConfig, in adDetectInput) []adSegment {
	if !cfg.isEnabled() || in.Duration <= 15*time.Second {
		return nil
	}
	var all []adSegment
	custom := splitCustomKeywords(cfg.CustomKeywords)

	// Layer 1: Progress-bar chapters (marked ads + optional intro/outro).
	if cfg.useChapters() && len(in.Chapters) > 0 {
		all = append(all, detectChapterAds(in.Chapters, in.Duration, cfg.SkipIntroOutro, custom)...)
	}

	// Layer 2: Danmaku & Comment crowd radar (unmarked ads).
	if cfg.useDanmaku() && (len(in.Danmaku) > 0 || len(in.Comments) > 0) {
		all = append(all, detectDanmakuAndCommentAds(in.Danmaku, in.Comments, in.Chapters, in.Duration, custom)...)
	}

	// Layer 3: Subtitle / AI-subtitle / OCR oral sponsor scan (unmarked ads).
	if cfg.useSubtitles() && len(in.Subtitles) > 0 {
		all = append(all, detectSubtitleAds(in.Subtitles, in.Chapters, in.Duration, custom)...)
	}

	// Layer 4 (local): User manually marked segments + per-author intro/outro memory.
	if in.VideoID != "" {
		for i, r := range cfg.UserMarked[in.VideoID] {
			st := time.Duration(r.StartSec) * time.Second
			en := time.Duration(r.EndSec) * time.Second
			if st >= 0 && en > st+2*time.Second && st < in.Duration {
				en = min(en, in.Duration)
				lbl := strings.TrimSpace(r.Label)
				if lbl == "" {
					lbl = "已标记广告"
				}
				all = append(all, adSegment{
					ID:         fmt.Sprintf("manual:%s:%d:%d-%d", in.VideoID, i, r.StartSec, r.EndSec),
					Start:      st,
					End:        en,
					Kind:       adKindAd,
					Source:     adSrcManual,
					Confidence: adConfHigh,
					Label:      lbl,
					Reason:     "手动标记",
				})
			}
		}
	}
	if cfg.SkipIntroOutro && in.AuthorKey != "" {
		if introSec := cfg.AuthorIntroSec[in.AuthorKey]; introSec >= 3 && time.Duration(introSec)*time.Second < in.Duration/2 {
			all = append(all, adSegment{
				ID:         fmt.Sprintf("author-intro:%s:%d", in.AuthorKey, introSec),
				Start:      0,
				End:        time.Duration(introSec) * time.Second,
				Kind:       adKindIntro,
				Source:     adSrcManual,
				Confidence: adConfHigh,
				Label:      fmt.Sprintf("作者片头 (%ds)", introSec),
				Reason:     "作者记忆",
			})
		}
		if outroSec := cfg.AuthorOutroSec[in.AuthorKey]; outroSec >= 3 && time.Duration(outroSec)*time.Second < in.Duration/2 {
			st := in.Duration - time.Duration(outroSec)*time.Second
			all = append(all, adSegment{
				ID:         fmt.Sprintf("author-outro:%s:%d", in.AuthorKey, outroSec),
				Start:      st,
				End:        in.Duration,
				Kind:       adKindOutro,
				Source:     adSrcManual,
				Confidence: adConfHigh,
				Label:      fmt.Sprintf("作者片尾 (%ds)", outroSec),
				Reason:     "作者记忆",
			})
		}
	}

	return mergeAdSegments(all, in.Duration)
}

// detectChapterAds classifies marked chapters on the progress bar.
func detectChapterAds(chapters []chapterItem, dur time.Duration, skipIntroOutro bool, custom []string) []adSegment {
	var out []adSegment
	for i, ch := range chapters {
		start := max(0, ch.at)
		if start >= dur {
			continue
		}
		end := dur
		if i+1 < len(chapters) && chapters[i+1].at > start {
			end = min(dur, chapters[i+1].at)
		}
		span := end - start
		if span < 3*time.Second || float64(span) > float64(dur)*0.75 {
			continue
		}
		title := strings.Join(strings.Fields(ch.title), " ")
		low := strings.ToLower(title)
		if low == "" {
			continue
		}

		// Check ad keywords (built-in + custom + standalone "ad").
		if _, hit := containsAnyLower(low, defaultChapterAdKeywords); hit || matchExactTokenWord(low, "ad") || hasCustomMatch(low, custom) {
			out = append(out, adSegment{
				ID:         fmt.Sprintf("ch-ad:%d-%d", start/time.Second, end/time.Second),
				Start:      start,
				End:        end,
				Kind:       adKindAd,
				Source:     adSrcChapter,
				Confidence: adConfHigh,
				Label:      "章节广告：" + truncateChapterTitle(title, 12),
				Reason:     "进度条章节标记",
			})
			continue
		}

		if !skipIntroOutro {
			continue
		}
		// Intro near beginning.
		if start <= 3*time.Minute && end <= 4*time.Minute && float64(span) <= float64(dur)*0.35 {
			if _, hit := containsAnyLower(low, defaultChapterIntroKeywords); hit || matchExactTokenWord(low, "op") {
				out = append(out, adSegment{
					ID:         fmt.Sprintf("ch-intro:%d-%d", start/time.Second, end/time.Second),
					Start:      start,
					End:        end,
					Kind:       adKindIntro,
					Source:     adSrcChapter,
					Confidence: adConfHigh,
					Label:      "片头：" + truncateChapterTitle(title, 10),
					Reason:     "进度条章节标记",
				})
				continue
			}
		}
		// Outro near end.
		if float64(start) >= float64(dur)*0.60 && float64(span) <= float64(dur)*0.35 {
			if _, hit := containsAnyLower(low, defaultChapterOutroKeywords); hit || matchExactTokenWord(low, "ed") {
				out = append(out, adSegment{
					ID:         fmt.Sprintf("ch-outro:%d-%d", start/time.Second, end/time.Second),
					Start:      start,
					End:        end,
					Kind:       adKindOutro,
					Source:     adSrcChapter,
					Confidence: adConfHigh,
					Label:      "片尾：" + truncateChapterTitle(title, 10),
					Reason:     "进度条章节标记",
				})
			}
		}
	}
	return out
}

func hasCustomMatch(low string, custom []string) bool {
	for _, kw := range custom {
		if len(kw) <= 2 && kw[0] >= 'a' && kw[0] <= 'z' {
			if matchExactTokenWord(low, kw) {
				return true
			}
		} else if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func parseClockDuration(m1, s1 string) (time.Duration, bool) {
	minVal, err1 := strconv.Atoi(m1)
	secVal, err2 := strconv.Atoi(s1)
	if err1 != nil || err2 != nil || secVal >= 60 || minVal < 0 || secVal < 0 {
		return 0, false
	}
	return time.Duration(minVal)*time.Minute + time.Duration(secVal)*time.Second, true
}

func extractTimePoints(text string, dur time.Duration) []time.Duration {
	matches := reTimePoint.FindAllStringSubmatch(text, 4)
	var out []time.Duration
	for _, m := range matches {
		var d time.Duration
		var ok bool
		if m[1] != "" && m[2] != "" {
			if m[3] != "" {
				h, e1 := strconv.Atoi(m[1])
				mi, e2 := strconv.Atoi(m[2])
				sc, e3 := strconv.Atoi(m[3])
				if e1 == nil && e2 == nil && e3 == nil && mi < 60 && sc < 60 {
					d, ok = time.Duration(h)*time.Hour+time.Duration(mi)*time.Minute+time.Duration(sc)*time.Second, true
				}
			} else {
				d, ok = parseClockDuration(m[1], m[2])
			}
		} else if m[4] != "" && m[5] != "" {
			d, ok = parseClockDuration(m[4], m[5])
		}
		if ok && d > 0 && d <= dur {
			out = append(out, d)
		}
	}
	return out
}

// detectDanmakuAndCommentAds mines unmarked sponsorship intervals from danmaku
// density spikes, viewer jump timecodes ("空降 02:35"), and top comments.
func detectDanmakuAndCommentAds(danmaku []adDanmakuItem, comments []string, chapters []chapterItem, dur time.Duration, custom []string) []adSegment {
	var out []adSegment

	// 1) Explicit ranges in comments or danmaku (e.g. "01:20-02:15 广告/恰饭").
	scanExplicitRange := func(text string, src adSegSource) {
		low := strings.ToLower(text)
		_, isAd := containsAnyLower(low, danmakuAdTriggers)
		if !isAd {
			isAd = hasCustomMatch(low, custom)
		}
		if !isAd {
			return
		}
		for _, m := range reTimeRange.FindAllStringSubmatch(text, 2) {
			st, ok1 := parseClockDuration(m[1], m[2])
			en, ok2 := parseClockDuration(m[3], m[4])
			if ok1 && ok2 && en > st+10*time.Second && en-st <= 6*time.Minute && en <= dur {
				lbl := "评论空降识别"
				reason := "评论时间轴"
				if src == adSrcDanmaku {
					lbl = "弹幕空降识别"
					reason = "弹幕时间区间"
				}
				out = append(out, adSegment{
					ID:         fmt.Sprintf("%s-rng:%d-%d", src, st/time.Second, en/time.Second),
					Start:      st,
					End:        en,
					Kind:       adKindAd,
					Source:     src,
					Confidence: adConfHigh,
					Label:      lbl,
					Reason:     reason,
				})
			}
		}
	}

	type jumpVote struct {
		from time.Duration
		to   time.Duration
	}
	var jumpVotes []jumpVote

	// Collect comment ranges and standalone jump targets (for cross-validation).
	commentJumpTargets := make([]time.Duration, 0, 4)
	for _, cm := range comments {
		scanExplicitRange(cm, adSrcComment)
		low := strings.ToLower(cm)
		if strings.Contains(low, "空降") || strings.Contains(low, "广告结束") || strings.Contains(low, "正片") || strings.Contains(low, "跳过广告") || strings.Contains(low, "拉到") {
			commentJumpTargets = append(commentJumpTargets, extractTimePoints(cm, dur)...)
		}
	}

	// Scan danmaku for triggers, jump timecodes, and return signals.
	var triggerTimes []time.Duration
	var returnTimes []time.Duration
	for _, dm := range danmaku {
		if dm.At < 0 || dm.At >= dur {
			continue
		}
		scanExplicitRange(dm.Text, adSrcDanmaku)
		low := strings.ToLower(dm.Text)
		_, isAd := containsAnyLower(low, danmakuAdTriggers)
		if !isAd {
			isAd = hasCustomMatch(low, custom)
		}
		if isAd {
			triggerTimes = append(triggerTimes, dm.At)
			for _, target := range extractTimePoints(dm.Text, dur) {
				if delta := target - dm.At; delta >= 15*time.Second && delta <= 4*time.Minute {
					jumpVotes = append(jumpVotes, jumpVote{from: dm.At, to: target})
				}
			}
		}
		if _, isRet := containsAnyLower(low, danmakuReturnTriggers); isRet {
			returnTimes = append(returnTimes, dm.At)
		}
	}

	// 2) Cluster danmaku jump votes ("空降 02:35" posted right when ad starts).
	if len(jumpVotes) > 0 {
		sort.Slice(jumpVotes, func(i, j int) bool { return jumpVotes[i].to < jumpVotes[j].to })
		for i := 0; i < len(jumpVotes); {
			j := i + 1
			for j < len(jumpVotes) && jumpVotes[j].to-jumpVotes[i].to <= 6*time.Second {
				j++
			}
			cluster := jumpVotes[i:j]
			minFrom := cluster[0].from
			var sumTo time.Duration
			for _, v := range cluster {
				if v.from < minFrom {
					minFrom = v.from
				}
				sumTo += v.to
			}
			avgTo := sumTo / time.Duration(len(cluster))
			if avgTo > minFrom+12*time.Second && avgTo-minFrom <= 4*time.Minute {
				// Boost to high confidence if >=2 danmaku agree OR a comment agrees on landing target.
				conf := adConfMedium
				if len(cluster) >= 2 {
					conf = adConfHigh
				} else {
					for _, ct := range commentJumpTargets {
						if absDuration(ct-avgTo) <= 6*time.Second {
							conf = adConfHigh
							break
						}
					}
				}
				out = append(out, adSegment{
					ID:         fmt.Sprintf("dm-jump:%d-%d", minFrom/time.Second, avgTo/time.Second),
					Start:      minFrom,
					End:        min(dur, avgTo),
					Kind:       adKindAd,
					Source:     adSrcDanmaku,
					Confidence: conf,
					Label:      "弹幕空降识别",
					Reason:     fmt.Sprintf("%d 条弹幕空降坐标", len(cluster)),
				})
			}
			i = j
		}
	}

	// 3) Danmaku density spike detector (even when nobody typed mm:ss).
	if len(triggerTimes) >= 2 {
		sort.Slice(triggerTimes, func(i, j int) bool { return triggerTimes[i] < triggerTimes[j] })
		sort.Slice(returnTimes, func(i, j int) bool { return returnTimes[i] < returnTimes[j] })
		const window = 15 * time.Second
		for i := 0; i < len(triggerTimes); {
			j := i
			for j < len(triggerTimes) && triggerTimes[j]-triggerTimes[i] <= window {
				j++
			}
			burst := j - i
			if burst >= 2 {
				start := triggerTimes[i]
				// Expand end of burst cluster.
				lastTrigger := triggerTimes[j-1]
				for j < len(triggerTimes) && triggerTimes[j]-lastTrigger <= 15*time.Second {
					lastTrigger = triggerTimes[j]
					j++
				}
				totalHits := j - i
				// Require >=3 hits unless it falls inside a distinct video chapter (cross-layer corroboration!).
				encStart, encEnd, hasEnc := enclosingChapterBounds(chapters, start, dur)
				if totalHits < 3 && !hasEnc {
					i = j
					continue
				}
				end := time.Duration(0)
				conf := adConfMedium
				reason := fmt.Sprintf("弹幕恰饭热度 (%d条)", totalHits)

				// If danmaku ad burst sits cleanly inside a marked chapter (even with a euphemism
				// title like "休息一下"/"小插曲"), snap to exact chapter bounds & elevate confidence!
				if hasEnc && totalHits >= 2 {
					start = encStart
					end = encEnd
					conf = adConfHigh
					reason = fmt.Sprintf("章节+弹幕双重确认 (%d条)", totalHits)
				}

				// Prefer comment landing target right after start.
				if end == 0 {
					for _, ct := range commentJumpTargets {
						if ct >= start+15*time.Second && ct <= start+3*time.Minute+30*time.Second {
							end = ct
							conf = adConfHigh
							reason = "弹幕触发 + 评论空降坐标"
							break
						}
					}
				}
				// Next prefer explicit "正片/回来了" danmaku cluster.
				if end == 0 {
					for _, rt := range returnTimes {
						if rt >= start+15*time.Second && rt <= start+3*time.Minute+30*time.Second {
							end = rt
							reason = "弹幕恰饭起止识别"
							break
						}
					}
				}
				// Next prefer upcoming chapter boundary if within typical sponsor span.
				if end == 0 {
					for _, ch := range chapters {
						if ch.at >= start+15*time.Second && ch.at <= start+2*time.Minute+30*time.Second {
							end = ch.at
							break
						}
					}
				}
				// Fallback estimate: cover the burst + typical 40s sponsor read.
				if end == 0 {
					end = max(lastTrigger+8*time.Second, start+40*time.Second)
				}
				end = min(dur-time.Second, end)
				if end > start+10*time.Second && float64(end-start) < float64(dur)*0.65 {
					out = append(out, adSegment{
						ID:         fmt.Sprintf("dm-spike:%d-%d", start/time.Second, end/time.Second),
						Start:      start,
						End:        end,
						Kind:       adKindAd,
						Source:     adSrcDanmaku,
						Confidence: conf,
						Label:      "疑似恰饭 · 弹幕识别",
						Reason:     reason,
					})
				}
				i = j
				continue
			}
			i++
		}
	}
	return out
}

// enclosingChapterBounds returns the [start, end] bounds of a non-opening chapter
// containing at when its span looks like a plausible ad/intermission break.
func enclosingChapterBounds(chapters []chapterItem, at, dur time.Duration) (start, end time.Duration, ok bool) {
	if len(chapters) < 2 || dur <= 0 {
		return 0, 0, false
	}
	for i, ch := range chapters {
		st := max(0, ch.at)
		en := dur
		if i+1 < len(chapters) && chapters[i+1].at > st {
			en = min(dur, chapters[i+1].at)
		}
		if at >= st && at < en {
			span := en - st
			// Only snap to chapters that are plausibly an ad segment (10s..4m, <= 55% of video,
			// and either not the opening chapter or has an explicit later chapter).
			if st >= 10*time.Second && span >= 10*time.Second && span <= 4*time.Minute && float64(span) <= float64(dur)*0.55 {
				return st, en, true
			}
			return 0, 0, false
		}
	}
	return 0, 0, false
}

// detectSubtitleAds scans CC / AI / OCR subtitle cues for consecutive oral sponsor pitches.
func detectSubtitleAds(cues []adSubCue, chapters []chapterItem, dur time.Duration, custom []string) []adSegment {
	type hitCue struct {
		start, end time.Duration
		strong     bool
	}
	var hits []hitCue
	for _, cue := range cues {
		low := strings.ToLower(strings.TrimSpace(cue.Text))
		if low == "" {
			continue
		}
		_, strong := containsAnyLower(low, subtitleStrongSponsor)
		_, cta := containsAnyLower(low, subtitleCommerceCTA)
		cust := hasCustomMatch(low, custom)
		if strong || cta || cust {
			hits = append(hits, hitCue{start: max(0, cue.Start), end: min(dur, cue.End), strong: strong || cust})
		}
	}
	if len(hits) < 2 {
		return nil
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].start < hits[j].start })
	var out []adSegment
	for i := 0; i < len(hits); {
		st, en := hits[i].start, hits[i].end
		strongCount := 0
		if hits[i].strong {
			strongCount = 1
		}
		j := i + 1
		for j < len(hits) && hits[j].start-en <= 22*time.Second {
			if hits[j].end > en {
				en = hits[j].end
			}
			if hits[j].strong {
				strongCount++
			}
			j++
		}
		count := j - i
		span := en - st
		if count >= 2 && (strongCount >= 1 || count >= 3) && span >= 5*time.Second && span <= 4*time.Minute+30*time.Second && float64(span) < float64(dur)*0.65 {
			conf := adConfMedium
			reason := fmt.Sprintf("命中 %d 句带货/赞助口播", count)
			// Snap to enclosing chapter bounds when OCR/subtitle pitch aligns with a marked chapter!
			if encSt, encEn, ok := enclosingChapterBounds(chapters, st, dur); ok {
				st, en = encSt, encEn
				conf = adConfHigh
				reason = fmt.Sprintf("章节+字幕双重确认 (%d句)", count)
			}
			out = append(out, adSegment{
				ID:         fmt.Sprintf("sub-ad:%d-%d", st/time.Second, en/time.Second),
				Start:      st,
				End:        en,
				Kind:       adKindAd,
				Source:     adSrcSubtitle,
				Confidence: conf,
				Label:      "口播广告 · 字幕识别",
				Reason:     reason,
			})
		}
		i = j
	}
	return out
}

func mergeAdSegments(segs []adSegment, dur time.Duration) []adSegment {
	if len(segs) == 0 {
		return nil
	}
	sort.Slice(segs, func(i, j int) bool {
		if segs[i].Start != segs[j].Start {
			return segs[i].Start < segs[j].Start
		}
		return segs[i].Confidence > segs[j].Confidence
	})
	var out []adSegment
	for _, sg := range segs {
		sg.Start = max(0, sg.Start)
		sg.End = min(dur, sg.End)
		if sg.End-sg.Start < 3*time.Second {
			continue
		}
		if len(out) > 0 {
			last := &out[len(out)-1]
			if sg.Start <= last.End+2*time.Second && sg.Kind == last.Kind {
				if sg.End > last.End {
					last.End = sg.End
				}
				// Cross-layer corroboration: two independent layers (e.g. danmaku + subtitle)
				// flagging the same interval elevate confidence to High for automatic skip!
				if sg.Source != last.Source && last.Confidence < adConfHigh {
					last.Confidence = adConfHigh
					last.Label = "多维确认广告"
					last.Reason = adSourceBadge(last.Source) + "+" + adSourceBadge(sg.Source) + "交叉确认"
				} else if sg.Confidence > last.Confidence {
					last.Confidence = sg.Confidence
					last.Source = sg.Source
					last.Label = sg.Label
					last.Reason = sg.Reason
				}
				continue
			}
		}
		out = append(out, sg)
	}
	return out
}

// policyFor returns the effective action ("auto", "prompt", or "mark") for seg.
func (cfg adSkipConfig) policyFor(seg adSegment) string {
	if !cfg.isEnabled() {
		return adActionMark
	}
	if seg.Confidence >= adConfHigh {
		return cfg.markedPolicy()
	}
	return cfg.unmarkedPolicy()
}

func (s *adSkipState) markDone(id string) {
	if s.done == nil {
		s.done = map[string]bool{}
	}
	s.done[id] = true
}

func (s *adSkipState) seekedTo(t time.Duration) {
	for _, sg := range s.segs {
		if t >= sg.Start && t < sg.End {
			s.markDone(sg.ID)
		}
	}
}

func (a *app) recordAdSkipStat(saved time.Duration) {
	sec := int(saved.Round(time.Second) / time.Second)
	if sec < 1 {
		sec = 1
	}
	a.adSkip.cfg.StatsSkipped++
	a.adSkip.cfg.StatsSavedSec += sec
}

func (a *app) addManualAdMark(videoID string, start, end time.Duration) {
	if videoID == "" || end <= start+2*time.Second {
		return
	}
	if a.adSkip.cfg.UserMarked == nil {
		a.adSkip.cfg.UserMarked = map[string][]adSkipRangeJSON{}
	}
	// Cap total stored videos at 200 to keep settings.json compact.
	if len(a.adSkip.cfg.UserMarked) >= 200 {
		for k := range a.adSkip.cfg.UserMarked {
			if k != videoID {
				delete(a.adSkip.cfg.UserMarked, k)
				break
			}
		}
	}
	entry := adSkipRangeJSON{
		StartSec: int(start / time.Second),
		EndSec:   int(end / time.Second),
		Label:    "手动标记广告",
	}
	a.adSkip.cfg.UserMarked[videoID] = append(a.adSkip.cfg.UserMarked[videoID], entry)
	a.adSkip.configGen++
	a.saveSettings()
}

func (a *app) setAuthorIntroOutro(authorKey string, introSec, outroSec int) {
	if authorKey == "" {
		return
	}
	if introSec >= 0 {
		if a.adSkip.cfg.AuthorIntroSec == nil {
			a.adSkip.cfg.AuthorIntroSec = map[string]int{}
		}
		if introSec == 0 {
			delete(a.adSkip.cfg.AuthorIntroSec, authorKey)
		} else {
			a.adSkip.cfg.AuthorIntroSec[authorKey] = introSec
		}
	}
	if outroSec >= 0 {
		if a.adSkip.cfg.AuthorOutroSec == nil {
			a.adSkip.cfg.AuthorOutroSec = map[string]int{}
		}
		if outroSec == 0 {
			delete(a.adSkip.cfg.AuthorOutroSec, authorKey)
		} else {
			a.adSkip.cfg.AuthorOutroSec[authorKey] = outroSec
		}
	}
	a.adSkip.configGen++
	a.saveSettings()
}

func formatAdSavedDuration(totalSec int) string {
	if totalSec <= 0 {
		return "0 秒"
	}
	if totalSec < 60 {
		return fmt.Sprintf("%d 秒", totalSec)
	}
	mins := totalSec / 60
	secs := totalSec % 60
	if mins < 60 {
		if secs == 0 {
			return fmt.Sprintf("%d 分钟", mins)
		}
		return fmt.Sprintf("%d 分 %d 秒", mins, secs)
	}
	hrs := mins / 60
	mins %= 60
	return fmt.Sprintf("%d 小时 %d 分", hrs, mins)
}

func adSegmentColor(seg adSegment) ui.Color {
	switch seg.Kind {
	case adKindIntro, adKindOutro:
		return ui.Hex("#a855f7") // 紫色：片头/片尾
	default:
		if seg.Confidence >= adConfHigh {
			return ui.Hex("#f59e0b") // 琥珀金：高置信度广告/恰饭
		}
		return ui.Hex("#22d3ee") // 霓虹青：弹幕/字幕疑似广告
	}
}

func adSourceBadge(src adSegSource) string {
	switch src {
	case adSrcChapter:
		return "章节"
	case adSrcDanmaku:
		return "弹幕"
	case adSrcComment:
		return "评论"
	case adSrcSubtitle:
		return "字幕"
	case adSrcCommunity:
		return "社区"
	case adSrcManual:
		return "自标"
	default:
		return "广告"
	}
}

// adSkipSettingsSection renders the unified Ad-Skip Control Center inside Settings -> 播放.
func (a *app) adSkipSettingsSection(c *ui.Context, group func(string, func()), row func(string, string, func()), seg func(string, string, string, []string, func(string))) {
	cfg := &a.adSkip.cfg
	if top := ui.Box(c.Key("adskip-settings-top")); a.adSkip.reveal {
		top.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
		a.adSkip.reveal = false
	}
	statLine := fmt.Sprintf("累计已跳过 %d 次广告 · 共为你节省 %s", cfg.StatsSkipped, formatAdSavedDuration(cfg.StatsSavedSec))
	group("全场景智能跳过广告（支持进度条有标记 + 无标记口播恰饭）", func() {
		row("启用全场景智能跳过广告", statLine+"；支持抖音、B站、YouTube 等平台，所有检测层与跳过策略均可自由选择", func() {
			on := cfg.isEnabled()
			if ui.Switch(c.Key("adskip-enabled"), &on).Label(tl("启用智能跳过广告")).Changed() {
				cfg.Enabled = boolPtrVal(on)
				a.adSkip.configGen++
				a.saveSettings()
			}
		})
		if !cfg.isEnabled() {
			return
		}

		actionLabels := []string{"自动跳过", "弹窗一键跳", "仅进度条标色"}
		actionFromLabel := func(lbl string) string {
			switch lbl {
			case "自动跳过":
				return adActionAuto
			case "仅进度条标色":
				return adActionMark
			default:
				return adActionPrompt
			}
		}
		labelFromAction := func(act string) string {
			switch act {
			case adActionAuto:
				return "自动跳过"
			case adActionMark:
				return "仅进度条标色"
			default:
				return "弹窗一键跳"
			}
		}

		row("有标记广告处理策略", "进度条章节广告、社区空降库、手动标记与双端确认空降坐标的处理方式（自动跳过带 5 秒撤销）", func() {
			seg("adskip-marked-policy", "有标记广告处理方式", labelFromAction(cfg.markedPolicy()), actionLabels, func(v string) {
				cfg.MarkedAction = actionFromLabel(v)
				a.adSkip.configGen++
				a.saveSettings()
			})
		})
		row("无标记疑似广告策略", "博主未在进度条标记时，由弹幕热度与字幕口播识别出的疑似恰饭段（默认弹窗防误跳，也可改为自动跳）", func() {
			seg("adskip-unmarked-policy", "无标记广告处理方式", labelFromAction(cfg.unmarkedPolicy()), actionLabels, func(v string) {
				cfg.UnmarkedAction = actionFromLabel(v)
				a.adSkip.configGen++
				a.saveSettings()
			})
		})

		row("第 1 层 · 进度条章节识别", "本地零延迟识别进度条章节里的广告/推广/恰饭/赞助/福利标记（抖音、B站、YouTube）", func() {
			on := cfg.useChapters()
			if ui.Switch(c.Key("adskip-l1"), &on).Label(tl("进度条章节广告识别")).Changed() {
				cfg.LayerChapters = boolPtrVal(on)
				a.adSkip.configGen++
				a.saveSettings()
			}
		})
		row("第 2 层 · 弹幕与评论区空降雷达", "专治无进度条标记的口播恰饭：实时分析「感谢金主/恰饭/广告/空降 02:35」弹幕与热评时间轴", func() {
			on := cfg.useDanmaku()
			if ui.Switch(c.Key("adskip-l2"), &on).Label(tl("弹幕与评论区空降雷达")).Changed() {
				cfg.LayerDanmaku = boolPtrVal(on)
				a.adSkip.configGen++
				a.saveSettings()
			}
		})
		row("第 3 层 · 字幕 / AI 字幕口播扫描", "识别视频 CC 字幕或 AI 字幕中的赞助/带货话术（如「点击下方链接」「官方旗舰店」「sponsored by」）", func() {
			on := cfg.useSubtitles()
			if ui.Switch(c.Key("adskip-l3"), &on).Label(tl("字幕口播广告识别")).Changed() {
				cfg.LayerSubtitles = boolPtrVal(on)
				a.adSkip.configGen++
				a.saveSettings()
			}
		})
		row("第 4 层 · 社区空降库联动", "一键打通 B 站空降助手（BiliSponsorBlock）与 YouTube SponsorBlock 社区数据库", func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				on := cfg.useCommunity()
				if ui.Switch(c.Key("adskip-l4"), &on).Label(tl("社区空降库联动")).Changed() {
					cfg.LayerCommunity = boolPtrVal(on)
					a.adSkip.configGen++
					a.saveSettings()
				}
				if !a.sponsor.ready() {
					if ui.Button(c.Key("adskip-bili-preset"), tl("一键启用 B站空降预设")).Clicked() {
						a.sponsor.on = true
						if strings.TrimSpace(a.sponsor.server) == "" {
							a.sponsor.server = "https://bsbsb.top"
						}
						a.saveSettings()
						a.toast = "已启用 B 站空降助手（bsbsb.top），可在 B 站专属设置中细调分类"
					}
				}
			})
		})
		row("跳过片头与片尾", "同时识别并跳过进度条标注的片头/片尾章节，以及按作者记忆的固定片头/片尾时长", func() {
			if ui.Switch(c.Key("adskip-intro-outro"), &cfg.SkipIntroOutro).Label(tl("跳过片头与片尾")).Changed() {
				a.adSkip.configGen++
				a.saveSettings()
			}
		})
		row("自定义广告关键词", "输入额外要识别的广告词或品牌名（用逗号或空格分隔），立即应用于章节/弹幕/字幕识别", func() {
			ui.Row(c.Key("adskip-kw-wrap")).Width(240).Height(32).PaddingX(10).Radius(8).AlignItems(ui.Center).
				Background(pal.searchTint).Border(1, onOff(c.Focused(a.adSkip.kwBox), pal.focusBorder, pal.searchBorder)).Children(func() {
				if ui.TextInputBase(c.Key("adskip-kw-input"), &cfg.CustomKeywords).Bind(&a.adSkip.kwBox).Grow(1).
					Placeholder("如：某品牌,转转,得物,抽奖").FontSize(12.5).Label(tl("自定义广告关键词")).Changed() {
					a.adSkip.configGen++
				}
			})
		})
		if cfg.StatsSkipped > 0 || len(cfg.UserMarked) > 0 {
			row("清理统计与手动标记", fmt.Sprintf("已存 %d 条手动广告标记 · %d 位作者片头片尾记忆", len(cfg.UserMarked), len(cfg.AuthorIntroSec)+len(cfg.AuthorOutroSec)), func() {
				ui.Row(c).Gap(8).Children(func() {
					if cfg.StatsSkipped > 0 && ui.Button(c.Key("adskip-reset-stats"), tl("清零统计")).Clicked() {
						cfg.StatsSkipped = 0
						cfg.StatsSavedSec = 0
						a.saveSettings()
					}
					if len(cfg.UserMarked) > 0 && ui.Button(c.Key("adskip-clear-marks"), tl("清空手动标记")).Clicked() {
						cfg.UserMarked = nil
						a.adSkip.configGen++
						a.saveSettings()
						a.toast = "已清空本地手动广告标记"
					}
				})
			})
		}
	})
}
