## v0.3.55

- **全面启用 HTTP/2 多源 Swarm 更新加速（无梯子实测提速至 6.76 MB/s）**：
  - 重新在 `directMirrorHTTP2Client`、`cloneHTTP2DownloadClient` 与 `edgeDownloadClient` 全面启用 HTTP/2 多路复用，消除跨节点反复握手与慢启动开销；
  - 修复同主机（`xo.976896.xyz`）占位导致 `gh-proxy.org` 等高速镜像无法加入 Swarm 的问题：测速竞速改为按**不同主机名去重**，自动集结 Cloudflare R2 + 国内高速 H2 镜像 8 路并发下载（≥16 MiB 安装包采用 2 MiB 分片）；
  - 移除实测卡死的 `gh.dpik.top`，将慢速熔断切换阈值从 `48 KB/s` 提升至 **`180 KB/s`**，彻底告别更新卡在几十 KB/s；「复制镜像链接」同步优先复制 R2 版本直链。
- **全面纯化为 `XoDouyin` 打包与自动匹配（不再产出 `MyDouyin` 冗余副本）**：
  - 移除 GitHub Actions 发版流水线中重复生成的 `MyDouyin.exe` 与 `mydouyin-setup-*.exe` 兼容副本，单次发版减少约 82 MB 冗余上传；
  - 客户端自动检测逻辑全面对接 `XoDouyin.exe` / `xodouyin-setup-*` 与 `release-latest.json` 的 `r2_versioned_url` / `r2_url`，官网静态版本占位全面替换为「最新版」并 100% 动态直读 R2。
- **无损合并上游最新 217 条提交（同步至 Desktop v0.3.41，100% 保留全部自研功能）**：
  - 新增 Windows 高刷屏弹幕平滑移动（#1661）、弹幕避让字幕区（#1682）、YouTube 卡顿自动重载与 `poToken` 自动续期（#1642）、抖音右侧栏白底加深与合集/B站完整关注列表（#1655/#1672）、红果追剧卡片直达详情页（#1688）、聚合直播大厅与分组折叠（#1680）、按平台独立无痕模式（#1645）、网盘 502 缓冲续播（#1640）、内置 10 种应用图标切换（#1650）及蓝牙音箱切视频防断连（#1613）；
  - 完整保留 10/14-Tap 4K 超分、四层跳广告、免 AI 硬字幕 OCR、Smooth SMTC、EQ 调音、12 小时验证持久化、WebView2 国内直连代理、零液态玻璃官网与 56 MiB 封面缓存。
