package app

import (
	"testing"
	"time"

	"douyin/internal/hub"
)

func TestSmartQueryParserAndMatching(t *testing.T) {
	pq := parseSmartQuery("@古卷残灯 聊斋 -解说 site:dy >10m")
	if pq.SourceFilter != hub.Douyin {
		t.Fatalf("SourceFilter = %q, want douyin", pq.SourceFilter)
	}
	if pq.MinDur != 10*time.Minute {
		t.Fatalf("MinDur = %v, want 10m", pq.MinDur)
	}
	if len(pq.Authors) != 1 || pq.Authors[0] != "古卷残灯" {
		t.Fatalf("Authors = %v", pq.Authors)
	}
	if len(pq.Exclude) != 1 || pq.Exclude[0] != "解说" {
		t.Fatalf("Exclude = %v", pq.Exclude)
	}

	good := hub.Item{Source: hub.Douyin, ID: "1", Title: "聊斋系列之《乔女》", Author: "古卷残灯", Duration: 18 * time.Minute}
	badExclude := hub.Item{Source: hub.Douyin, ID: "2", Title: "聊斋解说合集", Author: "古卷残灯", Duration: 18 * time.Minute}
	badShort := hub.Item{Source: hub.Douyin, ID: "3", Title: "聊斋片段", Author: "古卷残灯", Duration: 3 * time.Minute}
	badSource := hub.Item{Source: hub.Bili, ID: "4", Title: "聊斋系列", Author: "古卷残灯", Duration: 18 * time.Minute}

	if !pq.MatchesItem(good) {
		t.Fatal("expected good item to match")
	}
	if pq.MatchesItem(badExclude) {
		t.Fatal("expected excluded word item not to match")
	}
	if pq.MatchesItem(badShort) {
		t.Fatal("expected short item not to match >10m")
	}
	if pq.MatchesItem(badSource) {
		t.Fatal("expected wrong source not to match site:dy")
	}
}

func TestFilterAndRankSearchItemsEnrichesHistory(t *testing.T) {
	hlog, err := hub.OpenLog("")
	if err != nil {
		t.Fatal(err)
	}
	hlog.Record(hub.Item{
		Source:   hub.Douyin,
		ID:       "v1",
		Title:    "聊斋系列之《乔女》",
		Author:   "古卷残灯",
		Duration: 18 * time.Minute,
		Progress: 9 * time.Minute,
	})
	items := []hub.Item{
		{Source: hub.Douyin, ID: "v2", Title: "随便聊聊", Author: "路人"},
		{Source: hub.Douyin, ID: "v1", Title: "聊斋系列之《乔女》", Author: "古卷残灯"},
		{Source: hub.Douyin, ID: "v3", Title: "聊斋解说", Author: "营销号"},
	}
	pq := parseSmartQuery("聊斋 -解说")
	got := filterAndRankSearchItems(items, pq, hlog)
	if len(got) != 2 {
		t.Fatalf("got %d items, want 2 (v3 excluded)", len(got))
	}
	if got[0].ID != "v1" {
		t.Fatalf("top ranked = %s, want v1", got[0].ID)
	}
	if got[0].Progress != 9*time.Minute {
		t.Fatalf("enriched progress = %v, want 9m", got[0].Progress)
	}
}

func TestTopWatchedAuthors(t *testing.T) {
	items := []hub.Item{
		{Source: hub.Douyin, ID: "1", Author: "古卷残灯"},
		{Source: hub.Douyin, ID: "2", Author: "古卷残灯"},
		{Source: hub.Douyin, ID: "3", Author: "古卷残灯"},
		{Source: hub.Bili, ID: "4", Author: "影视飓风"},
		{Source: hub.Bili, ID: "5", Author: "影视飓风"},
		{Source: hub.Douyin, ID: "6", Author: "路人甲"},
	}
	top := topWatchedAuthors(items, "", 4)
	if len(top) != 2 {
		t.Fatalf("got %d top authors, want 2: %+v", len(top), top)
	}
	if top[0].Name != "古卷残灯" || top[0].Count != 3 || top[1].Name != "影视飓风" || top[1].Count != 2 {
		t.Fatalf("unexpected top authors: %+v", top)
	}
}
