package app

import (
	"testing"
	"time"

	"douyin/internal/dy"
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
