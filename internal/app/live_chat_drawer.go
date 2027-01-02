package app

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	livepkg "douyin/internal/live"
)

type liveChatKind uint8

const (
	liveChatMessage liveChatKind = iota
	liveChatGift
	liveChatSuperChat
	liveChatNotice
)

// liveChatItem is one platform-agnostic entry in a live room's interaction drawer.
type liveChatItem struct {
	Key        any
	Kind       liveChatKind
	User       string
	UserColor  uint32 // optional 0xRRGGBB accent for User
	Badge      string // optional short pill before User (fan medal, platform, or role)
	BadgeColor uint32 // optional 0xRRGGBB accent for Badge
	Text       string
	Color      uint32  // optional 0xRRGGBB accent for Text; 0 or 0xffffff uses pal.text
	GiftName   string  // gift title for liveChatGift
	GiftNum    int     // gift count for liveChatGift
	Price      float64 // SuperChat amount in CNY (0 when omitted)
}

// liveChatDrawerSpec configures a reusable live interaction sidebar shared across
// live streaming platforms (Bilibili Live, Live Hub, etc.).
type liveChatDrawerSpec struct {
	Key                 string
	Width               float32
	Header              func() // optional custom header (e.g. theater anchor bar)
	Title               string
	Connected           bool
	StatusText          string
	OnlineLabel         string // optional popularity / online viewer label
	OnClose             func()
	CloseLabel          string
	List                *ui.ListState
	Items               []liveChatItem
	EmptyOnlineText     string
	EmptyConnectingText string
	// SubHeader, when set, is a row under the header: MyLive's #1–#4, which
	// put the chat on another cell.
	SubHeader func()

	// Bottom composer bar: active when OnSend != nil, Draft != nil, and
	// (CanSend == nil || CanSend()). When inactive, renders ReadOnlyHint if
	// non-empty, or hides the bottom bar completely.
	CanSend      func() bool
	OnSend       func()
	Draft        *string
	Input        *ui.Handle
	Sending      bool
	Placeholder  string
	ReadOnlyHint string
	// ReadOnlyAction, with its label, is a button at the read-only hint's
	// right: 去登录 where signing in lets the chat send.
	ReadOnlyAction      func()
	ReadOnlyActionLabel string
}

// liveCapsuleComposerSpec configures the unified zero-glass capsule input bar
// shared by Douyin Live, Douyin Fullscreen Live Compose, Bilibili Live, and Live Hub.
type liveCapsuleComposerSpec struct {
	Key          string
	SignedIn     bool
	Draft        *string
	Input        *ui.Handle
	Sending      bool
	SendDisabled bool
	MaxRunes     int // 0 for no client-side rune cap
	Placeholder  string
	InputLabel   string
	SendLabel    string
	ErrorText    string
	QuickOpen    *bool // optional external toggle for quick-phrase/emoji popover
	DarkSurface  bool  // true inside fullscreen dark overlay card
	OnChanged    func()
	OnSend       func()
	OnQuickSend  func(phrase string)
	OnGift       func()
	OnLogin      func()
	LoginHint    string
	LoginLabel   string
}

var (
	liveQuickPhrases = []string{"666", "哈哈哈", "主播牛逼", "来了", "离谱", "泪目", "太强了", "冲冲冲"}
	liveQuickEmojis  = []string{"😂", "🔥", "👍", "❤️", "👏", "🎉", "😭", "😎", "🤣", "✨", "💯", "🙏"}
)

