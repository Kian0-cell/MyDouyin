## v0.3.68

- **自研 Xo Rust 内核全面进化至 `0.6.0`（路线 A 阶段 3 / 4 / 5 + 实验性 Rust 播放器 `xo-player` 落地）**：
  - **新建 `xo-player` Rust 桌面端音视频播放器引擎（灰度实验）**：基于 `windows-rs` 直调 Media Foundation 硬件解码（DXGI Manager + HW Transforms）、D3D11 **10-Tap / 14-Tap 4K 超分 HLSL 着色器**、WASAPI 共享模式低延迟音频 + 纯 Rust **10 段 ISO EQ / WSOLA 变速不变调**、**CENC / DASH fMP4 / FLV / MPEG-TS** 流媒体转封装、**Smooth 兼容 SMTC（高清 PNG Logo）**与零 AI 原生 **WinRT 硬字幕 OCR**。已在「设置 → 播放与弹幕」新增 **Xo Rust 播放器（实验）** 灰度开关（默认关闭，随时无损回切 Go 播放器）。
  - **Rust 多线程分片 + 断点续传下载引擎**：支持 `HEAD`/`Range` 自动探测、4 线程并发分片写入、`.part.xo.json` 检查点断点续传与原子重命名，桌面端下载已无缝接入。
  - **四平台直播 WebSocket 弹幕枢纽 (`LiveRoomHub`)**：纯 Rust 实现 B站（16B 大端 + zlib/brotli + 30s 心跳）、斗鱼（STT 帧 + 45s `mrkl` 心跳）、虎牙（Tars + `uri=1400` zlib 解压 + 60s 心跳）、抖音（`PushFrame` + gzip + `WebcastChatMessage` + ACK）长连接与多端共享连接池。
  - **B 站与抖音高频读/写引擎全面入 Rust**：B 站 WBI C-ABI 签名（< 4 µs）、热门/排行榜流、多分段 6 分钟 Protobuf 弹幕解码、SponsorBlock 10 分钟前缀桶缓存、评论与楼中楼回复、以及抖音/B 站点赞/投币/收藏/关注/发评统一写接口与双平台 AES-256-GCM 密库同步。
  - **红果短剧 / 番茄小说 / TVBox（JSON + XML）/ 喜马拉雅全栈 Rust 化**：新增喜马拉雅原生 Rust 引擎（专辑/声音流/评论/文稿/搜索），补齐 TVBox 传统 XML 源解析与全平台搜索联想/收藏接口。
- **设置界面全面重构（零液态玻璃）与私信/评论回复修复**：
  - 设置页去除液态玻璃，重构为三段式左侧导航（观影与平台 / 界面与效率 / 网络与系统），新增页内胶囊分组筛选、Cloudflare R2 网络归组与实时 Xo Rust 内核遥测。
  - 修复 WebView2 30 秒冷销毁后抖音私信与评论回复失败问题（异步轮询懒加载 Webpack 模块、对话/草稿保活、自动 Cookie 同步恢复，并升级零液态玻璃胶囊私信输入框）。
- **热更新自动同步新版 `xo_core.dll`（`0.6.0`）**：
  - Windows 老版本热更新至 `v0.3.68` 时自动从 Cloudflare R2（`xo.976896.xyz`）静默下载并原子替换为 `xo-rust/0.6.0` 版 `xo_core.dll`。
