package app

import (
	"errors"
	"fmt"
	"strings"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

var iconGiftBox = strokeIcon(`<rect x="3" y="8" width="18" height="4" rx="1"/><path d="M12 8v13"/><path d="M19 12v7a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2v-7"/><path d="M7.5 8a2.5 2.5 0 0 1 0-5A4.8 8 0 0 1 12 8a4.8 8 0 0 1 4.5-5 2.5 2.5 0 0 1 0 5"/>`)

type giftPriceTier uint8

const (
	giftTierAll giftPriceTier = iota
	giftTierSmall  // 1..10
	giftTierMedium // 11..99
	giftTierLuxury // 100..999
	giftTierSuper  // 1000+
)

type liveGiftPanel struct {
	open, loading, sending, unconfirmed bool
	items                               []dy.LiveGift
	selected                            dy.LiveGift
	tier                                giftPriceTier
	query                               string
	message                             string
	msgSuccess                          bool
	load                                func() ([]dy.LiveGift, error)
	send                                func(dy.LiveGift) error
}

func (a *app) openLiveGifts(chat *liveRoomView) {
	a.keepLiveRoom()
	a.joinLiveRoom(chat, 0)
	panel := &chat.gifts
	panel.open = true
	if panel.loading || panel.sending || panel.unconfirmed {
		return
	}
	panel.items, panel.selected = nil, dy.LiveGift{}
	panel.tier, panel.query = giftTierAll, ""
	panel.message, panel.msgSuccess = "", false
	if panel.load == nil {
		panel.message = "直播间还没准备好"
		return
	}
	panel.loading = true
	load := panel.load
	go func() {
		gifts, err := load()
		a.post(func() {
			if a.liveChat != chat {
				return
			}
			panel.loading = false
			if err != nil {
				panel.message = err.Error()
				return
			}
			panel.items = gifts
		})
	}()
}

func (a *app) confirmLiveGift(chat *liveRoomView) {
	panel := &chat.gifts
	if a.liveChat != chat || !a.signedIn || !chat.signedIn || !panel.open || panel.sending || panel.unconfirmed || panel.send == nil || panel.selected.ID == 0 {
		return
	}
	gift := panel.selected
	panel.sending, panel.message, panel.msgSuccess = true, "", false
	send := panel.send
	go func() {
		err := send(gift)
		a.post(func() {
			panel.sending, panel.selected = false, dy.LiveGift{}
			if err != nil {
				panel.unconfirmed = errors.Is(err, dy.ErrLiveGiftUnconfirmed)
				if panel.unconfirmed {
					panel.items = nil
				}
				panel.message = err.Error()
				panel.msgSuccess = false
			} else {
				panel.message = fmt.Sprintf("已送出 %s ×1", gift.Name)
				panel.msgSuccess = true
			}
			if a.liveChat != chat || !panel.open {
				a.toast = panel.message
			}
		})
	}()
}

func filterGiftsByTier(items []dy.LiveGift, tier giftPriceTier, query string) []dy.LiveGift {
	q := strings.ToLower(strings.TrimSpace(query))
	if tier == giftTierAll && q == "" {
		return items
	}
	out := make([]dy.LiveGift, 0, len(items))
	for _, g := range items {
		if q != "" && !strings.Contains(strings.ToLower(g.Name), q) && !strings.Contains(strings.ToLower(g.Category), q) {
			continue
		}
		switch tier {
		case giftTierSmall:
			if g.Price < 1 || g.Price > 10 {
				continue
			}
		case giftTierMedium:
			if g.Price < 11 || g.Price > 99 {
				continue
			}
		case giftTierLuxury:
			if g.Price < 100 || g.Price > 999 {
				continue
			}
		case giftTierSuper:
			if g.Price < 1000 {
				continue
			}
		}
		out = append(out, g)
	}
	return out
}

func (a *app) liveGiftDialog(c *ui.Context, chat *liveRoomView, author string) {
	p := &chat.gifts
	ui.DialogBase(c.Key("live-gifts"), &p.open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.48))
		panel.Width(468).Padding(0).Gap(0).Radius(16).Clip().
			Background(pal.raised).Border(1, pal.cardBorder).
			Shadow(0, 16, 44, 0, ui.RGBA(0, 0, 0, 0.28)).Label(tl("直播送礼"))

		// Header: gift accent icon + recipient + refresh + close
		ui.Row(c.Key("gift-head")).Height(52).PaddingX(18).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(28, 28).Radius(9).Center().Background(pal.accent.Alpha(0.14)).Children(func() {
				ui.Icon(c, iconGiftBox).Size(15, 15).TextColor(pal.accent)
			})
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, tl("送礼给 "+author)).FontSize(15).FontWeight(boldWeight(700)).TextColor(pal.strong).SingleLine()
				if len(p.items) > 0 && !p.loading {
					ui.Text(c, tl(fmt.Sprintf("共 %d 款可选礼物 · 选中后需二次确认扣钻", len(p.items)))).
						FontSize(11).TextColor(pal.faint).SingleLine()
				}
			})
			if !p.loading && !p.sending && !p.unconfirmed {
				refBtn := ui.ButtonBase(c.Key("reload-head")).Height(26).PaddingX(9).Radius(13).Center().FocusRing(false).
					Background(pal.hover).Label(tl("刷新礼物")).Tooltip(tl("重新读取直播间礼物列表"))
				if refBtn.Hovered() {
					refBtn.Background(pal.cardBorder)
				}
				refBtn.Children(func() {
					ui.Text(c, tl("刷新")).FontSize(11.5).FontWeight(boldWeight(500)).TextColor(pal.muted).SingleLine()
				})
				if refBtn.Clicked() {
					a.openLiveGifts(chat)
				}
			}
			if iconButton(c.Key("close"), iconClose, 16, pal.muted, "关闭送礼").Clicked() {
				p.open = false
				if !p.sending {
					p.selected = dy.LiveGift{}
				}
			}
		})
		ui.Box(c).Height(1).Background(pal.hairline)

		// Feedback / warning banner
		if p.message != "" {
			bannerBg := commentLinkColor.Alpha(0.11)
			bannerBd := commentLinkColor.Alpha(0.30)
			bannerInk := commentLinkColor
			if p.msgSuccess {
				okCol := ui.Hex("#16a34a")
				bannerBg = okCol.Alpha(0.12)
				bannerBd = okCol.Alpha(0.30)
				bannerInk = okCol
			} else if p.unconfirmed {
				warnCol := ui.Hex("#d97706")
				bannerBg = warnCol.Alpha(0.13)
				bannerBd = warnCol.Alpha(0.35)
				bannerInk = warnCol
			}
			ui.Row(c.Key("gift-msg")).Margin(12, 16, 0, 16).Padding(8, 12).Radius(10).
				Background(bannerBg).Border(1, bannerBd).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl(p.message)).FontSize(12.5).FontWeight(boldWeight(500)).TextColor(bannerInk).Grow(1)
			})
		}

		if p.unconfirmed {
			ui.Row(c).Padding(14, 18, 16, 18).Justify(ui.End).Children(func() {
				closeBtn := ui.ButtonBase(c.Key("unconfirmed-close")).Height(32).PaddingX(16).Radius(16).Center().FocusRing(false).
					Background(pal.hover).Label(tl("知道了"))
				closeBtn.Children(func() {
					ui.Text(c, tl("知道了")).FontSize(12.5).FontWeight(boldWeight(600)).TextColor(pal.text).SingleLine()
				})
				if closeBtn.Clicked() {
					p.open = false
				}
			})
			return
		}

		if p.loading {
			ui.Column(c).Height(200).Center().Gap(8).Children(func() {
				ui.Box(c).Size(36, 36).Radius(18).Center().Background(pal.accent.Alpha(0.12)).Children(func() {
					ui.Icon(c, iconGiftBox).Size(18, 18).TextColor(pal.accent)
				})
				ui.Text(c, tl("正在读取礼物…")).FontSize(13).TextColor(pal.muted)
			})
			return
		}

		if len(p.items) == 0 {
			ui.Column(c).Height(180).Center().Gap(10).Padding(16).Children(func() {
				ui.Text(c, tl("当前直播间暂未拉取到可送礼物")).FontSize(13).TextColor(pal.muted)
				reloadBtn := ui.ButtonBase(c.Key("reload")).Height(32).PaddingX(16).Radius(16).Center().FocusRing(false).
					Background(pal.accent).Label(tl("刷新礼物"))
				reloadBtn.Children(func() {
					ui.Text(c, tl("刷新礼物")).FontSize(12.5).FontWeight(boldWeight(600)).TextColor(white).SingleLine()
				})
				if reloadBtn.Clicked() {
					a.openLiveGifts(chat)
				}
			})
			return
		}

		// Search bar + 5-tier price filter capsules (ideal for full 50-100+ room gift catalogs!)
		if len(p.items) > 4 {
			ui.Column(c.Key("gift-controls")).Padding(10, 16, 4, 16).Gap(8).Children(func() {
				if len(p.items) > 8 {
					ui.Row(c.Key("gift-search-wrap")).Height(32).Padding(0, 10).Gap(6).Radius(16).
						Background(pal.hover).Border(1, pal.cardBorder).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, iconSearch).Size(13, 13).TextColor(pal.faint)
						ui.TextInputBase(c.Key("gift-search"), &p.query).Grow(1).Shrink(1).MinWidth(0).
							Height(26).FontSize(12).TextColor(pal.text).Placeholder(tl("搜索礼物名称（如 嘉年华、跑车、小心心）…")).
							PlaceholderColor(pal.faint).Label(tl("搜索礼物"))
						if p.query != "" {
							if iconButton(c.Key("gift-search-clear"), iconClose, 12, pal.faint, "清空礼物搜索").Clicked() {
								p.query = ""
							}
						}
					})
				}
				tiers := []struct {
					t     giftPriceTier
					label string
				}{
					{giftTierAll, "全部"},
					{giftTierSmall, "1~10 钻"},
					{giftTierMedium, "11~99 钻"},
					{giftTierLuxury, "100~999 钻"},
					{giftTierSuper, "1000+ 钻"},
				}
				ui.Row(c.Key("gift-tiers")).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
					for _, td := range tiers {
						cnt := len(filterGiftsByTier(p.items, td.t, p.query))
						if td.t != giftTierAll && cnt == 0 {
							continue
						}
						active := p.tier == td.t
						tb := ui.ButtonBase(c.Key(fmt.Sprintf("tier-%d", td.t))).Height(24).PaddingX(9).Radius(12).Center().FocusRing(false).
							Label(tl(td.label))
						bg := onOff(active, pal.accent, pal.hover)
						if !active && tb.Hovered() {
							bg = pal.cardBorder
						}
						tb.Background(bg).Children(func() {
							txt := td.label
							if td.t != giftTierAll {
								txt = fmt.Sprintf("%s %d", td.label, cnt)
							}
							ui.Text(c, tl(txt)).FontSize(11).FontWeight(boldWeight(onOff(active, 600, 500))).
								TextColor(onOff(active, white, pal.muted)).SingleLine()
						})
						if tb.Clicked() {
							p.tier = td.t
						}
					}
				})
			})
		}

		shown := filterGiftsByTier(p.items, p.tier, p.query)
		if len(shown) == 0 && p.query == "" {
			shown = p.items
			p.tier = giftTierAll
		}

		// 4-column visual gift card grid (3 full rows = 12 gifts visible at once!)
		const cols = 4
		rows := (len(shown) + cols - 1) / cols
		gridH := min(float32(344), max(float32(124), float32(rows)*114+16))
		amber := ui.Hex("#d97706")
		if pal.dark {
			amber = ui.Hex("#fbbf24")
		}
		if len(shown) == 0 {
			ui.Column(c).Height(160).Center().Gap(8).Children(func() {
				ui.Text(c, tl("没有找到匹配的礼物")).FontSize(12.5).TextColor(pal.faint)
				clr := ui.ButtonBase(c.Key("gift-reset-filter")).Height(26).PaddingX(12).Radius(13).Center().FocusRing(false).
					Background(pal.hover).Border(1, pal.cardBorder).Label(tl("显示全部礼物"))
				clr.Children(func() {
					ui.Text(c, tl("显示全部礼物")).FontSize(11.5).FontWeight(boldWeight(600)).TextColor(pal.text).SingleLine()
				})
				if clr.Clicked() {
					p.query, p.tier = "", giftTierAll
				}
			})
		} else {
			ui.Scroll(c.Key("list")).Height(gridH).Padding(10, 16, 12, 16).Children(func() {
				ui.Column(c).Gap(8).Children(func() {
					for r := 0; r < rows; r++ {
						ui.Row(c.Key(fmt.Sprintf("gift-row-%d", r))).Gap(8).Children(func() {
							for col := 0; col < cols; col++ {
								idx := r*cols + col
								if idx >= len(shown) {
									ui.Box(c).Grow(1).Basis(0)
									continue
								}
								gift := shown[idx]
								isSel := p.selected.ID == gift.ID
								label := fmt.Sprintf("%s · %d 钻", gift.Name, gift.Price)
								card := ui.ButtonBase(c.Key(fmt.Sprint(gift.ID))).Grow(1).Basis(0).MinWidth(0).Height(106).
									Padding(8, 6).Radius(12).Column().AlignItems(ui.Center).Justify(ui.Center).Gap(5).
									FocusRing(false).Disabled(p.send == nil || p.sending).Label(tl(label))
								if isSel {
									card.Background(pal.accent.Alpha(0.11)).Border(1.5, pal.accent)
								} else if card.Hovered() {
									card.Background(pal.hover).Border(1, pal.accent.Alpha(0.45))
								} else {
									card.Background(pal.hover.Alpha(0.65)).Border(1, pal.cardBorder)
								}
								card.Children(func() {
									if isSel {
										ui.Box(c).Absolute().Top(6).Right(6).Size(14, 14).Radius(7).Center().
											Background(pal.accent).PassThrough().Children(func() {
											ui.Text(c, "✓").FontSize(9.5).FontWeight(700).TextColor(white).SingleLine()
										})
									}
									var bmp *ui.Bitmap
									if gift.Icon != "" && a.img != nil {
										bmp = a.img.get(gift.Icon)
									}
									if bmp != nil {
										ui.Image(c, bmp).Size(44, 44).Fit(ui.Contain)
									} else {
										ui.Box(c).Size(42, 42).Radius(12).Center().
											Background(pal.accent.Alpha(onOff[float32](isSel, 0.18, 0.10))).Children(func() {
											ui.Icon(c, iconGiftBox).Size(20, 20).TextColor(pal.accent)
										})
									}
									ui.Text(c, tl(gift.Name)).FontSize(12).FontWeight(boldWeight(onOff(isSel, 700, 500))).
										TextColor(onOff(isSel, pal.strong, pal.text)).SingleLine()
									ui.Text(c, tl(fmt.Sprintf("%d 钻", gift.Price))).FontSize(11).FontWeight(boldWeight(600)).
										TextColor(amber).SingleLine()
								})
								if card.Clicked() {
									if isSel {
										p.selected = dy.LiveGift{}
									} else {
										p.selected = gift
										if !strings.HasPrefix(p.message, "已送出") {
											p.message, p.msgSuccess = "", false
										}
									}
								}
							}
						})
					}
				})
			})
		}

		// Fixed bottom confirmation footer (strict explicit confirmation before spending diamonds!)
		ui.Box(c).Height(1).Background(pal.hairline)
		ui.Row(c.Key("gift-footer")).MinHeight(58).Padding(10, 16).Gap(10).AlignItems(ui.Center).
			Background(onOff(pal.dark, ui.Hex("#14171f"), ui.Hex("#f8f9fc"))).Children(func() {
			if p.selected.ID == 0 {
				ui.Text(c, tl("点击上方礼物卡片选择，确认后才会扣钻送出")).
					FontSize(12).TextColor(pal.faint).Grow(1).Shrink(1).MinWidth(0)
				return
			}
			var selBmp *ui.Bitmap
			if p.selected.Icon != "" && a.img != nil {
				selBmp = a.img.get(p.selected.Icon)
			}
			if selBmp != nil {
				ui.Image(c, selBmp).Size(30, 30).Fit(ui.Contain)
			} else {
				ui.Box(c).Size(28, 28).Radius(8).Center().Background(pal.accent.Alpha(0.14)).Children(func() {
					ui.Icon(c, iconGiftBox).Size(15, 15).TextColor(pal.accent)
				})
			}
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, tl(fmt.Sprintf("%s ×1 · 扣除 %d 钻", p.selected.Name, p.selected.Price))).
					FontSize(13).FontWeight(boldWeight(700)).TextColor(commentLinkColor).SingleLine()
				ui.Text(c, tl("点击右侧按钮确认送出")).FontSize(10.5).TextColor(pal.faint).SingleLine()
			})
			cancelBtn := ui.ButtonBase(c.Key("cancel")).Height(32).PaddingX(12).Radius(16).Center().FocusRing(false).
				Disabled(p.sending).Background(pal.hover).Border(1, pal.cardBorder).Label(tl("取消"))
			if cancelBtn.Hovered() && !p.sending {
				cancelBtn.Background(pal.cardBorder)
			}
			cancelBtn.Children(func() {
				ui.Text(c, tl("取消")).FontSize(12).FontWeight(boldWeight(500)).TextColor(pal.muted).SingleLine()
			})
			if cancelBtn.Clicked() {
				p.selected = dy.LiveGift{}
			}
			confirmBtn := ui.ButtonBase(c.Key("confirm")).Height(32).PaddingX(16).Radius(16).Center().FocusRing(false).
				Disabled(p.sending).Background(pal.accent).Label(tl(onOff(p.sending, "发送中…", "确认送出")))
			if confirmBtn.Hovered() && !p.sending {
				confirmBtn.Background(pal.accent.Alpha(0.88))
			}
			confirmBtn.Children(func() {
				ui.Text(c, tl(onOff(p.sending, "发送中…", "确认送出"))).FontSize(12.5).FontWeight(boldWeight(700)).
					TextColor(white).SingleLine()
			})
			if confirmBtn.Clicked() {
				a.confirmLiveGift(chat)
			}
		})
	})
}