// liveCapsuleComposer renders a solid, zero-glass, full-pill capsule composer
// with an integrated quick-phrase/emoji popover trigger on the left and an
// embedded pill send button on the right.
func (a *app) liveCapsuleComposer(c *ui.Context, spec liveCapsuleComposerSpec) {
	key := spec.Key
	if key == "" {
		key = "live-capsule"
	}
	surfaceBg := pal.raised
	pillBg := pal.hover
	pillBorder := pal.cardBorder
	textCol := pal.text
	mutedCol := pal.muted
	faintCol := pal.faint
	if spec.DarkSurface {
		surfaceBg = ui.Hex("#181a20")
		pillBg = ui.Hex("#242731")
		pillBorder = ui.RGBA(255, 255, 255, 0.16)
		textCol = white
		mutedCol = white.Alpha(0.76)
		faintCol = white.Alpha(0.48)
	}

	if !spec.DarkSurface {
		ui.Box(c).Height(1).Background(pal.hairline)
	}

	wrap := ui.Column(c.Key(key)).Padding(8, 12, 10, 12).Gap(6)
	wrap.Children(func() {
		if !spec.SignedIn {
			hint := spec.LoginHint
			if hint == "" {
				hint = "登录后即可发弹幕与互动"
			}
			btnLabel := spec.LoginLabel
			if btnLabel == "" {
				btnLabel = "登录后发评论"
			}
			ui.Row(c.Key(key+"-login-pill")).Height(40).Padding(4, 5, 4, 14).Gap(8).Radius(20).
				Background(pillBg).Border(1, pillBorder).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl(hint)).FontSize(12).TextColor(mutedCol).SingleLine().Grow(1).Shrink(1).MinWidth(0)
				if spec.OnLogin != nil {
					lb := ui.ButtonBase(c.Key("login")).Height(30).PaddingX(12).Radius(15).Center().FocusRing(false).
						Background(pal.accent).Label(tl(btnLabel))
					if lb.Hovered() {
						lb.Background(pal.accent.Alpha(0.88))
					}
					lb.Children(func() {
						ui.Text(c, tl(btnLabel)).FontSize(12).FontWeight(boldWeight(600)).TextColor(white).SingleLine()
					})
					if lb.Clicked() {
						spec.OnLogin()
					}
				}
			})
			return
		}

		// Manage popover open state locally if caller didn't supply a pointer.
		localQuick := ui.Local(wrap, "quickOpen", func() bool { return false })
		quickPtr := spec.QuickOpen
		if quickPtr == nil {
			quickPtr = localQuick
		}

		// Solid quick-phrase & emoji picker panel above the capsule when open.
		if *quickPtr {
			ui.Column(c.Key(key+"-quick-panel")).Padding(8, 10).Gap(6).Radius(12).
				Background(surfaceBg).Border(1, pillBorder).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tl("快捷弹幕 · 点一下直发")).FontSize(11).FontWeight(boldWeight(600)).TextColor(faintCol).Grow(1)
					if iconButton(c.Key(key+"-quick-close"), iconClose, 12, mutedCol, "关闭快捷弹幕").Clicked() {
						*quickPtr = false
					}
				})
				ui.Row(c.Key(key+"-phrases")).Wrap().Gap(5).Children(func() {
					for i, phrase := range liveQuickPhrases {
						pb := ui.ButtonBase(c.Key(fmt.Sprintf("qp-%d", i))).Height(24).PaddingX(9).Radius(12).Center().FocusRing(false).
							Background(pillBg).Border(1, pillBorder).Label(tl(phrase))
						if pb.Hovered() {
							pb.Background(pal.accent.Alpha(0.14)).Border(1, pal.accent.Alpha(0.45))
						}
						pb.Children(func() {
							ui.Text(c, tl(phrase)).FontSize(11.5).TextColor(onOff(pb.Hovered(), pal.accent, textCol)).SingleLine()
						})
						if pb.Clicked() {
							if spec.OnQuickSend != nil && !spec.SendDisabled && !spec.Sending {
								spec.OnQuickSend(phrase)
							} else if spec.Draft != nil {
								*spec.Draft += phrase
								if spec.OnChanged != nil {
									spec.OnChanged()
								}
							}
						}
					}
				})
				ui.Row(c.Key(key+"-emojis")).Wrap().Gap(4).Children(func() {
					for i, emo := range liveQuickEmojis {
						eb := ui.ButtonBase(c.Key(fmt.Sprintf("qe-%d", i))).Size(26, 26).Radius(13).Center().FocusRing(false).
							Background(pillBg).Label(emo)
						if eb.Hovered() {
							eb.Background(pal.accent.Alpha(0.16))
						}
						eb.Children(func() {
							ui.Text(c, emo).FontSize(13).SingleLine()
						})
						if eb.Clicked() && spec.Draft != nil {
							*spec.Draft += emo
							if spec.OnChanged != nil {
								spec.OnChanged()
							}
							if spec.Input != nil {
								spec.Input.RequestFocus(c)
							}
						}
					}
				})
			})
		}

		// Main full-pill capsule container (Height 40, Radius 20, solid fill, no glass).
		placeholder := spec.Placeholder
		if placeholder == "" {
			placeholder = "说点什么…"
		}
		inputLabel := spec.InputLabel
		if inputLabel == "" {
			inputLabel = "直播弹幕输入框"
		}
		sendLabel := spec.SendLabel
		if sendLabel == "" {
			sendLabel = "发送"
		}

		draftText := ""
		if spec.Draft != nil {
			draftText = *spec.Draft
		}
		n := utf8.RuneCountInString(strings.TrimSpace(draftText))
		overLimit := spec.MaxRunes > 0 && n > spec.MaxRunes
		disabled := spec.SendDisabled || spec.Sending || n == 0 || overLimit

		focused := spec.Input != nil && spec.Input.Focused(c)
		borderColor := pillBorder
		if overLimit {
			borderColor = commentLinkColor
		} else if focused {
			borderColor = pal.accent
		}

		ui.Row(c.Key(key+"-bar")).Gap(7).AlignItems(ui.Center).Children(func() {
			ui.Row(c.Key(key+"-pill")).Grow(1).Shrink(1).MinWidth(0).Height(40).Padding(4, 5, 4, 6).Gap(6).Radius(20).Clip().
				Background(pillBg).Border(onOff(focused || overLimit, float32(1.5), 1), borderColor).AlignItems(ui.Center).Children(func() {
				// Left: Quick-phrase & emoji circular toggle button
				qBtn := ui.ButtonBase(c.Key(key+"-quick-toggle")).Size(30, 30).Radius(15).Center().FocusRing(false).
					Label(tl("快捷弹幕与表情")).Tooltip(tl("快捷弹幕与常用表情"))
				qActive := *quickPtr
				if qActive {
					qBtn.Background(pal.accent.Alpha(0.16))
				} else if qBtn.Hovered() {
					qBtn.Background(surfaceBg)
				}
				qBtn.Children(func() {
					ui.Icon(c, iconSmile).Size(16, 16).TextColor(onOff(qActive, pal.accent, mutedCol))
				})
				if qBtn.Clicked() {
					*quickPtr = !*quickPtr
				}

				// Center: Borderless text input inside the capsule
				in := ui.TextInputBase(c.Key(key+"-input"), spec.Draft).Grow(1).Shrink(1).MinWidth(0).
					Height(30).PaddingX(2).FontSize(13).TextColor(textCol).Placeholder(tl(placeholder)).
					PlaceholderColor(faintCol).Label(tl(inputLabel))
				if spec.Input != nil {
					in.Bind(spec.Input)
				}
				if in.Changed() && spec.OnChanged != nil {
					spec.OnChanged()
				}

				// Subtle rune counter when user is near/over limit
				if spec.MaxRunes > 0 && n >= spec.MaxRunes*3/4 {
					ui.Text(c, fmt.Sprintf("%d/%d", n, spec.MaxRunes)).FontSize(10.5).
						TextColor(onOff(overLimit, commentLinkColor, faintCol)).SingleLine()
				}

				// Right: Embedded solid pill Send button
				sendBtn := ui.ButtonBase(c.Key(key+"-send")).Height(30).PaddingX(13).Radius(15).Center().
					FocusRing(false).Disabled(disabled).Label(tl(sendLabel))
				if disabled {
					sendBtn.Background(onOff(spec.DarkSurface, ui.RGBA(255, 255, 255, 0.12), pal.cardBorder))
				} else {
					sendBtn.Background(onOff(sendBtn.Hovered(), pal.accent.Alpha(0.88), pal.accent))
				}
				sendBtn.Children(func() {
					sendTxtCol := onOff(disabled, faintCol, white)
					ui.Text(c, tl(onOff(spec.Sending, "发送中…", "发送"))).FontSize(12).FontWeight(boldWeight(600)).
						TextColor(sendTxtCol).SingleLine()
				})
				if ((in.Submitted() && !in.Composing()) || sendBtn.Clicked()) && !disabled && spec.OnSend != nil {
					*quickPtr = false
					spec.OnSend()
				}
			})
			if spec.OnGift != nil && !spec.DarkSurface {
				gBtn := ui.ButtonBase(c.Key(key+"-gift-shortcut")).Size(38, 38).Radius(19).Center().FocusRing(false).
					Background(pal.accent.Alpha(0.13)).Border(1, pal.accent.Alpha(0.28)).
					Label(tl("快捷送礼")).Tooltip(tl("送出礼物"))
				if gBtn.Hovered() {
					gBtn.Background(pal.accent.Alpha(0.22))
				}
				gBtn.Children(func() {
					ui.Icon(c, iconGiftBox).Size(17, 17).TextColor(pal.accent)
				})
				if gBtn.Clicked() {
					spec.OnGift()
				}
			}
		})

		if overLimit {
			ui.Text(c, tl(fmt.Sprintf("最多 %d 个字，已输入 %d 个", spec.MaxRunes, n))).PaddingX(8).FontSize(11).TextColor(commentLinkColor)
		} else if spec.ErrorText != "" {
			ui.Text(c, tl(spec.ErrorText)).PaddingX(8).FontSize(11).TextColor(commentLinkColor)
		}
	})
}

