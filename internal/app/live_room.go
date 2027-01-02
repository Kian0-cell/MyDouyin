package app

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/hub"
)

type liveChatFilter uint8

const (
	liveFilterAll liveChatFilter = iota
	liveFilterChatOnly
	liveFilterGiftsOnly
	liveFilterVIPOnly
)

type liveRoomView struct {
	liveWebPage
	room      *dy.Live
	ctx       context.Context
	cancel    context.CancelFunc
	started   time.Time
	signedIn  bool
	private   bool // 无痕模式: the signed-in account stays out, and a guest reads the room (#1622)
	status    string
	hidden    bool
	scroll    ui.ScrollState
	messages  []dy.LiveMessage
	seen      map[uint64]bool
	seenOrder []uint64
	lottery   dy.LiveLottery

	filter        liveChatFilter
	scrollPaused  bool
	unreadWhileUp int
	lastMsgCount  int
	mutedUsers    map[string]bool
	quickOpen     bool

	draft     string
	input     ui.Handle
	sending   bool
	sendError string
	send      func(string) (dy.LiveMessage, error)
	gifts     liveGiftPanel
}

// refreshFollowLive reads one snapshot for the visible Follow page.
func (a *app) refreshFollowLive() {
	g := &a.followLiveSync
	if !g.start() {
		return
	}
	c, started := a.c, g.at
	go func() {
		rooms, _ := c.FollowLive()
		a.post(func() {
			if g.at == started { // logout may have reset it while the request was in flight
				g.busy = false
				a.followLive = rooms
				for _, v := range rooms {
					a.noteAuthorLive(dy.User{ID: v.AuthorID, OnAir: v.Live != nil && !v.Live.Ended})
				}
			}
		})
	}()
}

// liveStripWait is the least time between two rooms of a strip gone through
// with the wheel or keys: each asks Douyin for the room and joins its chat, and
// Douyin turns away those who ask too often (#758).
const liveStripWait = time.Second

func (a *app) openAccountLive(v dy.Video) {
	a.openLiveRooms([]dy.Video{v}, 0)
}

// openLiveRooms plays rooms[at], with the wheel and ↑/↓ going on to the
// others in their order.
func (a *app) openLiveRooms(rooms []dy.Video, at int) {
	p := &page{title: rooms[at].Author + "的直播", done: true, liveStrip: true, idx: at}
	if len(rooms) > 1 {
		p.title = "直播中"
	}
	for _, v := range rooms {
		live := *v.Live // opening updates the slot's room, not its preview
		v.Live = &live
		p.list = append(p.list, &slot{v: v})
	}
	a.open(p)
}

func (a *app) setLiveChatHidden(hidden bool) {
	a.liveChatHidden = hidden
	if chat := a.liveChat; chat != nil {
		chat.hidden = hidden
	}
}

func (a *app) toggleLiveChat() {
	if a.liveChat == nil || a.theater {
		return
	}
	a.keepLiveRoom()
	a.setLiveChatHidden(!a.liveChat.hidden && !a.clear)
	if !a.liveChat.hidden {
		a.setClear(false)
		a.notes, a.dms, a.sheet = nil, nil, nil
	}
}

func (a *app) toggleLiveFullscreenCompose(c *ui.Context) {
	if a.liveChat == nil {
		return
	}
	if a.liveFullscreenCompose {
		a.closeLiveFullscreenCompose()
		dropFocus(c)
		return
	}
	a.liveFullscreenCompose = true
	if a.liveChat.signedIn {
		a.liveChat.input.RequestFocus(c)
	}
}

func (a *app) closeLiveFullscreenCompose() {
	a.liveFullscreenCompose = false
	if a.liveChat != nil {
		a.liveChat.input.CancelFocus()
	}
}

