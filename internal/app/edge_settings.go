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
	media.SetEdgeOptIP(strings.TrimSpace(a.edgeOptIP))
	media.SetEdgeProxy(strings.TrimSpace(a.proxyURL))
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
		a.edgeOptIP = cfg.OptIP
		a.edgeVideoMode = cfg.VideoMode
	}

	group("边缘加速引擎（Edge Turbo v5.2）", func() {
		row("启用边缘加速", "国内三路极速 DNS（阿里+腾讯+本机，绕过 FakeIP）+ 全球动态 Anycast 择优 + 8MB 分片边缘缓存与 64MB 双片预读", func() {
			on := !a.edgeOff
			if ui.Switch(c.Key("edgeEnabled"), &on).Label(tl("边缘加速开关")).Changed() {
				a.edgeOff = !on
				a.syncEdgeTurboConfig()
				a.toast = onOff(on, "已启用 Edge Turbo v5 边缘加速", "已切换回纯本地直连")
			}
		})

		row("视频加速策略", "智能：国内直连+海外双路竞速；全量：国内直连>280ms 自动并发拉起边缘竞速（永不比直连慢）", func() {
			modes := []struct{ id, label string }{
				{"smart", "智能竞速"},
				{"all", "全量并发"},
				{"off", "仅极速DNS"},
			}
			labels := []string{"智能竞速", "全量并发", "仅极速DNS"}
			curLabel := "智能竞速"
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

		row("边缘节点与优选 IP", "默认 https://edge.661299.xyz（免密直连，全球动态 Anycast 自动就近）；高级用户可手动填优选 IP 或自建 Token", func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.TextInput(c.Key("edgeUrl"), &a.edgeURL).Width(148).Height(28).
					Placeholder(media.DefaultEdgeBaseURL).Label(tl("边缘节点地址"))
				ui.TextInput(c.Key("edgeOptIP"), &a.edgeOptIP).Width(104).Height(28).
					Placeholder(tl("优选IP(选填)")).Label(tl("边缘优选 IP"))
				ui.TextInput(c.Key("edgeToken"), &a.edgeToken).Width(74).Height(28).
					Placeholder(tl("选填Token")).Label(tl("边缘鉴权密码"))
				if ui.Button(c.Key("edgeApply"), tl("保存")).Clicked() {
					a.syncEdgeTurboConfig()
					a.toast = "已保存 Edge Turbo v5 配置"
				}
			})
		})

		edgeRegionText := func(physCountry, exitCountry, colo string) string {
			p := strings.ToUpper(strings.TrimSpace(physCountry))
			e := strings.ToUpper(strings.TrimSpace(exitCountry))
			if p == "" {
				p = e
			}
			if p == "CN" && e != "" && e != "CN" {
				return fmt.Sprintf("中国 CN · 代理/隧道出口 %s(%s)", colo, e)
			}
			if p == "CN" {
				return fmt.Sprintf("中国 CN · 机房 %s", colo)
			}
			if e != "" {
				return fmt.Sprintf("%s (%s)", colo, e)
			}
			return colo
		}

		statusDesc := a.edgeStatusLine
		if statusDesc == "" {
			cfg := media.GetEdgeConfig()
			pop := ""
			if cfg.ActiveColo != "" {
				loc := edgeRegionText(cfg.PhysicalCountry, cfg.ClientCountry, cfg.ActiveColo)
				if cfg.PhysicalCountry == "CN" && cfg.CrossOcean {
					pop = loc + "(国内流已直连) · "
				} else {
					pop = loc + " · "
				}
			}
			cb := ""
			if cfg.CircuitOpenSec > 0 {
				cb = fmt.Sprintf(" · 熔断保护(%ds)", cfg.CircuitOpenSec)
			}
			statusDesc = fmt.Sprintf("%s已缓存 %d 域名 · 竞速 %d · 边缘命中 %d · 故障切 %d%s", pop, cfg.CachedHosts, cfg.VideoHits, cfg.CacheHits, cfg.FailoverHits, cb)
		}
		row("节点诊断与测速", statusDesc, func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if ui.Button(c.Key("edgeAutoPop"), tl("自动择优")).Disabled(a.edgeBusy).Clicked() {
					a.edgeBusy = true
					a.edgeStatusLine = "正在并发探测真实位置与全球最近 Anycast 机房…"
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
						defer cancel()
						res := media.AutoSelectNearestEdge(ctx)
						a.post(func() {
							a.edgeBusy = false
							if res.OK {
								loc := edgeRegionText(res.PhysicalCountry, res.ClientCountry, res.SelectedColo)
								if res.UsedDefaultDNS {
									if res.CrossOcean && res.PhysicalCountry == "CN" {
										a.edgeStatusLine = fmt.Sprintf("%s · %dms（国内视频已锁本机极速直连不绕路）", loc, res.SelectedMs)
										a.toast = fmt.Sprintf("已识别中国网络（国内视频纯直连，%s %dms）", res.SelectedColo, res.SelectedMs)
									} else {
										a.edgeStatusLine = fmt.Sprintf("自动择优 · %s · %dms", loc, res.SelectedMs)
										a.toast = fmt.Sprintf("已就近连接 %s（%dms）", res.SelectedColo, res.SelectedMs)
									}
								} else {
									a.edgeStatusLine = fmt.Sprintf("自动择优：%s · %dms（%s，原 %s %dms）", loc, res.SelectedMs, res.SelectedIP, res.DefaultColo, res.DefaultMs)
									a.toast = fmt.Sprintf("已切换至更近机房 %s（%dms）", res.SelectedColo, res.SelectedMs)
								}
							} else {
								a.edgeStatusLine = "自动择优失败：" + res.Error
								a.toast = "自动择优失败，已保留本地直连"
							}
						})
					}()
				}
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
								loc := edgeRegionText(st.PhysicalCountry, st.Country, st.Colo)
								extra := ""
								if st.CrossOcean && st.PhysicalCountry == "CN" {
									extra = " · 国内流已锁直连"
								}
								a.edgeStatusLine = fmt.Sprintf("在线 · %s · %dms%s", loc, st.LatencyMs, extra)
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
								loc := edgeRegionText(sp.PhysicalCountry, sp.Country, sp.Colo)
								a.edgeStatusLine = fmt.Sprintf("下行 %.2f MB/s · %s（%dms）", sp.MBps, loc, sp.ElapsedMs)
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