func liveChatRGB(rgb uint32, fallback ui.Color) ui.Color {
	c := normalizeDanmakuColor(rgb)
	if c == 0 {
		return fallback
	}
	return ui.RGB(uint8(c>>16), uint8(c>>8), uint8(c))
}

type drawerLocalState struct {
	filter       liveChatFilter
	scrollPaused bool
	mutedUsers   map[string]bool
	quickOpen    bool
}

func (a *app) liveChatDrawer(c *ui.Context, spec liveChatDrawerSpec) {
	key := spec.Key
	if key == "" {
		key = "live-chat-drawer"
	}
	width := spec.Width
	if width <= 0 {
		width = 332
	}
	root := a.panelWidth(ui.Column(c.Key(key)), width).Radius(12).Clip().Background(pal.raised).Border(1, pal.cardBorder)
	st := ui.Local(root, "drawerState", func() drawerLocalState { return drawerLocalState{} })

	// Keep drawer filter synced with global a.liveHideGifts setting.
	if a.liveHideGifts && st.filter == liveFilterAll {
		st.filter = liveFilterChatOnly
	} else if !a.liveHideGifts && st.filter == liveFilterChatOnly {
		st.filter = liveFilterAll
	}

	root.Children(func() {
		if spec.Header != nil {
			spec.Header()
		} else {
			title := spec.Title
			if title == "" {
				title = "直播互动"
			}
			dotColor := pal.faint
			statusText := "连接中…"
			if spec.Connected {
				dotColor = ui.Hex("#22c55e")
				statusText = "弹幕已连接"
			}
			if spec.StatusText != "" {
				statusText = spec.StatusText
			}
			closeLabel := spec.CloseLabel
			if closeLabel == "" {
				closeLabel = "收起互动栏"
			}
			ui.Row(c.Key(key+"-head")).Height(44).PaddingX(14).Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(7, 7).Radius(4).Background(dotColor)
				ui.Text(c, tl(title)).FontSize(14).FontWeight(boldWeight(700)).TextColor(pal.strong).SingleLine()
				ui.Text(c, tl(statusText)).FontSize(11).TextColor(pal.faint).SingleLine()
				if spec.OnlineLabel != "" {
					ui.Text(c, tl(spec.OnlineLabel)).FontSize(11).TextColor(pal.faint).SingleLine()
				}
				ui.Spacer(c)
				pauseTip := onOff(st.scrollPaused, "恢复自动滚动", "暂停滚动")
				if iconButton(c.Key(key+"-pause"), onOff(st.scrollPaused, iconPlay, iconPause), 13,
					onOff(st.scrollPaused, pal.accent, pal.muted), pauseTip).Tooltip(tl(pauseTip)).Clicked() {
					st.scrollPaused = !st.scrollPaused
				}
				if spec.OnClose != nil {
					if iconButton(c.Key(key+"-close"), iconClose, 14, pal.muted, closeLabel).Clicked() {
						spec.OnClose()
					}
				}
			})
		}
		if spec.SubHeader != nil {
			spec.SubHeader()
		}

		// Solid filter capsule strip (consistent with Douyin live panel).
		ui.Row(c.Key(key+"-filters")).Padding(0, 14, 9, 14).Gap(6).AlignItems(ui.Center).Children(func() {
			pill := func(pk, label string, active bool, onClick func()) {
				b := ui.ButtonBase(c.Key(key+"-flt-"+pk)).Height(24).PaddingX(9).Radius(12).Center().FocusRing(false).
					Role(ui.RoleSwitch).Checked(active).Label(tl(label))
				bg := onOff(active, pal.accent, pal.hover)
				if !active && b.Hovered() {
					bg = pal.cardBorder
				}
				b.Background(bg).Children(func() {
					ui.Text(c, tl(label)).FontSize(11.5).FontWeight(boldWeight(onOff(active, 600, 500))).
						TextColor(onOff(active, white, pal.muted)).SingleLine()
				})
				if b.Clicked() {
					onClick()
				}
			}
			pill("all", "全部", st.filter == liveFilterAll && !a.liveHideGifts, func() {
				st.filter = liveFilterAll
				a.liveHideGifts = false
			})
			pill("hide-gifts", "屏蔽礼物", a.liveHideGifts, func() {
				a.liveHideGifts = !a.liveHideGifts
				if a.liveHideGifts {
					st.filter = liveFilterChatOnly
				} else if st.filter == liveFilterChatOnly {
					st.filter = liveFilterAll
				}
			})
			pill("gifts", "仅礼物", st.filter == liveFilterGiftsOnly && !a.liveHideGifts, func() {
				a.liveHideGifts = false
				if st.filter == liveFilterGiftsOnly {
					st.filter = liveFilterAll
				} else {
					st.filter = liveFilterGiftsOnly
				}
			})
			pill("vip", "高牌", st.filter == liveFilterVIPOnly, func() {
				if st.filter == liveFilterVIPOnly {
					st.filter = liveFilterAll
				} else {
					st.filter = liveFilterVIPOnly
				}
			})
			pill("minimal", "极简", a.liveMinimalBadges, func() {
				a.liveMinimalBadges = !a.liveMinimalBadges
				a.saveSettings()
			})
			if len(st.mutedUsers) > 0 {
				ui.Spacer(c)
				mb := ui.ButtonBase(c.Key(key+"-unmute")).Height(22).PaddingX(7).Radius(11).Center().FocusRing(false).
					Background(pal.hover).Tooltip(tl("点击解除本场屏蔽的用户"))
				mb.Children(func() {
					ui.Text(c, tl(fmt.Sprintf("已屏蔽%d ×", len(st.mutedUsers)))).FontSize(10.5).TextColor(pal.faint).SingleLine()
				})
				if mb.Clicked() {
					st.mutedUsers = nil
				}
			}
		})
		ui.Box(c).Height(1).Background(pal.hairline)

		a.liveChatBodyWithState(c, key, spec, st)
	})
}