func (a *app) syncLiveRoom(p *page) {
	if a.isTikTok() {
		a.closeLiveRoom()
		return
	}
	var room *dy.Live
	if !a.loginOpen && p.plays() && p.idx < len(p.list) {
		room = p.list[p.idx].v.Live
	}
	private := a.signedIn && a.hub.Pause().For(hub.Douyin)
	if a.liveChat != nil && a.liveChat.room == room && a.liveChat.signedIn == a.signedIn && a.liveChat.private == private {
		if chat := a.liveChat; chat != nil && chat.presence == liveOut && (p.isLiveOnly() || p.liveStrip) {
			a.joinLiveRoom(chat, liveJoinDelay)
		}
		return
	}
	a.closeLiveRoom()
	if room == nil || !liveRoomCode.MatchString(room.WebRID) || a.win == nil || !liveRoomCode.MatchString(room.RoomID) {
		return
	}
	p.list[p.idx].clearDanmaku()
	ctx, cancel := context.WithCancel(context.Background())
	chat := &liveRoomView{room: room, ctx: ctx, cancel: cancel, started: time.Now(), signedIn: a.signedIn, private: private, hidden: a.liveChatHidden, status: "正在连接直播消息…"}
	chat.liveWebPage = liveWebPage{webRID: room.WebRID, alive: func() bool { return a.liveChat == chat }}
	a.liveChat = chat
	if chat.signedIn {
		chat.send = func(text string) (dy.LiveMessage, error) {
			eval, done, err := a.liveWritePage(ctx, &chat.liveWebPage, false)
			if err != nil {
				return dy.LiveMessage{}, err
			}
			defer done()
			return dy.SendLiveComment(ctx, eval, *room, text)
		}
		chat.gifts.load = func() ([]dy.LiveGift, error) {
			eval, done, err := a.liveWritePage(ctx, &chat.liveWebPage, true)
			if err != nil {
				return nil, err
			}
			defer done()
			return dy.ReadLiveGifts(ctx, eval, *room)
		}
		chat.gifts.send = func(gift dy.LiveGift) error {
			eval, done, err := a.liveWritePage(ctx, &chat.liveWebPage, true)
			if err != nil {
				return err
			}
			defer done()
			return dy.SendLiveGift(ctx, eval, *room, gift)
		}
	}
	if a.c != nil && !private { // it asks with the login
		c := a.c
		go func() {
			call, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			lottery, err := c.LiveLottery(call, *room)
			if err == nil && lottery.ID != 0 {
				a.post(func() {
					if a.liveChat == chat && chat.lottery.ID == 0 {
						chat.lottery = lottery
					}
				})
			}
		}()
	}
	if !chat.signedIn || private {
		go a.readGuestLiveRoom(ctx, chat)
	} else if a.c != nil {
		go a.readLiveRoom(ctx, chat, a.c.LivePoll(*room))
	}
	if p.isLiveOnly() || p.liveStrip {
		a.joinLiveRoom(chat, liveJoinDelay)
	}
}

// joinLiveRoom has the signed-in account enter chat's room. A room met in a
// feed is only previewed until the viewer asks, by 进入直播间 or by writing in
// it; 直播 tabs and 直播中 strips ask for their rooms (#1622).
func (a *app) joinLiveRoom(chat *liveRoomView, delay time.Duration) {
	if a.win != nil && chat.signedIn && !chat.private {
		a.joinLivePage(chat.ctx, &chat.liveWebPage, delay)
	}
}

// livePresenceRow tells whether the account is in the room, and offers to
// enter it.
func (a *app) livePresenceRow(c *ui.Context, chat *liveRoomView) {
	if !chat.signedIn {
		return
	}
	// When already joined, the compact header badge shows connection status directly
	// without wasting an extra vertical row; keep preview/incognito/error banners visible.
	if !chat.private && chat.presence == liveJoined {
		return
	}
	text, button := "预览中，主播看不到你", "进入直播间"
	switch {
	case chat.private:
		text, button = "无痕模式，主播看不到你", ""
	case chat.presence == liveJoining:
		text, button = "正在进入直播间…", ""
	case chat.presence == liveJoinFailed:
		text, button = chat.joinError, "重试"
	}
	ui.Row(c.Key("presence")).Margin(0, 12, 8, 12).Padding(6, 10).Gap(8).Radius(9).
		Background(pal.hover).Border(1, pal.cardBorder).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl(text)).FontSize(11.5).TextColor(pal.muted).Grow(1).Shrink(1).MinWidth(0)
		if button != "" {
			jb := ui.ButtonBase(c.Key("join")).Height(22).PaddingX(9).Radius(11).Center().FocusRing(false).
				Background(pal.accent.Alpha(0.14)).Label(tl(button))
			jb.Children(func() {
				ui.Text(c, tl(button)).FontSize(11).FontWeight(boldWeight(600)).TextColor(pal.accent).SingleLine()
			})
			if jb.Clicked() {
				a.keepLiveRoom()
				a.joinLiveRoom(chat, 0)
			}
		}
	})
}

