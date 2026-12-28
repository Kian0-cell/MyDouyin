package app

import (
	"testing"
	"time"
)

func TestAdSkipLayer1ChaptersAndCustomKeywords(t *testing.T) {
	t.Parallel()
	cfg := adSkipConfig{
		SkipIntroOutro: true,
		CustomKeywords: "转转,得物",
	}
	chapters := []chapterItem{
		{at: 0, title: "片头开场"},
		{at: 20 * time.Second, title: "正片解析"},
		{at: 2 * time.Minute, title: "好物推荐与商务推广"},
		{at: 3 * time.Minute, title: "深度剧情分析"},
		{at: 6 * time.Minute, title: "转转验机福利"},
		{at: 7 * time.Minute, title: "正片高潮"},
		{at: 9*time.Minute + 20*time.Second, title: "片尾鸣谢"},
	}
	segs := detectAllAdSegments(cfg, adDetectInput{
		VideoID:  "dy:ch1",
		Duration: 10 * time.Minute,
		Chapters: chapters,
	})
	if len(segs) != 4 {
		t.Fatalf("got %d segments (%+v), want 4 (intro, 2 ads, outro)", len(segs), segs)
	}
	if segs[0].Kind != adKindIntro || segs[0].End != 20*time.Second {
		t.Fatalf("seg[0] = %+v, want intro 0-20s", segs[0])
	}
	if segs[1].Kind != adKindAd || segs[1].Start != 2*time.Minute || segs[1].End != 3*time.Minute || segs[1].Confidence != adConfHigh {
		t.Fatalf("seg[1] = %+v, want high-conf ad 2m-3m", segs[1])
	}
	if segs[2].Kind != adKindAd || segs[2].Start != 6*time.Minute || segs[2].End != 7*time.Minute {
		t.Fatalf("seg[2] = %+v, want custom-keyword ad 6m-7m", segs[2])
	}
	if segs[3].Kind != adKindOutro || segs[3].Start != 9*time.Minute+20*time.Second {
		t.Fatalf("seg[3] = %+v, want outro 9m20s-10m", segs[3])
	}
}

func TestAdSkipLayer2UnmarkedDanmakuAndComments(t *testing.T) {
	t.Parallel()
	cfg := adSkipConfig{}
	// Case A: Danmaku jump coordinates ("空降 02:45") posted when unmarked ad begins.
	dm := []adDanmakuItem{
		{At: 1*time.Minute + 50*time.Second, Text: "猝不及防的恰饭"},
		{At: 1*time.Minute + 52*time.Second, Text: "感谢金主爸爸 空降 02:45"},
		{At: 1*time.Minute + 54*time.Second, Text: "空降 2:46"},
		{At: 1*time.Minute + 56*time.Second, Text: "转场太丝滑了广告"},
	}
	segs := detectAllAdSegments(cfg, adDetectInput{
		VideoID:  "dy:dm1",
		Duration: 8 * time.Minute,
		Danmaku:  dm,
		Comments: []string{"省流：05:10-05:55 恰饭广告，直接跳过"},
	})
	if len(segs) < 2 {
		t.Fatalf("expected >=2 unmarked segments (danmaku jump + comment range), got %+v", segs)
	}
	if segs[0].Start < 1*time.Minute+45*time.Second || segs[0].End < 2*time.Minute+40*time.Second || segs[0].Confidence != adConfHigh {
		t.Fatalf("danmaku jump segment unexpected: %+v", segs[0])
	}
	if segs[1].Start != 5*time.Minute+10*time.Second || segs[1].End != 5*time.Minute+55*time.Second || segs[1].Source != adSrcComment {
		t.Fatalf("comment range segment unexpected: %+v", segs[1])
	}

	// Case B: Pure density spike without explicit mm:ss timecode -> medium confidence prompt.
	spikeDM := []adDanmakuItem{
		{At: 60 * time.Second, Text: "感谢金主"},
		{At: 62 * time.Second, Text: "开始恰饭了"},
		{At: 64 * time.Second, Text: "防不胜防的广子"},
		{At: 105 * time.Second, Text: "正片回来了"},
	}
	spikeSegs := detectAllAdSegments(cfg, adDetectInput{
		VideoID:  "dy:dm2",
		Duration: 6 * time.Minute,
		Danmaku:  spikeDM,
	})
	if len(spikeSegs) != 1 {
		t.Fatalf("expected 1 spike segment, got %+v", spikeSegs)
	}
	if spikeSegs[0].Confidence != adConfMedium || spikeSegs[0].Start != 60*time.Second || spikeSegs[0].End != 105*time.Second {
		t.Fatalf("spike segment unexpected: %+v", spikeSegs[0])
	}
	if cfg.policyFor(spikeSegs[0]) != adActionPrompt {
		t.Fatalf("medium-conf default policy = %q, want %q", cfg.policyFor(spikeSegs[0]), adActionPrompt)
	}
}