// liveChatBody is the drawer under its header: the lines, which follow the
// newest, and our unified zero-glass capsule composer or read-only hint.
func (a *app) liveChatBody(c *ui.Context, key string, spec liveChatDrawerSpec) {
	wrap := ui.Column(c.Key(key + "-body")).Grow(1).MinHeight(0)
	st := ui.Local(wrap, "drawerState", func() drawerLocalState { return drawerLocalState{} })
	wrap.Children(func() {
		a.liveChatBodyWithState(c, key, spec, st)
	})
}

func (a *app) liveChatBodyWithState(c *ui.Context, key string, spec liveChatDrawerSpec, st *drawerLocalState) {
	// Filter items according to global gift toggle, active filter pill, and local muted users.
	filtered := make([]liveChatItem, 0, len(spec.Items))
	for _, m := range spec.Items {
		if len(st.mutedUsers) > 0 && m.User != "" && st.mutedUsers[m.User] {
			continue
		}
		if a.liveHideGifts && m.Kind == liveChatGift {
			continue
		}
		switch st.filter {
		case liveFilterChatOnly:
			if m.Kind == liveChatGift {
				continue
			}
		case liveFilterGiftsOnly:
			if m.Kind != liveChatGift && m.Kind != liveChatSuperChat {
				continue
			}
		case liveFilterVIPOnly:
			if m.Badge == "" && m.Kind != liveChatSuperChat {
				continue
			}
		}
		filtered = append(filtered, m)
	}

	canSend := spec.OnSend != nil && spec.Draft != nil && (spec.CanSend == nil || spec.CanSend())

	if len(filtered) == 0 || spec.List == nil {
		emptyOnline := spec.EmptyOnlineText
		if emptyOnline == "" {
			emptyOnline = "等待直播间实时弹幕…"
		}
		emptyConnecting := spec.EmptyConnectingText
		if emptyConnecting == "" {
			emptyConnecting = "正在连接直播弹幕服务器…"
		}
		ui.Column(c).Grow(1).Center().Padding(20).Children(func() {
			ui.Text(c, tl(onOff(spec.Connected, emptyOnline, emptyConnecting))).FontSize(12.5).TextColor(pal.faint)
		})
	} else {
		items := filtered
		spec.List.FollowEnd = !st.scrollPaused
		spec.List.KeepOffset = st.scrollPaused
		spec.List.Key = func(row int) any {
			if row >= 0 && row < len(items) && items[row].Key != nil {
				return items[row].Key
			}
			return row
		}
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			ui.List(c.Key(key+"-list"), spec.List, len(items), func(row int) {
				a.liveChatRow(c, items[row], canSend, spec.Draft, spec.Input, st)
			}).Grow(1)
			if st.scrollPaused {
				ui.Row(c.Key(key+"-resume-wrap")).Absolute().Left(0).Right(0).Bottom(10).Justify(ui.Center).PassThrough().Children(func() {
					btn := ui.ButtonBase(c.Key(key+"-resume")).Height(28).PaddingX(12).Radius(14).Center().FocusRing(false).
						Background(pal.accent).Shadow(0, 3, 10, 0, ui.RGBA(0, 0, 0, 0.22)).Label(tl("回到最新弹幕"))
					btn.Children(func() {
						ui.Text(c, tl("↓ 恢复实时滚屏")).FontSize(11.5).FontWeight(boldWeight(600)).TextColor(white).SingleLine()
					})
					if btn.Clicked() {
						st.scrollPaused = false
					}
				})
			}
		})
	}

	// Unified zero-glass capsule composer at bottom.
	switch {
	case canSend:
		placeholder := spec.Placeholder
		if placeholder == "" {
			placeholder = "说点什么…"
		}
		a.liveCapsuleComposer(c, liveCapsuleComposerSpec{
			Key:         key + "-composer",
			SignedIn:    true,
			Draft:       spec.Draft,
			Input:       spec.Input,
			Sending:     spec.Sending,
			Placeholder: placeholder,
			InputLabel:  "直播弹幕输入框",
			SendLabel:   "发送",
			QuickOpen:   &st.quickOpen,
			OnSend:      spec.OnSend,
			OnQuickSend: func(phrase string) {
				*spec.Draft = phrase
				st.quickOpen = false
				spec.OnSend()
			},
		})
	case spec.ReadOnlyHint != "":
		a.liveCapsuleComposer(c, liveCapsuleComposerSpec{
			Key:        key + "-readonly",
			SignedIn:   false,
			LoginHint:  spec.ReadOnlyHint,
			LoginLabel: onOff(spec.ReadOnlyActionLabel != "", spec.ReadOnlyActionLabel, "去登录"),
			OnLogin:    spec.ReadOnlyAction,
		})
	}
}