func (a *app) closeLiveRoom() {
	if chat := a.liveChat; chat != nil {
		a.closeLiveFullscreenCompose()
		a.liveChat = nil
		if chat.cancel != nil {
			chat.cancel()
		}
		chat.closeWeb()
	}
}

func (a *app) readLiveRoom(ctx context.Context, chat *liveRoomView, poll func(context.Context) ([]dy.LiveMessage, time.Duration, error)) {
	previous := "正在连接直播消息…"
	for {
		call, cancel := context.WithTimeout(ctx, 8*time.Second)
		messages, wait, err := poll(call)
		cancel()
		if ctx.Err() != nil {
			return
		}
		now := time.Now()
		status := ""
		if err != nil {
			status = "正在连接直播消息…"
			if now.Sub(chat.started) > 10*time.Second {
				status = "正在等待直播消息恢复…"
			}
			if wait <= 0 {
				wait = 3 * time.Second
			}
		}
		if len(messages) != 0 || status != previous {
			previous = status
			a.post(func() {
				if a.liveChat != chat {
					return
				}
				chat.status = status
				p := a.cur()
				if p.plays() && p.idx < len(p.list) && p.list[p.idx].v.Live == chat.room {
					a.addLiveMessages(chat, p.list[p.idx], messages, now)
				}
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (a *app) addLiveMessages(chat *liveRoomView, s *slot, messages []dy.LiveMessage, now time.Time) {
	if chat.seen == nil {
		chat.seen = make(map[uint64]bool)
	}
	at := now.Sub(chat.started)
	s.pruneDanmaku(at, a.dmRealFlight())
	for _, msg := range messages {
		if msg.ID != 0 {
			if chat.seen[msg.ID] {
				// The live push can supply badges that were absent from the send receipt.
				if len(msg.Badges) != 0 {
					for i := range chat.messages {
						if previous := &chat.messages[i]; previous.ID == msg.ID {
							previous.Badges = msg.Badges
							break
						}
					}
				}
				continue
			}
			chat.seen[msg.ID] = true
			chat.seenOrder = append(chat.seenOrder, msg.ID)
		}
		if lottery := msg.Lottery; lottery.ID != 0 {
			switch {
			case lottery.DrawAt.After(now):
				if lottery.ID == chat.lottery.ID && lottery.Prize == "" {
					lottery.Prize = chat.lottery.Prize
				}
				chat.lottery = lottery
			case lottery.ID == chat.lottery.ID || chat.lottery.ID == 0:
				chat.lottery = dy.LiveLottery{ID: lottery.ID}
			}
			continue
		}
		chat.messages = append(chat.messages, msg)
		if msg.GiftCount == 0 && !a.paused && a.dmShows(a.shortMode()) && len(s.danmaku) < 64 {
			d := dy.Danmaku{At: at, Text: msg.Text}
			if n := len(s.danmaku); n != 0 && s.danmaku[n-1].At >= d.At {
				d.At = s.danmaku[n-1].At + time.Millisecond
			}
			s.danmaku = append(s.danmaku, d)
		}
	}
	if len(chat.messages) > 150 {
		n := copy(chat.messages, chat.messages[len(chat.messages)-150:])
		clear(chat.messages[n:])
		chat.messages = chat.messages[:n]
	}
	if len(chat.seenOrder) > 400 {
		cut := len(chat.seenOrder) - 400
		for _, id := range chat.seenOrder[:cut] {
			delete(chat.seen, id)
		}
		chat.seenOrder = chat.seenOrder[:copy(chat.seenOrder, chat.seenOrder[cut:])]
	}
}

func (a *app) liveLotteryBadge(c *ui.Context, lottery dy.LiveLottery) {
	left := lottery.DrawAt.Sub(a.clockNow())
	if left <= 0 {
		return
	}
	c.After(min(time.Second, left))
	ui.Column(c.Key("live-lottery")).Absolute().Top(52).Right(16).MaxWidth(200).Padding(6, 10).Gap(3).
		Radius(10).Background(ui.RGBA(12, 16, 22, 0.78)).Border(1, ui.RGBA(255, 255, 255, 0.14)).PassThrough().Children(func() {
		ui.Text(c, tl("福袋 · "+clock(left.Round(time.Second)))).FontSize(12).FontWeight(boldWeight(700)).TextColor(white)
		if lottery.Prize != "" {
			ui.Text(c, tl(lottery.Prize)).FontSize(11).TextColor(white).SingleLine()
		}
	})
}

func (a *app) liveMessagePanel(c *ui.Context, chat *liveRoomView) {
	// Sync filter state with global a.liveHideGifts setting.
	if a.liveHideGifts && chat.filter == liveFilterAll {
		chat.filter = liveFilterChatOnly
	} else if !a.liveHideGifts && chat.filter == liveFilterChatOnly {
		chat.filter = liveFilterAll
	}

	a.panelWidth(ui.Column(c.Key("live-messages:"+chat.room.WebRID)), 336).Radius(12).Clip().
		Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
		// Row 1: Compact integrated header (live dot + title + micro status + action cluster).
		ui.Row(c.Key("live-head")).Height(44).PaddingX(14).Gap(6).AlignItems(ui.Center).Children(func() {
			connected := chat.status == ""
			dotColor := onOff(connected, ui.Hex("#22c55e"), pal.faint)
			ui.Box(c).Size(7, 7).Radius(4).Background(dotColor)
			ui.Text(c, tl("直播互动")).FontSize(14).FontWeight(boldWeight(700)).TextColor(pal.strong).SingleLine()
			switch {
			case !chat.signedIn:
				ui.Box(c).Height(18).PaddingX(6).Radius(9).Center().Background(pal.hover).Children(func() {
					ui.Text(c, tl("未登录")).FontSize(10).TextColor(pal.faint).SingleLine()
				})
			case !chat.private && chat.presence == liveJoined:
				okCol := ui.Hex("#16a34a")
				ui.Box(c).Height(18).PaddingX(6).Radius(9).Center().Background(okCol.Alpha(0.12)).Children(func() {
					ui.Text(c, tl("已进房")).FontSize(10).FontWeight(boldWeight(600)).TextColor(okCol).SingleLine()
				})
			}
			ui.Spacer(c)
			// Gift button (crisp pill with vector gift icon)
			giftBtn := ui.ButtonBase(c.Key("gift")).Height(26).PaddingX(9).Gap(4).Radius(13).Row().Center().FocusRing(false).
				Background(pal.accent.Alpha(0.13)).Border(1, pal.accent.Alpha(0.26)).Label(tl("送礼")).Tooltip(tl("打开直播间送礼面板"))
			if giftBtn.Hovered() {
				giftBtn.Background(pal.accent.Alpha(0.22))
			}
			giftBtn.Children(func() {
				ui.Icon(c, iconGiftBox).Size(12.5, 12.5).TextColor(pal.accent)
				ui.Text(c, tl("送礼")).FontSize(11.5).FontWeight(boldWeight(600)).TextColor(pal.accent).SingleLine()
			})
			if giftBtn.Clicked() {
				if chat.signedIn {
					a.openLiveGifts(chat)
				} else {
					a.openLogin()
				}
			}
			// Compact icon actions with unified 26x26 rounded hover states
			headIcon := func(k string, ic *ui.SVG, active bool, tip, label string, fn func()) {
				b := ui.ButtonBase(c.Key(k)).Size(26, 26).Radius(8).Center().FocusRing(false).
					Label(tl(label)).Tooltip(tl(tip))
				if active {
					b.Background(pal.accent.Alpha(0.14))
				} else if b.Hovered() {
					b.Background(pal.hover)
				}
				b.Children(func() {
					ui.Icon(c, ic).Size(13.5, 13.5).TextColor(onOff(active, pal.accent, pal.muted))
				})
				if b.Clicked() {
					fn()
				}
			}
			pauseTip := onOff(chat.scrollPaused, "恢复自动滚动", "暂停滚动查看弹幕")
			headIcon("pause-scroll", onOff(chat.scrollPaused, iconPlay, iconPause), chat.scrollPaused, pauseTip, pauseTip, func() {
				chat.scrollPaused = !chat.scrollPaused
				if !chat.scrollPaused {
					chat.unreadWhileUp = 0
				}
			})
			headIcon("clear-chat", iconTrash, false, "清空当前互动记录", "清屏", func() {
				chat.messages = nil
				chat.unreadWhileUp = 0
				chat.lastMsgCount = 0
			})
			headIcon("close", iconClose, false, "关闭直播互动", "关闭直播互动", func() {
				a.setLiveChatHidden(true)
			})
		})
		a.livePresenceRow(c, chat)

		// Compute live category counts for filter badges.
		giftCnt, vipCnt := 0, 0
		for _, m := range chat.messages {
			if len(chat.mutedUsers) > 0 && m.User != "" && chat.mutedUsers[m.User] {
				continue
			}
			if m.GiftCount > 0 {
				giftCnt++
			}
			if len(m.Badges) > 0 {
				vipCnt++
			}
		}

		// Row 2: Solid filter capsule strip + 极简 (hide level/fan badges) toggle.
		ui.Row(c.Key("live-filters")).Padding(0, 12, 9, 12).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
			pill := func(key, label, shownText, tip string, active bool, onClick func()) {
				b := ui.ButtonBase(c.Key("flt-"+key)).Height(24).PaddingX(8.5).Radius(12).Center().FocusRing(false).
					Role(ui.RoleSwitch).Checked(active).Label(tl(label))
				if tip != "" {
					b.Tooltip(tl(tip))
				}
				bg := onOff(active, pal.accent, pal.hover)
				if !active && b.Hovered() {
					bg = pal.cardBorder
				}
				b.Background(bg).Children(func() {
					ui.Text(c, tl(shownText)).FontSize(11).FontWeight(boldWeight(onOff(active, 600, 500))).
						TextColor(onOff(active, white, pal.muted)).SingleLine()
				})
				if b.Clicked() {
					onClick()
				}
			}
			pill("all", "全部", "全部", "", chat.filter == liveFilterAll && !a.liveHideGifts, func() {
				chat.filter = liveFilterAll
				a.liveHideGifts = false
			})
			// Keep exact label "屏蔽礼物" synced with a.liveHideGifts (#1137).
			pill("hide-gifts", "屏蔽礼物", "屏蔽礼物", "", a.liveHideGifts, func() {
				a.liveHideGifts = !a.liveHideGifts
				if a.liveHideGifts {
					chat.filter = liveFilterChatOnly
				} else if chat.filter == liveFilterChatOnly {
					chat.filter = liveFilterAll
				}
			})
			giftsTxt := "仅礼物"
			if giftCnt > 0 {
				giftsTxt = fmt.Sprintf("仅礼物 %d", giftCnt)
			}
			pill("gifts", "仅礼物", giftsTxt, "", chat.filter == liveFilterGiftsOnly && !a.liveHideGifts, func() {
				a.liveHideGifts = false
				if chat.filter == liveFilterGiftsOnly {
					chat.filter = liveFilterAll
				} else {
					chat.filter = liveFilterGiftsOnly
				}
			})
			vipTxt := "高牌"
			if vipCnt > 0 {
				vipTxt = fmt.Sprintf("高牌 %d", vipCnt)
			}
			pill("vip", "高牌", vipTxt, "", chat.filter == liveFilterVIPOnly, func() {
				if chat.filter == liveFilterVIPOnly {
					chat.filter = liveFilterAll
				} else {
					chat.filter = liveFilterVIPOnly
				}
			})
			pill("minimal", "极简模式", "极简", "隐藏等级与粉丝团勋章，仅显示清爽昵称与弹幕", a.liveMinimalBadges, func() {
				a.liveMinimalBadges = !a.liveMinimalBadges
				a.saveSettings()
			})
			if len(chat.mutedUsers) > 0 {
				mb := ui.ButtonBase(c.Key("unmute-all")).Height(22).PaddingX(7).Radius(11).Center().FocusRing(false).
					Background(pal.hover).Tooltip(tl("点击解除本场屏蔽的用户"))
				mb.Children(func() {
					ui.Text(c, tl(fmt.Sprintf("已屏蔽%d ×", len(chat.mutedUsers)))).FontSize(10.5).TextColor(pal.faint).SingleLine()
				})
				if mb.Clicked() {
					chat.mutedUsers = nil
				}
			}
		})
		ui.Box(c).Height(1).Background(pal.hairline)

		shown := a.filterDouyinLiveMessages(chat)
		// Track unread count while user is scrolled up or paused.
		scrolledUp := chat.scrollPaused || (chat.scroll.MaxY > 24 && chat.scroll.MaxY-chat.scroll.Y > 36)
		if len(shown) > chat.lastMsgCount && scrolledUp {
			chat.unreadWhileUp += len(shown) - chat.lastMsgCount
		} else if !scrolledUp {
			chat.unreadWhileUp = 0
		}
		chat.lastMsgCount = len(shown)

		ui.Column(c).Grow(1).MinHeight(0).Children(func() { // message stream + floating back-to-bottom pill
			if chat.status != "" || len(shown) == 0 {
				ui.Column(c).Grow(1).Center().Padding(20).Gap(10).Children(func() {
					filteredEmpty := chat.status == "" && len(chat.messages) > 0 && (chat.filter != liveFilterAll || a.liveHideGifts)
					empty := onOff(chat.status != "", chat.status, onOff(filteredEmpty, "当前筛选条件下暂无弹幕", "等待直播间实时弹幕…"))
					ui.Text(c, tl(empty)).FontSize(12.5).TextColor(pal.faint)
					if filteredEmpty {
						rst := ui.ButtonBase(c.Key("reset-filter")).Height(28).PaddingX(12).Radius(14).Center().FocusRing(false).
							Background(pal.hover).Border(1, pal.cardBorder).Label(tl("显示全部弹幕"))
						rst.Children(func() {
							ui.Text(c, tl("显示全部弹幕")).FontSize(11.5).FontWeight(boldWeight(600)).TextColor(pal.text).SingleLine()
						})
						if rst.Clicked() {
							chat.filter = liveFilterAll
							a.liveHideGifts = false
						}
					}
				})
			} else {
				listFoot(c)
				chatScroll(c.Key("messages"), &chat.scroll, 6, 3, !chat.scrollPaused, func() {
					for i, m := range shown {
						a.liveMessageLine(c, chat, i, m)
					}
				})
			}
			// Solid floating "back to latest" capsule when scrolled up or paused.
			if scrolledUp && len(shown) > 0 {
				ui.Row(c.Key("back-bottom-wrap")).Absolute().Left(0).Right(0).Bottom(10).Justify(ui.Center).PassThrough().Children(func() {
					label := "↓ 回到最新弹幕"
					if chat.unreadWhileUp > 0 {
						label = fmt.Sprintf("↓ %d 条新弹幕", chat.unreadWhileUp)
					}
					btn := ui.ButtonBase(c.Key("back-bottom")).Height(28).PaddingX(12).Radius(14).Center().FocusRing(false).
						Background(pal.accent).Shadow(0, 3, 10, 0, ui.RGBA(0, 0, 0, 0.22)).Label(tl("回到最新弹幕"))
					btn.Children(func() {
						ui.Text(c, tl(label)).FontSize(11.5).FontWeight(boldWeight(600)).TextColor(white).SingleLine()
					})
					if btn.Clicked() {
						chat.scrollPaused = false
						chat.unreadWhileUp = 0
						chat.scroll.Y = chat.scroll.MaxY
					}
				})
			}
		})
		a.liveCommentInput(c, chat)
	})
}

func (a *app) filterDouyinLiveMessages(chat *liveRoomView) []dy.LiveMessage {
	if len(chat.messages) == 0 {
		return nil
	}
	out := make([]dy.LiveMessage, 0, len(chat.messages))
	for _, m := range chat.messages {
		if len(chat.mutedUsers) > 0 && m.User != "" && chat.mutedUsers[m.User] {
			continue
		}
		if a.liveHideGifts && m.GiftCount > 0 {
			continue
		}
		switch chat.filter {
		case liveFilterChatOnly:
			if m.GiftCount > 0 {
				continue
			}
		case liveFilterGiftsOnly:
			if m.GiftCount <= 0 {
				continue
			}
		case liveFilterVIPOnly:
			if len(m.Badges) == 0 {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

func (a *app) liveMessageLine(c *ui.Context, chat *liveRoomView, idx int, msg dy.LiveMessage) {
	name := onOff(msg.User != "", msg.User, "观众")
	if msg.GiftCount > 0 {
		// Solid tinted gift card with left accent bar + gift icon (no liquid glass).
		giftText := fmt.Sprintf("%s 送出 %s ×%d", name, msg.Text, msg.GiftCount)
		ui.Row(c.Key(fmt.Sprintf("gift-%d-%d", msg.ID, idx))).Padding(6, 10).Gap(7).Radius(9).
			Background(pal.accent.Alpha(0.09)).Border(1, pal.accent.Alpha(0.22)).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Width(3).Height(16).Radius(2).Background(pal.accent)
			ui.Icon(c, iconGiftBox).Size(13, 13).TextColor(pal.accent)
			ui.Text(c, tl(giftText)).FontSize(12.5).FontWeight(boldWeight(600)).TextColor(pal.accent).Grow(1).Shrink(1).MinWidth(0)
		})
		return
	}

	isMine := msg.User == "我" || (a.me.Name != "" && msg.User == a.me.Name)
	row := ui.Row(c.Key(fmt.Sprintf("msg-%d-%d", msg.ID, idx))).Padding(5, 8).Gap(4).Radius(8).AlignItems(ui.Start)
	hovered := row.Hovered()
	if hovered {
		row.Background(pal.hover)
	} else if isMine {
		row.Background(pal.accent.Alpha(0.07))
	}
	row.Children(func() {
		nameSpan := name + "："
		bodySpans, pics := a.emojiSpans(msg.Text, 13, 0)
		prefix := make([]ui.Span, 0, 2*len(msg.Badges)+1+len(bodySpans))
		var label strings.Builder
		offset := 0
		if !a.liveMinimalBadges {
			for _, badge := range msg.Badges {
				// Sleek compact low-saturation badge pills for both light & dark themes.
				badgeText, background := pal.muted, pal.hover
				switch badge.Kind {
				case 1: // 荣誉等级
					badgeText, background = ui.Hex("#3b82f6"), ui.Hex("#3b82f6").Alpha(0.13)
				case 7: // 粉丝团灯牌
					badgeText, background = ui.Hex("#ec4899"), ui.Hex("#ec4899").Alpha(0.13)
				default:
					badgeText, background = ui.Hex("#8b5cf6"), ui.Hex("#8b5cf6").Alpha(0.13)
				}
				prefix = append(prefix, ui.Span{
					Text: badge.Label, Size: 9.5, Weight: boldWeight(600), Color: badgeText,
					Background: background, Radius: 4, PaddingX: 4, PaddingY: 1,
				}, ui.Span{Text: " "})
				label.WriteString(badge.Label)
				label.WriteByte(' ')
				offset += utf8.RuneCountInString(badge.Label) + 1
			}
		}
		userInk := onOff(isMine, pal.accent, onOff(pal.dark, ui.Hex("#94a3b8"), ui.Hex("#64748b")))
		prefix = append(prefix, ui.Span{
			Text:   nameSpan,
			Weight: boldWeight(600),
			Color:  userInk,
		})
		label.WriteString(nameSpan)
		label.WriteString(msg.Text)
		offset += utf8.RuneCountInString(nameSpan)

		ui.RichText(c, append(prefix, bodySpans...)...).FontSize(13).TextColor(pal.text).Label(tl(label.String())).
			Grow(1).Shrink(1).MinWidth(0).
			DrawObjects(func(p *ui.Painter, at int, r ui.Rect) { pics.draw(p, at-offset, r) })

		// Zero-reflow floating hover micro-actions (@TA, 复制, 屏蔽)
		if hovered {
			ui.Row(c.Key("acts")).Absolute().Right(6).Top(3).Padding(2, 4).Gap(3).Radius(12).
				Background(pal.raised).Border(1, pal.cardBorder).Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.12)).
				AlignItems(ui.Center).Children(func() {
				microBtn := func(k, txt, tip string, danger bool, fn func()) {
					mb := ui.ButtonBase(c.Key(k)).Height(20).PaddingX(6).Radius(10).Center().FocusRing(false).
						Tooltip(tl(tip))
					col := onOff(danger, commentLinkColor, pal.muted)
					if mb.Hovered() {
						mb.Background(pal.hover)
						col = onOff(danger, commentLinkColor, pal.accent)
					}
					mb.Children(func() {
						ui.Text(c, tl(txt)).FontSize(10.5).FontWeight(boldWeight(600)).TextColor(col).SingleLine()
					})
					if mb.Clicked() {
						fn()
					}
				}
				if chat.signedIn && msg.User != "" {
					microBtn("at", "@", "回复 @"+msg.User, false, func() {
						mention := "@" + msg.User + " "
						if !strings.HasPrefix(chat.draft, mention) {
							chat.draft = mention + chat.draft
						}
						chat.input.RequestFocus(c)
					})
				}
				microBtn("cp", "复制", "复制这条弹幕", false, func() {
					copyText(msg.Text)
					a.toast = "已复制弹幕"
				})
				if msg.User != "" {
					microBtn("mute", "屏蔽", "本场屏蔽 "+msg.User, true, func() {
						if chat.mutedUsers == nil {
							chat.mutedUsers = make(map[string]bool)
						}
						chat.mutedUsers[msg.User] = true
						a.toast = "本场已屏蔽 " + msg.User
					})
				}
			})
		}
	})
}

func (a *app) liveCommentInput(c *ui.Context, chat *liveRoomView) {
	a.liveCommentInputKey(c, chat, "compose", false)
}

func (a *app) liveFullscreenCommentInput(c *ui.Context, width, barHeight float32) {
	chat := a.liveChat
	if chat == nil || !a.liveFullscreenCompose {
		return
	}
	cardWidth := min(float32(520), max(float32(300), width-32))
	// Solid dark floating card (no liquid glass) + capsule composer.
	ui.Column(c.Key("live-fullscreen-compose")).Absolute().Left(0).Right(0).Bottom(barHeight + 10).
		AlignItems(ui.Center).ZIndex(20).Children(func() {
		ui.Column(c.Key("live-fullscreen-compose-card")).Width(cardWidth).Radius(18).
			Padding(10, 12, 6, 12).Gap(4).Background(ui.Hex("#181a20")).Border(1, ui.RGBA(255, 255, 255, 0.14)).
			Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.45)).Children(func() {
			ui.Row(c.Key("live-fullscreen-compose-head")).PaddingX(4).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(ui.Hex("#22c55e"))
				ui.Text(c, tl("全屏发送弹幕")).Padding(0, 0, 0, 6).FontSize(12).FontWeight(boldWeight(600)).TextColor(white).Grow(1)
				if iconButton(c.Key("live-fullscreen-compose-close"), iconClose, 14, white.Alpha(0.75), "关闭全屏弹幕输入").Clicked() {
					a.toggleLiveFullscreenCompose(c)
				}
			})
			a.liveCommentInputKey(c, chat, "fullscreen-compose", true)
		})
	})
}

