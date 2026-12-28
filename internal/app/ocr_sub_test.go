package app

import (
	"testing"
	"time"
)

func TestDouyinJSONSubtitleParserAndOCRMergingIntoAdSkip(t *testing.T) {
	t.Parallel()
	jsonSub := []byte(`{"utterances":[
		{"text":"欢迎来到本期视频","start_time":1000,"end_time":4500},
		{"text":"不知道怎么形容的东西","start_time":5000,"end_time":8500}
	]}`)
	parsed := parseDouyinJSONSubtitles(jsonSub)
	if len(parsed) != 2 || parsed[1].Text != "不知道怎么形容的东西" || parsed[1].Start != 5*time.Second {
		t.Fatalf("parseDouyinJSONSubtitles unexpected: %+v", parsed)
	}

	// Verify OCR hard-subtitle dedup/merging AND automatic Layer-3 Ad-Skip linkage!
	a := &app{}
	a.ocrSub.videoKey = "dy:vid-ocr-ad"
	a.appendOrMergeOCRCue(90*time.Second, "本期视频由某某官方旗舰店赞助播出")
	// Duplicate reading 1s later should merge cleanly rather than duplicate!
	a.appendOrMergeOCRCue(91*time.Second, "本期视频由某某官方旗舰店赞助播出")
	a.appendOrMergeOCRCue(105*time.Second, "点击下方链接领券下单立减五十")
	a.appendOrMergeOCRCue(118*time.Second, "评论区置顶链接还有粉丝专属福利")

	if len(a.ocrSub.cues) != 3 {
		t.Fatalf("OCR cues after merge = %d (%+v), want 3", len(a.ocrSub.cues), a.ocrSub.cues)
	}
	adCues := a.ocrCuesForAdSkip("dy:vid-ocr-ad")
	segs := detectAllAdSegments(adSkipConfig{}, adDetectInput{
		VideoID:   "dy:vid-ocr-ad",
		Duration:  6 * time.Minute,
		Subtitles: adCues,
	})
	if len(segs) != 1 || segs[0].Source != adSrcSubtitle {
		t.Fatalf("expected OCR hard subtitles to feed Layer 3 ad detection, got %+v", segs)
	}
}

func TestOCRTemporalStabilityVotingRejectsSingleFrameFlash(t *testing.T) {
	t.Parallel()
	a := &app{}
	a.ocrSub.videoKey = "dy:vote-test"

	// Borderline single-frame flash (score 0.58) should NOT enter cues yet.
	a.acceptOrVoteOCRCue(10*time.Second, "随机闪现", 0.58)
	if len(a.ocrSub.cues) != 0 {
		t.Fatalf("single-frame borderline text should not commit immediately: %+v", a.ocrSub.cues)
	}
	// A different noisy flash 1s later replaces pending without committing either.
	a.acceptOrVoteOCRCue(11*time.Second, "完全不同", 0.58)
	if len(a.ocrSub.cues) != 0 {
		t.Fatalf("mismatched borderline flashes should not commit: %+v", a.ocrSub.cues)
	}
	// Consistent second sample commits cleanly!
	a.acceptOrVoteOCRCue(12*time.Second, "完全不同", 0.58)
	if len(a.ocrSub.cues) != 1 || a.ocrSub.cues[0].Text != "完全不同" {
		t.Fatalf("consistent 2-frame detection failed to commit: %+v", a.ocrSub.cues)
	}
	// High-confidence coherent subtitle commits immediately.
	a.acceptOrVoteOCRCue(20*time.Second, "今天带大家看看这款新产品", 0.95)
	if len(a.ocrSub.cues) != 2 || a.ocrSub.cues[1].Text != "今天带大家看看这款新产品" {
		t.Fatalf("high-confidence subtitle should commit immediately: %+v", a.ocrSub.cues)
	}
}

func TestOCRToggleOffOverridesAutoOCR(t *testing.T) {
	t.Parallel()
	a := &app{subDetectMode: subDetectAutoOCR}
	// When Settings uses subDetectAutoOCR and there is no official subtitle,
	// OCR runs automatically by default (on platforms where ocr.Available() is true).
	a.setOCRManualActive(false)
	if a.ocrShouldRun(false) {
		t.Fatalf("ocrShouldRun(false) must be false after user toggles OCR OFF even in subDetectAutoOCR mode")
	}
	if !a.ocrSub.manualOff || a.ocrSub.manualOn {
		t.Fatalf("unexpected manual flags after toggle off: on=%v off=%v", a.ocrSub.manualOn, a.ocrSub.manualOff)
	}
	// Turning OCR back ON clears manualOff and sets manualOn.
	a.setOCRManualActive(true)
	if a.ocrSub.manualOff || !a.ocrSub.manualOn {
		t.Fatalf("unexpected manual flags after toggle on: on=%v off=%v", a.ocrSub.manualOn, a.ocrSub.manualOff)
	}
}

func TestRGBAToImageAvoidsTypedNilInterface(t *testing.T) {
	t.Parallel()
	if got := rgbaToImage(nil); got != nil {
		t.Fatalf("rgbaToImage(nil) returned typed-nil interface %#v, want untyped nil", got)
	}
}
