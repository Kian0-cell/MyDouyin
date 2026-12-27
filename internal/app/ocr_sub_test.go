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
