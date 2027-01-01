## v0.3.69

- **自研 Rust 播放器内核跃升至 `xo-player 0.8.0`（Windows 端 100% 纯 Rust 播放，彻底移除 Go `mfEngine`）**：
  - **Rust 侧 HLS（`.m3u8`）/ HTTP-FLV 直播流自定义 `IMFByteStream` 内存喂流源**：完整实现 Master/Media 播放列表解析、fMP4/MPEG-TS 持续拉流喂入与流式 FLV→fMP4 实时转封装（8 MiB 有界背压管道 + 512 KiB Range 预读 + 回环直连修复 Win11 26H2）；抖音直播、B 站直播、聚合直播、TVBox 全场景直走自研 Rust 播放器。
  - **Rust 侧 B 站 / YouTube 双轨 DASH 精确音画同步（Audio-Master 时钟锁相）**：新增 `OpenDualURL` / `OpenData` 与 `xo-dual://` 双 `IMFSourceReader` 同步播放管线，支持视频轨+音频轨联合 `< 50ms` 瞬时 Seek 清空、纯音频播放（B 站听视频/音频流）与直播 PTS 跳变自动重锚。
  - **彻底删除 `mf_windows.go` 等 14 个传统 Go Media Foundation / 软件解码 / Go VSR 文件**：Windows 端不再保留 Go 播放器双套回退代码，全面由 `xo-player 0.8.0`（Media Foundation 硬解 + D3D11 10/14-Tap 4K 超分 + WASAPI 10 段 EQ/WSOLA 变速不变调 + Smooth SMTC + WinRT OCR）统一接管，继续保留轻量稳定的 Go 桌面外壳。
- **底部播放控制栏精简重构与悬浮居中弹幕胶囊**：
  - **弹幕输入框改为严格水平悬浮居中**：与顶部搜索框中轴线对齐，胶囊内嵌「发一条友好的弹幕吧 + 发送」一体式交互；窗口收窄时自动退让防碰撞。
  - **右侧控制区极简收口**：仅保留高频核心按钮（连播 / 清屏 / 清晰度 / 倍速 / 字幕 / 音量 / `···` 工具箱 / 全屏），其余增强项（画面色彩、跳过广告、分 P 选集、截图、画中画、防挡字幕、小窗/镜像等）统一归入清爽无液态玻璃的结构化 `···` 工具箱。
- **热更新自动同步 `xo_core.dll`（`0.8.0`）**：
  - 老版本升级至 `v0.3.69` 时自动从 Cloudflare R2（`xo.976896.xyz`）静默下载并原子更新 `xo-rust/0.8.0` 版 `xo_core.dll`。
