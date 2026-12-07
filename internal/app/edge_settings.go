package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/media"
)

func (a *app) syncEdgeTurboConfig() {
	urlStr := strings.TrimSpace(a.edgeURL)
	if urlStr == "" {
		urlStr = media.DefaultEdgeBaseURL
	}
	vm := strings.TrimSpace(a.edgeVideoMode)
	if vm == "" {
		vm = media.DefaultEdgeVideoMode
	}
	media.SetEdgeConfig(!a.edgeOff, urlStr, strings.TrimSpace(a.edgeToken), vm)
}

func (a *app) edgeTurboSettings(
	c *ui.Context,
	group func(title string, body func()),
	row func(title, desc string, control func()),
) {
	if a.edgeURL == "" {
		cfg := media.GetEdgeConfig()
		a.edgeURL = cfg.BaseURL
		a.edgeToken = cfg.Token
		a.edgeVideoMode = cfg.VideoMode
	}

	group("边缘加速引擎（Edge Turbo v4）", func() {
		row("启用边缘加速", "国内优先本地就近 DNS + 并发竞速拨号，海外源与故障 CDN 自动切边缘预取", func() {
			on := !a.edgeOff
			if ui.Switch(c.Key("edgeEnabled"), &on).Label(tl("边缘加速开关")).Changed() {
				a.edgeOff = !on
				a.syncEdgeTurboConfig()
				a.toast = onOff(on, "已启用 Edge Turbo v4 边缘加速", "已切换回纯本地直连")
			}
		})

		row("视频加速策略", "智能：海外源走边缘预取 + 全部白名单 CDN 故障自动切边缘", func() {
			modes := []struct{ id, label string }{
				{"smart", "智能"},
				{"all", "全量"},
				{"off", "仅DNS"},
			}
			labels := []string{"智能", "全量", "仅DNS"}
			curLabel := "智能"
			for _, m := range modes {
				if m.id == a.edgeVideoMode {
					curLabel = m.label
				}
			}
			if trSelect(c.Key("edgeVideoMode"), &curLabel, labels).Width(120).Label(tl("视频加速策略")).Changed() {
				for _, m := range modes {
					if m.label == curLabel {
						a.edgeVideoMode = m.id
						a.syncEdgeTurboConfig()
						a.toast = "视频边缘加速策略已切换为：" + curLabel
						break
					}
				}
			}
		})

		row("边缘节点与密码", "默认 https://edge.661299.xyz，留空恢复默认节点", func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.TextInput(c.Key("edgeUrl"), &a.edgeURL).Width(170).Height(28).
					Placeholder(media.DefaultEdgeBaseURL).Label(tl("边缘节点地址"))
				ui.TextInput(c.Key("edgeToken"), &a.edgeToken).Width(92).Height(28).
					Placeholder(tl("Token")).Label(tl("边缘鉴权密码"))
				if ui.Button(c.Key("edgeApply"), tl("保存")).Clicked() {
					a.syncEdgeTurboConfig()
					a.toast = "已保存边缘加速配置"
				}
			})
		})

		statusDesc := a.edgeStatusLine
		if statusDesc == "" {
			cfg := media.GetEdgeConfig()
			statusDesc = fmt.Sprintf("已缓存 %d 域名 · 视频加速 %d 次 · 故障切边缘 %d 次", cfg.CachedHosts, cfg.VideoHits, cfg.FailoverHits)
		}
		row("节点诊断与测速", statusDesc, func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if ui.Button(c.Key("edgePing"), tl("测延迟")).Disabled(a.edgeBusy).Clicked() {
					a.edgeBusy = true
					a.edgeStatusLine = "正在探测边缘节点延迟…"
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
						defer cancel()
						st := media.EdgePing(ctx)
						a.post(func() {
							a.edgeBusy = false
							if st.OK {
								a.edgeStatusLine = fmt.Sprintf("在线 · %s · %dms · 缓存 %d 域名 · 视频加速 %d / 故障切 %d", st.Colo, st.LatencyMs, st.CachedHosts, st.VideoHits, st.FailoverHits)
								a.toast = fmt.Sprintf("边缘节点 %s 在线（%dms）", st.Colo, st.LatencyMs)
							} else {
								a.edgeStatusLine = "探测失败：" + st.Error
								a.toast = "边缘节点不可达，已自动回退本地 DNS"
							}
						})
					}()
				}
				if ui.Button(c.Key("edgeSpeed"), tl("测下行")).Disabled(a.edgeBusy).Clicked() {
					a.edgeBusy = true
					a.edgeStatusLine = "正在进行 1MB 下行测速…"
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
						defer cancel()
						sp := media.EdgeSpeedTest(ctx, 1024)
						a.post(func() {
							a.edgeBusy = false
							if sp.OK {
								a.edgeStatusLine = fmt.Sprintf("下行 %.2f MB/s · 机房 %s（%dms）", sp.MBps, sp.Colo, sp.ElapsedMs)
								a.toast = fmt.Sprintf("边缘下行测速：%.2f MB/s", sp.MBps)
							} else {
								a.edgeStatusLine = "测速失败：" + sp.Error
								a.toast = "测速失败：" + sp.Error
							}
						})
					}()
				}
				if ui.Button(c.Key("edgePrewarm"), tl("预热DNS")).Disabled(a.edgeBusy).Clicked() {
					a.edgeBusy = true
					a.edgeStatusLine = "正在批量预热核心域名 DNS…"
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
						defer cancel()
						n, colo, ms, err := media.PrewarmFromEdge(ctx)
						a.post(func() {
							a.edgeBusy = false
							if err == nil {
								a.edgeStatusLine = fmt.Sprintf("已预热 %d 个域名（机房 %s · %dms）", n, colo, ms)
								a.toast = fmt.Sprintf("已预热 %d 个核心域名", n)
							} else {
								a.edgeStatusLine = "预热失败：" + err.Error()
								a.toast = "预热失败，将使用本地 DNS"
							}
						})
					}()
				}
				if ui.Button(c.Key("edgePlatforms"), tl("平台体检")).Disabled(a.edgeBusy).Clicked() {
					a.edgeBusy = true
					a.edgeStatusLine = "正在并发体检五大平台…"
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
						defer cancel()
						res := media.EdgePlatformsHealth(ctx)
						a.post(func() {
							a.edgeBusy = false
							if res.OK {
								parts := make([]string, 0, len(res.Platforms))
								for _, p := range res.Platforms {
									if p.OK {
										parts = append(parts, fmt.Sprintf("%s %dms", p.Name, p.Ms))
									} else {
										parts = append(parts, p.Name+" 超时")
									}
								}
								a.edgeStatusLine = strings.Join(parts, " · ")
								a.toast = "五大平台体检完成（" + res.Colo + "）"
							} else {
								a.edgeStatusLine = "平台体检失败：" + res.Error
								a.toast = "平台体检失败"
							}
						})
					}()
				}
			})
		})
	})
}
