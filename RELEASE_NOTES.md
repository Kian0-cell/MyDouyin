## v0.3.67

- **自研 Xo Rust 内核升级至 `0.2.0`（Route A Phase 1 + Phase 2 全面落地）**：
  - **Rust HTTP/2 双路径视频流代理**：新增 256 KiB VOD 首包缓存、HLS 分片重写、`HEAD` 预检与自动 Fallback CDN 切换；纯 VOD / 音频 / 透传流直连 Xo Rust 回环代理，Windows `SplitMP4Audio` 等流媒体通过 `xoRelayRoundTripper` 透明复用 Rust HTTP/2 连接池（完整保留 2x 变速不变调与全部解码兼容），内网流自动跳过、异常零感知回退。
  - **全平台 56 MiB 零 GC Rust 封面缓存**：抖音、B站、红果短剧、番茄小说、聚合直播（国内 CDN）、人人视频、TVBox、喜马拉雅封面全部优先经 Xo Rust HTTP/2 LRU 缓存拉取，显著降低 Go 堆分配与 GC 抖动。
  - **桌面端热搜与 Hub 数据同步**：抖音热搜、Hub 收藏书签与历史搜索接入 Xo Rust 内核，设置页实时展示 `xo-rust/0.2.0 (xo-1)` 状态、累计流代理流量（`bytesProxied`）、56 MiB 封面命中率与纯 Rust 签名计数。
- **播放器交互优化**：
  - 抖音视频音乐标签上移至左下角作者信息上方，避免遮挡右侧互动栏并消除多余简介行占用。
- **跨平台修复**：
  - 本地自研 `third_party/mygo` 补齐 Linux GStreamer `video.SetVolumeBoost` 增益接口，恢复 Linux CI 全量通过，同时 100% 完整保留本地魔改的 4K 超分、2K/4K 稳帧、WASAPI 音频与 Smooth SMTC。
- **热更新自动同步新版 `xo_core.dll`**：
  - Windows 老版本热更新至 `v0.3.67` 时自动从 Cloudflare R2（`xo.976896.xyz`）静默下载并原子替换为 `xo-rust/0.2.0` 版 `xo_core.dll`。