func (a *app) liveCommentInputKey(c *ui.Context, chat *liveRoomView, key string, darkSurface bool) {
	a.liveCapsuleComposer(c, liveCapsuleComposerSpec{
		Key:         key,
		SignedIn:    chat.signedIn,
		Draft:       &chat.draft,
		Input:       &chat.input,
		Sending:     chat.sending,
		SendDisabled: chat.send == nil,
		MaxRunes:    dy.LiveCommentLimit,
		Placeholder: "说点什么…",
		InputLabel:  "直播评论内容",
		SendLabel:   "发送直播评论",
		ErrorText:   chat.sendError,
		QuickOpen:   &chat.quickOpen,
		DarkSurface: darkSurface,
		OnChanged: func() {
			chat.sendError = ""
			a.keepLiveRoom()
		},
		OnSend: func() {
			a.sendLiveComment(chat)
		},
		OnQuickSend: func(phrase string) {
			chat.draft = phrase
			chat.quickOpen = false
			a.sendLiveComment(chat)
		},
		OnGift: func() {
			if chat.signedIn {
				a.openLiveGifts(chat)
			} else {
				a.openLogin()
			}
		},
		OnLogin: func() {
			a.openLogin()
		},
	})
}

func (a *app) sendLiveComment(chat *liveRoomView) {
	if !a.signedIn || chat.send == nil || chat.sending {
		return
	}
	draft := chat.draft
	text := strings.TrimSpace(draft)
	if n := utf8.RuneCountInString(text); n == 0 || n > dy.LiveCommentLimit {
		return
	}
	a.joinLiveRoom(chat, 0)
	chat.sending, chat.sendError = true, ""
	send := chat.send
	go func() {
		msg, err := send(text)
		a.post(func() {
			if a.liveChat != chat {
				return
			}
			chat.sending = false
			if err != nil {
				chat.sendError = err.Error()
				return
			}
			if chat.draft == draft {
				chat.draft = ""
			}
			if a.liveFullscreenCompose {
				a.closeLiveFullscreenCompose()
			}
			p := a.cur()
			if msg.ID != 0 && p.plays() && p.idx < len(p.list) && p.list[p.idx].v.Live == chat.room {
				if msg.Text == "" {
					msg.Text = text
				}
				if msg.User == "" {
					msg.User = a.me.Name
				}
				a.addLiveMessages(chat, p.list[p.idx], []dy.LiveMessage{msg}, time.Now())
			}
		})
	}()
}