func TestAdSkipLayer3SubtitleOralSponsor(t *testing.T) {
	t.Parallel()
	cfg := adSkipConfig{}
	cues := []adSubCue{
		{Start: 10 * time.Second, End: 15 * time.Second, Text: "大家好欢迎回到本期节目"},
		{Start: 90 * time.Second, End: 96 * time.Second, Text: "本期视频由某某官方旗舰店赞助播出"},
		{Start: 105 * time.Second, End: 112 * time.Second, Text: "现在点击下方链接领券下单立减五十"},
		{Start: 120 * time.Second, End: 125 * time.Second, Text: "评论区置顶链接还有粉丝专属福利"},
		{Start: 160 * time.Second, End: 165 * time.Second, Text: "好了我们继续分析电影剧情"},
	}
	segs := detectAllAdSegments(cfg, adDetectInput{
		VideoID:   "yt:sub1",
		Duration:  8 * time.Minute,
		Subtitles: cues,
	})
	if len(segs) != 1 {
		t.Fatalf("expected 1 subtitle ad segment, got %+v", segs)
	}
	if segs[0].Source != adSrcSubtitle || segs[0].Start != 90*time.Second || segs[0].End != 125*time.Second {
		t.Fatalf("subtitle segment unexpected: %+v", segs[0])
	}
}

func TestAdSkipIntermissionChapterAndZhuanZhuanMultiLayerFusion(t *testing.T) {
	t.Parallel()
	cfg := adSkipConfig{}
	// Case A: Exact real-world Douyin video with "第1章: 中场休息" + danmaku + OCR subtitles!
	chapters := []chapterItem{
		{at: 0, title: "正片开始"},
		{at: 1*time.Minute + 40*time.Second, title: "中场休息"},
		{at: 2*time.Minute + 35*time.Second, title: "继续游戏"},
	}
	segs := detectAllAdSegments(cfg, adDetectInput{
		VideoID:  "dy:guage1",
		Duration: 2*time.Minute + 49*time.Second,
		Chapters: chapters,
	})
	if len(segs) != 1 || segs[0].Start != 100*time.Second || segs[0].End != 155*time.Second || segs[0].Confidence != adConfHigh {
		t.Fatalf("expected high-conf auto-skip on 中场休息 chapter, got %+v", segs)
	}
	if cfg.policyFor(segs[0]) != adActionAuto {
		t.Fatalf("policyFor(中场休息) = %q, want auto", cfg.policyFor(segs[0]))
	}

	// Case B: Even with a totally disguised unknown chapter name ("小插曲"), danmaku + OCR
	// subtitles snap to the chapter bounds and elevate confidence to High (auto-skip)!
	disguised := []chapterItem{
		{at: 0, title: "开局"},
		{at: 100 * time.Second, title: "小插曲"},
		{at: 155 * time.Second, title: "结局"},
	}
	dm := []adDanmakuItem{
		{At: 102 * time.Second, Text: "感谢甲方催更"},
		{At: 104 * time.Second, Text: "打广告 金牌你还是打轻了"},
		{At: 106 * time.Second, Text: "当然是转转啊"},
	}
	ocrSubs := []adSubCue{
		{Start: 105 * time.Second, End: 108 * time.Second, Text: "转转上买二手才更划算"},
		{Start: 110 * time.Second, End: 114 * time.Second, Text: "而且转转有几千名质检工程师"},
		{Start: 114 * time.Second, End: 118 * time.Second, Text: "都帮你查的清清楚楚"},
	}
	fused := detectAllAdSegments(cfg, adDetectInput{
		VideoID:   "dy:guage2",
		Duration:  2*time.Minute + 49*time.Second,
		Chapters:  disguised,
		Danmaku:   dm,
		Subtitles: ocrSubs,
	})
	if len(fused) != 1 || fused[0].Start != 100*time.Second || fused[0].End != 155*time.Second || fused[0].Confidence != adConfHigh {
		t.Fatalf("expected fused chapter-snapped high-conf ad [100s..155s], got %+v", fused)
	}
	if cfg.policyFor(fused[0]) != adActionAuto {
		t.Fatalf("policyFor(fused) = %q, want auto", cfg.policyFor(fused[0]))
	}
}

func TestSMTCNowPlayingAlwaysProvidesLogoArtworkForSmooth(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 1)
	p.list[0].v.Desc, p.list[0].v.Duration = "Smooth Logo 适配测试", time.Minute
	ready(t, p.list[0])
	host := newFakeNowPlaying()
	a := withRoots(&app{pages: []*page{p}})
	a.nowPlaying.host = host
	tt := newTester(a)
	tt.Frame()

	info := host.last(t)
	if len(info.Artwork) == 0 {
		t.Fatal("SMTC Artwork is empty; Smooth will fall back to 'X' instead of XoDouyin logo")
	}
	if len(info.Artwork) != len(logoPNG) {
		t.Fatalf("default SMTC Artwork length = %d, want embedded logoPNG length %d", len(info.Artwork), len(logoPNG))
	}

	// Switching to mode_logo updates artwork cleanly.
	a.mode = modeBili
	a.setSMTCArtworkMode(smtcArtModeLogo)
	k, b := nowPlayingModeLogoPNG(modeBili)
	if k != "mode:bili" || len(b) != len(biliLogoPNG) {
		t.Fatalf("mode_logo mismatch: key=%q len=%d", k, len(b))
	}
}
