package app

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"douyin/internal/dy"
)

func TestDanmakuMergeV2NormalizationVariants(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		texts []string
	}{
		{"stretched-haha", []string{"哈哈哈哈", "哈哈哈哈哈", "哈哈哈哈哈哈哈！"}},
		{"stretched-666-fullwidth", []string{"666", "666666", "６６６６"}},
		{"trad-simp", []string{"来了", "來了！", "來 了~"}},
		{"bracket-emoji-repeat", []string{"[赞]", "[赞][赞]", "[赞][赞][赞]"}},
		{"pure-punctuation", []string{"？？？", "？？？？？", "???"}},
		{"periodic-chant", []string{"好听", "好听好听", "好听好听好听"}},
		{"trailing-particles", []string{"笑死我了", "笑死我了啊", "笑死我了哈", "笑死我了吧"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := &app{dmMergeMode: dmMergeSmart}
			f := &dmField{}
			var list []dy.Danmaku
			for i, txt := range tc.texts {
				list = append(list, dy.Danmaku{At: time.Second + time.Duration(i)*150*time.Millisecond, Text: txt})
			}
			got := flyingTexts(a, f, list, 2500*time.Millisecond)
			wantKey := fmt.Sprintf("%s×%d", tc.texts[0], len(tc.texts))
			if len(got) != 1 || got[wantKey].n != len(tc.texts) {
				t.Fatalf("%s: got %v, want single %q", tc.name, got, wantKey)
			}
			if f.foldedTotal != len(tc.texts)-1 {
				t.Fatalf("%s: foldedTotal=%d, want %d", tc.name, f.foldedTotal, len(tc.texts)-1)
			}
		})
	}
}

func TestDanmakuMergeV2FuzzyAndShortProtection(t *testing.T) {
	t.Parallel()
	a := &app{dmMergeMode: dmMergeSmart}
	f := &dmField{}
	list := []dy.Danmaku{
		{At: 1000 * time.Millisecond, Text: "前方高能预警"},
		{At: 1200 * time.Millisecond, Text: "前方高能"},
		{At: 1400 * time.Millisecond, Text: "前面高能预警"},
		{At: 1600 * time.Millisecond, Text: "卧槽无情"},
		{At: 1800 * time.Millisecond, Text: "我操无情"},
		// Distinct short bullets must NEVER be falsely merged!
		{At: 2000 * time.Millisecond, Text: "左边"},
		{At: 2100 * time.Millisecond, Text: "右边"},
		{At: 2200 * time.Millisecond, Text: "真帅"},
		{At: 2300 * time.Millisecond, Text: "真菜"},
	}
	got := flyingTexts(a, f, list, 3*time.Second)
	if got["前方高能预警×3"].n != 3 {
		t.Fatalf("expected 前方高能预警×3, got %v", got)
	}
	if got["卧槽无情×2"].n != 2 {
		t.Fatalf("expected 卧槽无情×2, got %v", got)
	}
	for _, short := range []string{"左边", "右边", "真帅", "真菜"} {
		if fl, ok := got[short]; !ok || fl.n != 1 {
			t.Fatalf("short bullet %q was falsely merged or missing: %v", short, got)
		}
	}
}

func TestDanmakuMergeV2StrongCrossModeAndExtendedWindow(t *testing.T) {
	t.Parallel()
	a := &app{dmMergeMode: dmMergeStrong}
	f := &dmField{}
	bullets := []dmBullet{
		{At: 0, Text: "前方高能预警", Mode: 0},
		{At: 2 * time.Second, Text: "前方高能", Mode: dmModeTop},
		{At: 5 * time.Second, Text: "前面高能预警", Mode: 0},
	}
	flying, _ := flyDanmakuBulletsByRate(a, f, bullets, func(b dmBullet) dmBullet { return b }, 5500*time.Millisecond, 1280, 400, flight, 1, dmPointer{})
	if len(flying) != 1 || flying[0].n != 3 {
		t.Fatalf("strong cross-mode + extended window: got %+v, want 1 bullet with n=3", flying)
	}
}

func TestDanmakuMergeV2FourTierBadgeAndSettingsRoundTrip(t *testing.T) {
	t.Parallel()
	a := &app{}
	b2 := a.danmakuBadge(2)
	b12 := a.danmakuBadge(12)
	b60 := a.danmakuBadge(60)
	b120 := a.danmakuBadge(120)
	if b2.from == b12.from || b12.from == b60.from || b60.from == b120.from {
		t.Fatalf("expected 4 distinct heat tiers: %v %v %v %v", b2.from, b12.from, b60.from, b120.from)
	}

	sf := filepath.Join(t.TempDir(), "settings.json")
	a.settingsFile = sf
	a.dmMergeMode = dmMergeStrong
	a.saveSettings()
	flushTestSettings(t, a)

	next := &app{}
	next.loadSettings(sf)
	if next.dmMergeMode != dmMergeStrong {
		t.Fatalf("reloaded dmMergeMode = %v, want dmMergeStrong", next.dmMergeMode)
	}
}
