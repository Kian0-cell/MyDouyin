package app

import (
	"path/filepath"
	"testing"
	"time"

	"douyin/internal/dy"
	"douyin/internal/hub"
)

func TestTasteProfileRerankAndMuteCooldown(t *testing.T) {
	now := time.Date(2026, 12, 21, 20, 0, 0, 0, time.Local)
	a := &app{
		mode:         modeDouyin,
		settingsFile: filepath.Join(t.TempDir(), "settings.json"),
		now:          func() time.Time { return now },
	}

	// Teach strong positive preference for author "favA" + tag #聊斋 + long videos
	a.recordTasteSignal(dy.Video{
		ID: "train1", AuthorUID: "favA", Desc: "【自制AI动画】 #聊斋 #国漫", Duration: 15 * time.Minute,
	}, signalCollect)
	a.recordTasteSignal(dy.Video{
		ID: "train2", AuthorUID: "favA", Desc: "聊斋系列 #聊斋", Duration: 12 * time.Minute,
	}, signalComplete)

	// Teach explicit not-interested on author "badB"
	a.recordTasteSignal(dy.Video{
		ID: "train3", AuthorUID: "badB", Desc: "营销号 #水货", Duration: 10 * time.Second,
	}, signalNotInterested)

	batch := []dy.Video{
		{ID: "b1", AuthorUID: "badB", Desc: "营销号 #水货", Likes: 9000, Duration: 10 * time.Second},
		{ID: "n1", AuthorUID: "neutral1", Desc: "日常分享 #生活", Likes: 500, Duration: 20 * time.Second},
		{ID: "f1", AuthorUID: "favA", Desc: "新更一集 #聊斋", Likes: 800, Duration: 18 * time.Minute},
	}
	ranked := a.rerankDouyinFeed(batch)
	if len(ranked) != 3 {
		t.Fatalf("got %d items, want 3", len(ranked))
	}
	if ranked[0].ID != "f1" {
		t.Fatalf("top item = %s, want f1 (favorite author + tag + long duration)", ranked[0].ID)
	}
	if ranked[len(ranked)-1].ID != "b1" {
		t.Fatalf("last item = %s, want b1 (muted not-interested author pushed to bottom)", ranked[len(ranked)-1].ID)
	}
}

func TestTasteProfileRespectsIncognito(t *testing.T) {
	a := &app{
		mode:      modeDouyin,
		incognito: true,
		now:       time.Now,
	}
	a.recordTasteSignal(dy.Video{ID: "v1", AuthorUID: "u1", Desc: "#测试"}, signalLike)
	if a.taste != nil {
		t.Fatalf("incognito mode must not record taste profile")
	}
}

func TestDouyinCheckpointAndResumeProgress(t *testing.T) {
	hlog, err := hub.OpenLog("")
	if err != nil {
		t.Fatal(err)
	}
	a := &app{
		mode: modeDouyin,
		hub:  hlog,
		now:  time.Now,
	}
	s := &slot{
		v: dy.Video{
			ID:        "7500123456",
			Desc:      "聊斋系列之《乔女》",
			Author:    "古卷残灯",
			AuthorUID: "998877",
			Duration:  18 * time.Minute,
		},
		lastAt: 6*time.Minute + 30*time.Second,
	}
	a.checkpointDouyinSlot(s, true)

	it, ok := hlog.Get(hub.Douyin, "7500123456")
	if !ok {
		t.Fatal("expected Douyin progress checkpoint in hub.Log")
	}
	if it.Progress != 6*time.Minute+30*time.Second {
		t.Fatalf("progress = %v, want 6m30s", it.Progress)
	}
	if !it.Unfinished() {
		t.Fatal("expected mid-video Douyin checkpoint to be marked Unfinished")
	}
	if got := it.ResumeAt(); got != 6*time.Minute+30*time.Second {
		t.Fatalf("ResumeAt() = %v, want 6m30s", got)
	}
}

func TestHubWatchStatsAndLongOnlyFilter(t *testing.T) {
	now := time.Date(2026, 12, 21, 20, 0, 0, 0, time.Local)
	items := []hub.Item{
		{Source: hub.Douyin, ID: "1", Title: "短片", Duration: 45 * time.Second, Progress: 20 * time.Second, WatchedAt: now.Add(-10 * time.Minute)},
		{Source: hub.Douyin, ID: "2", Title: "长动画", Duration: 18 * time.Minute, Progress: 8 * time.Minute, WatchedAt: now.Add(-1 * time.Hour)},
		{Source: hub.Bili, ID: "3", Title: "昨日长片", Duration: 25 * time.Minute, Progress: 25 * time.Minute, WatchedAt: now.Add(-30 * time.Hour)},
	}
	st := computeHubWatchStats(items, "", now)
	if st.TotalCount != 3 || st.TodayCount != 2 || st.UnfinishedCount != 2 {
		t.Fatalf("unexpected stats: %+v", st)
	}
	lines := hubTimelineFiltered(items, "", false, true, "", false, "", now, 2)
	longCount := 0
	for _, l := range lines {
		longCount += len(l.items)
	}
	if longCount != 2 {
		t.Fatalf("longOnly filtered count = %d, want 2", longCount)
	}
}