func (a *app) liveChatRow(c *ui.Context, m liveChatItem, canSend bool, draft *string, input *ui.Handle, st *drawerLocalState) {
	kind := m.Kind
	body := m.Text
	if kind == liveChatMessage && strings.HasPrefix(body, "[SC]") {
		kind = liveChatSuperChat
		if trimmed := strings.TrimSpace(strings.TrimPrefix(body, "[SC]")); trimmed != "" {
			body = trimmed
		}
	}
	ui.Box(c).Padding(3, 10).Children(func() {
		switch kind {
		case liveChatSuperChat:
			scColor := ui.Hex("#f59e0b")
			tag := "[SC]"
			switch {
			case m.Price > 0:
				tag = "SC " + livepkg.FormatSuperChatPrice(m.Price)
			case m.Badge != "":
				tag = m.Badge
			}
			ui.Row(c).Padding(8, 10).Gap(8).Radius(8).Background(scColor.Alpha(0.12)).Border(1, scColor.Alpha(0.35)).AlignItems(ui.Start).Children(func() {
				ui.Box(c).Width(3).Height(28).Radius(2).Background(scColor)
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(3).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tl(m.User)).FontSize(12).FontWeight(boldWeight(700)).TextColor(pal.strong).SingleLine().Grow(1)
						ui.Text(c, tl(tag)).FontSize(11).FontWeight(boldWeight(700)).TextColor(scColor).SingleLine()
					})
					ui.Text(c, tl(body)).FontSize(12.5).TextColor(pal.text).MaxLines(4)
				})
			})
		case liveChatGift:
			notice := body
			if notice == "" {
				notice = fmt.Sprintf("%s 投喂了 %s ×%d", m.User, m.GiftName, max(1, m.GiftNum))
			}
			ui.Row(c).Padding(6, 10).Gap(8).Radius(8).Background(pal.accent.Alpha(0.09)).Border(1, pal.accent.Alpha(0.22)).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Width(3).Height(16).Radius(2).Background(pal.accent)
				ui.Text(c, tl(notice)).FontSize(12).FontWeight(boldWeight(600)).TextColor(pal.accent).MaxLines(2).Grow(1).Shrink(1).MinWidth(0)
			})
		case liveChatNotice:
			ui.Text(c, tl(strings.TrimSpace(m.User+" "+body))).Padding(2, 4).FontSize(11.5).TextColor(pal.faint).MaxLines(2)
		default:
			row := ui.Row(c).Padding(4, 6).Gap(4).Radius(8).AlignItems(ui.Start)
			hovered := row.Hovered()
			if hovered {
				row.Background(pal.hover)
			}
			row.Children(func() {
				textColor := normalizeDanmakuColor(m.Color)
				userColor := normalizeDanmakuColor(m.UserColor)
				showBadge := m.Badge != "" && !a.liveMinimalBadges
				if !showBadge && userColor == 0 && textColor == 0 && m.User == "" {
					ui.Text(c, tl(body)).FontSize(12.5).TextColor(pal.text).MaxLines(4).Grow(1).Shrink(1).MinWidth(0)
				} else {
					spans := make([]ui.Span, 0, 4)
					var label strings.Builder
					if showBadge {
						bc := liveChatRGB(m.BadgeColor, pal.accent)
						badgeTxt := tl(m.Badge)
						spans = append(spans,
							ui.Span{
								Text:       badgeTxt,
								Size:       9.5,
								Weight:     boldWeight(600),
								Color:      bc,
								Background: bc.Alpha(0.13),
								Radius:     4,
								PaddingX:   4,
								PaddingY:   1,
							},
							ui.Span{Text: " "},
						)
						label.WriteString(badgeTxt)
						label.WriteByte(' ')
					}
					if m.User != "" {
						userTxt := tl(m.User + "：")
						defaultUserInk := onOff(pal.dark, ui.Hex("#94a3b8"), ui.Hex("#64748b"))
						spans = append(spans, ui.Span{
							Text:   userTxt,
							Weight: boldWeight(600),
							Color:  liveChatRGB(userColor, defaultUserInk),
						})
						label.WriteString(userTxt)
					}
					bodyTxt := tl(body)
					spans = append(spans, ui.Span{
						Text:  bodyTxt,
						Color: liveChatRGB(textColor, pal.text),
					})
					label.WriteString(bodyTxt)
					ui.RichText(c, spans...).FontSize(12.5).TextColor(pal.text).MaxLines(4).
						Grow(1).Shrink(1).MinWidth(0).Label(tl(label.String()))
				}

				// Zero-reflow floating hover micro-actions: @TA, 复制, 屏蔽
				if hovered && st != nil {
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
						if canSend && draft != nil && m.User != "" {
							microBtn("at", "@", "回复 @"+m.User, false, func() {
								mention := "@" + m.User + " "
								if !strings.HasPrefix(*draft, mention) {
									*draft = mention + *draft
								}
								if input != nil {
									input.RequestFocus(c)
								}
							})
						}
						microBtn("cp", "复制", "复制这条弹幕", false, func() {
							copyText(body)
							a.toast = "已复制弹幕"
						})
						if m.User != "" {
							microBtn("mute", "屏蔽", "本场屏蔽 "+m.User, true, func() {
								if st.mutedUsers == nil {
									st.mutedUsers = make(map[string]bool)
								}
								st.mutedUsers[m.User] = true
								a.toast = "本场已屏蔽 " + m.User
							})
						}
					})
				}
			})
		}
	})
}
