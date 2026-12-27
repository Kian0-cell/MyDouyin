package dy

import (
	"encoding/json"
	"testing"
)

func TestAwemeParsesOfficialDouyinCLASubtitles(t *testing.T) {
	raw := `{
		"aweme_id": "741000001",
		"desc": "官方字幕直取测试",
		"video": {
			"duration": 62000,
			"cla_info": {
				"caption_infos": [
					{
						"lang": "zh-Hans",
						"url": "https://v26-web.douyinvod.com/sub/demo.vtt",
						"caption_format": "webvtt",
						"sub_id": "1001"
					},
					{
						"language_code": "en",
						"url_list": ["https://v26-web.douyinvod.com/sub/demo_en.json"],
						"caption_format": "json",
						"sub_id": "1002"
					}
				]
			}
		}
	}`
	var a aweme
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		t.Fatalf("unmarshal aweme: %v", err)
	}
	subs := a.subtitles()
	if len(subs) != 2 {
		t.Fatalf("got %d subtitle tracks (%+v), want 2", len(subs), subs)
	}
	if subs[0].Lang != "zh-Hans" || !subs[0].Original || subs[0].URL != "https://v26-web.douyinvod.com/sub/demo.vtt" {
		t.Fatalf("subs[0] unexpected: %+v", subs[0])
	}
	if subs[1].Lang != "en" || subs[1].Label != "English" || subs[1].URL != "https://v26-web.douyinvod.com/sub/demo_en.json" {
		t.Fatalf("subs[1] unexpected: %+v", subs[1])
	}
}
