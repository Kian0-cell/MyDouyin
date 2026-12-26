package app

import (
	"testing"
	"time"

	"douyin/internal/dy"
	"douyin/internal/hub"
)

func TestOrbitV2DismissAndRemainingFormat(t *testing.T) {
	a := &app{}
	v := dy.Video{ID: "vid-1", Desc: "测试视频 #科技", Author: "TechUp", AuthorUID: "u1", Duration: 90 * time.Second}
	a.orbitPicks = &page{title: "精选", list: []*slot{{v: v}}}
	a.orbit.source = orbitForYou

	_, slots := a.orbitVisibleSlots()
	if len(slots) != 1 {
		t.Fatalf("expected 1 visible slot, got %d", len(slots))
	}
	a.dismissOrbitCard(v)
	_, slotsAfter := a.orbitVisibleSlots()
	if len(slotsAfter) != 0 {
		t.Fatalf("expected 0 visible slots after dismiss, got %d", len(slotsAfter))
	}

	if got := formatWatchRemaining(60*time.Second, 200*time.Second); got != "30% · 剩 02:20" {
		t.Fatalf("unexpected remaining text: %q", got)
	}
	if got := formatWatchRemaining(198*time.Second, 200*time.Second); got != "已看完" {
		t.Fatalf("expected 已看完, got %q", got)
	}
}

func TestSleepTimerAndViewingOSD(t *testing.T) {
	a := &app{}
	a.setSleepTimerMinutes(30)
	if a.sleepTimer.mode != sleepCountdown || a.sleepTimerShortLabel() != "30m" {
		t.Fatalf("unexpected sleep timer state: %+v label=%q", a.sleepTimer, a.sleepTimerShortLabel())
	}
	if a.viewingOSD.title == "" {
		t.Fatal("expected viewing OSD title to be populated")
	}
	a.setSleepAfterCurrentVideo()
	if a.sleepTimer.mode != sleepAfterVideo || a.sleepTimerShortLabel() != "播完停" {
		t.Fatalf("unexpected sleep-after-video state: %+v", a.sleepTimer)
	}
	a.setSleepTimerMinutes(0)
	if a.sleepTimer.mode != sleepOff || a.sleepTimerShortLabel() != "" {
		t.Fatalf("expected sleep timer off, got %+v", a.sleepTimer)
	}
}

func TestOrbitClipboardRadarAnd7DayCounts(t *testing.T) {
	cases := []struct {
		in   string
		plat string
	}{
		{"快来看 https://v.douyin.com/abc123/ 复制此链接", "抖音"},
		{"https://www.bilibili.com/video/BV1xx411c7mD?p=1", "B 站"},
		{"https://youtu.be/dQw4w9WgXcQ", "YouTube"},
		{"https://www.tiktok.com/@user/video/12345", "TikTok"},
		{"普通纯文本不含视频链接", ""},
	}
	for _, tc := range cases {
		plat, _ := detectOrbitClipboardLink(tc.in)
		if plat != tc.plat {
			t.Fatalf("detectOrbitClipboardLink(%q) = %q, want %q", tc.in, plat, tc.plat)
		}
	}

	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.Local)
	items := []hub.Item{
		{Source: hub.Douyin, ID: "1", WatchedAt: now.Add(-1 * time.Hour), Duration: time.Minute, Progress: 20 * time.Second},
		{Source: hub.Bili, ID: "2", WatchedAt: now.Add(-2 * time.Hour), Duration: time.Minute, Progress: time.Minute},
		{Source: hub.Douyin, ID: "3", WatchedAt: now.AddDate(0, 0, -3)},
		{Source: hub.Douyin, ID: "4", WatchedAt: now.AddDate(0, 0, -10)}, // older than 7 days
	}
	counts := computeHub7DayCounts(items, "", now)
	if counts[6] != 2 || counts[3] != 1 {
		t.Fatalf("unexpected 7-day counts: %v", counts)
	}
	if !hubStatusMatch(items[0], "unfinished") || hubStatusMatch(items[0], "finished") {
		t.Fatal("status filter mismatch for unfinished item")
	}
	if !hubStatusMatch(items[1], "finished") || hubStatusMatch(items[1], "unfinished") {
		t.Fatal("status filter mismatch for finished item")
	}
}

func TestHubStreakDurationBucketsAndSmoothSpline(t *testing.T) {
	now := time.Date(2026, 12, 26, 18, 0, 0, 0, time.Local)
	items := []hub.Item{
		{Source: hub.Douyin, ID: "a", WatchedAt: now, Duration: 30 * time.Second},
		{Source: hub.Bili, ID: "b", WatchedAt: now.AddDate(0, 0, -1), Duration: 3 * time.Minute},
		{Source: hub.Bili, ID: "c", WatchedAt: now.AddDate(0, 0, -2), Duration: 12 * time.Minute},
		{Source: hub.YouTube, ID: "d", WatchedAt: now.AddDate(0, 0, -2), Duration: 35 * time.Minute},
		{Source: hub.YouTube, ID: "e", WatchedAt: now.AddDate(0, 0, -5), Duration: 8 * time.Minute},
	}
	if got := computeHubWatchStreak(items, "", now); got != 3 {
		t.Fatalf("computeHubWatchStreak() = %d, want 3", got)
	}
	buckets, peak := computeHubDurationBuckets(items, "")
	if buckets != [4]int{1, 1, 2, 1} || peak != 2 {
		t.Fatalf("computeHubDurationBuckets() = %v, peak=%d; want [1 1 2 1], peak=2", buckets, peak)
	}
	line, area := buildSmoothSplinePath([][2]float32{{0, 40}, {20, 10}, {40, 25}, {60, 5}}, 45)
	if line.Bounds().W <= 0 || area.Bounds().H <= 0 {
		t.Fatalf("expected non-empty smooth spline bounds: line=%+v area=%+v", line.Bounds(), area.Bounds())
	}
}
