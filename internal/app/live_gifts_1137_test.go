package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

// #1137: 屏蔽礼物 at the top of a Douyin live room's chat leaves the gifts
// that flood it out, chat and the user's own comments shown as before; off
// again, the gifts come back. The choice is the setting 屏蔽直播礼物消息, kept
// across a restart.
func TestDouyinLiveChatHidesGifts1137(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	a := &app{}
	a.loadSettings(file)
	chat := &liveRoomView{room: &dy.Live{WebRID: "1"}, signedIn: true, started: time.Now()}
	a.addLiveMessages(chat, &slot{}, []dy.LiveMessage{
		{ID: 1, User: "鼓瑟", Text: "点亮粉丝团", GiftCount: 1},
		{ID: 2, User: "袁少", Text: "打他过来重庆做菜"},
		{ID: 3, User: "Hoshion", Text: "粉丝团灯牌", GiftCount: 1},
	}, time.Now())
	a.addLiveMessages(chat, &slot{}, []dy.LiveMessage{{ID: 4, User: "我", Text: "主播好"}}, time.Now()) // as sendLiveComment adds one
	tt := ui.NewTester(func(c *ui.Context) { a.liveMessagePanel(c, chat) }, 360, 640)
	tt.Frame()
	gift, line, mine := "鼓瑟 送出 点亮粉丝团 ×1", "袁少：打他过来重庆做菜", "我：主播好"
	if !tt.HasText(gift) || !tt.HasText(line) {
		t.Fatalf("before: texts %q", tt.Texts())
	}

	if err := tt.Click(tl("屏蔽礼物")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.liveHideGifts || tt.HasText(gift) || tt.HasText("Hoshion 送出 粉丝团灯牌 ×1") || !tt.HasText(line) || !tt.HasText(mine) {
		t.Fatalf("屏蔽礼物 on: hide %v, texts %q", a.liveHideGifts, tt.Texts())
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(file)
	if !next.liveHideGifts {
		t.Fatal("屏蔽礼物 not kept across a restart")
	}

	if err := tt.Click(tl("屏蔽礼物")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.liveHideGifts || !tt.HasText(gift) {
		t.Fatalf("屏蔽礼物 off: hide %v, texts %q", a.liveHideGifts, tt.Texts())
	}
}

// #1137: the live chat drawer, B站 live's, keeps to 屏蔽直播礼物消息 as well.
func TestLiveChatDrawerHidesGifts1137(t *testing.T) {
	a := &app{}
	var list ui.ListState
	items := []liveChatItem{
		{Key: 1, Kind: liveChatGift, User: "甲", GiftName: "小心心", GiftNum: 3},
		{Key: 2, Kind: liveChatMessage, User: "乙", Text: "晚上好"},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		a.liveChatDrawer(c, liveChatDrawerSpec{Key: "d", Connected: true, List: &list, Items: items})
	}, 360, 640)
	tt.Frame()
	gift, line := "甲 投喂了 小心心 ×3", "乙：晚上好"
	if !tt.HasText(gift) || !tt.HasText(line) {
		t.Fatalf("before: texts %q", tt.Texts())
	}
	a.liveHideGifts = true
	tt.Frame()
	if tt.HasText(gift) || !tt.HasText(line) {
		t.Fatalf("hidden: texts %q", tt.Texts())
	}
}

func TestLiveCapsuleComposerQuickPhraseAndFilters(t *testing.T) {
	a := &app{signedIn: true}
	var sent string
	chat := &liveRoomView{
		room:     &dy.Live{WebRID: "99"},
		signedIn: true,
		started:  time.Now(),
		send: func(text string) (dy.LiveMessage, error) {
			sent = text
			return dy.LiveMessage{ID: 100, User: "我", Text: text}, nil
		},
	}
	a.addLiveMessages(chat, &slot{}, []dy.LiveMessage{
		{ID: 1, User: "甲", Text: "普通弹幕"},
		{ID: 2, User: "乙", Text: "小心心", GiftCount: 5},
		{ID: 3, User: "丙", Text: "高牌发言", Badges: []dy.LiveBadge{{Kind: 7, Label: "粉丝团12"}}},
	}, time.Now())

	tt := ui.NewTester(func(c *ui.Context) { a.liveMessagePanel(c, chat) }, 360, 640)
	tt.Frame()

	// Filter: 仅礼物
	if err := tt.Click(tl("仅礼物")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("乙 送出 小心心 ×5") || tt.HasText("甲：普通弹幕") {
		t.Fatalf("仅礼物 filter failed: %q", tt.Texts())
	}

	// Filter: 高牌
	if err := tt.Click(tl("高牌")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("粉丝团12 丙：高牌发言") || tt.HasText("甲：普通弹幕") {
		t.Fatalf("高牌 filter failed: %q", tt.Texts())
	}

	// Quick-phrase popover inside capsule composer
	if err := tt.Click(tl("快捷弹幕与表情")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("666") || !tt.HasText("主播牛逼") {
		t.Fatalf("quick phrases not shown: %q", tt.Texts())
	}
	if err := tt.Click(tl("666")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if sent != "666" {
		// sendLiveComment runs async in goroutine; wait briefly if needed.
		deadline := time.Now().Add(time.Second)
		for sent == "" && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if sent != "666" {
		t.Fatalf("expected quick phrase 666 to send, got %q", sent)
	}
}

func TestLiveMinimalBadgesToggleAndPersist(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	a := &app{}
	a.loadSettings(file)
	chat := &liveRoomView{room: &dy.Live{WebRID: "77"}, signedIn: true, started: time.Now()}
	a.addLiveMessages(chat, &slot{}, []dy.LiveMessage{
		{
			ID:     1,
			User:   "阿文",
			Text:   "这波稳了",
			Badges: []dy.LiveBadge{{Kind: 1, Label: "荣誉 18"}, {Kind: 7, Label: "粉丝团 5"}},
		},
	}, time.Now())

	tt := ui.NewTester(func(c *ui.Context) { a.liveMessagePanel(c, chat) }, 360, 640)
	tt.Frame()
	if !tt.HasText("荣誉 18 粉丝团 5 阿文：这波稳了") {
		t.Fatalf("default mode should show badges: %q", tt.Texts())
	}

	if err := tt.Click(tl("极简模式")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.liveMinimalBadges || tt.HasText("荣誉 18") || !tt.HasText("阿文：这波稳了") {
		t.Fatalf("minimal mode should hide badges and keep clean username+message: on=%v texts=%q", a.liveMinimalBadges, tt.Texts())
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(file)
	if !next.liveMinimalBadges {
		t.Fatal("极简模式 not persisted across restart")
	}
}
