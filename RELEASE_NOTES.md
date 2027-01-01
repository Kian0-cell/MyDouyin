## v0.3.71

- **弹幕移动丝滑度升级（60/120/144/240Hz 原生高刷平滑滑动）**：
  - 在 Rust `xo-player` `SharedControl::snapshot()` 与 Go `xoEngine.Position()` 双层接入高精度单调插值时钟 + 柔和锁相，彻底消除此前按 24/30fps 视频帧跳变导致的弹幕掉帧重影与看不清字问题；暂停即刻锁死、Seek 毫秒对齐、倍速连续过渡。
- **直播长时播放零卡顿深度优化**：
  - 直播字节管道与 `LiveSeekableWindow` 滑窗同步扩容至 **16 MiB**（高码率蓝光/4K 直播 >30 秒回溯永不淘汰），避免音视频轨读偏停帧。
  - HLS 喂流器升级为 **流水线并发预取下一分片 + 自适应低延迟轮询**（扣除下载耗时，400ms 直播分片约每 40–120ms 及时衔接）。
  - WASAPI 共享缓冲扩容至 **200ms**（直播常驻 120ms 音频余量），直播遇到 >150ms 弱网抖动自动平滑重锚并照常出画，消除「播放一会卡一会」。
- **视频与直播冷启解析大幅提速**：
  - **全局 HLSL DXBC 字节码缓存 + 启动后台预热**：5 个 `vs_5_0`/`ps_5_0` Shader 全进程仅编译一次，消除每次切视频/进直播 100–250ms 的 `D3DCompile` 阻塞。
  - **持久化连接池复用 + 单请求流探测**：全局复用 `tcp_nodelay` + HTTP/2 Keep-Alive 连接池，将 Range/HLS/FLV/Chunked 探测合并为单次 HTTP 请求（消除无后缀直播代理路由的 3 次串行 GET）。
  - **网络探测与 D3D11/WASAPI 初始化并行**：切流与进直播首帧出画更快。

## v0.3.70

- **自研 Rust 播放器 `xo-player` 稳定性与 4K / 直播全场景深度修复**：
  - **彻底修复点击进入抖音/B 站/聚合直播一直停在封面不加载画面的问题（`0xC00D36EE`）**：为 `HlsByteSource` / `FlvLiveByteSource` / `HttpStreamingByteSource` 新增 `LiveSeekableWindow`（常驻首 512 KiB 探针头缓存 + 4 MiB 滑动回溯窗），并向 Windows Media Foundation 暴露 `MFBYTESTREAM_IS_SEEKABLE | MFBYTESTREAM_HAS_SLOW_SEEK` 与 `MF_E_BYTESTREAM_UNKNOWN_LENGTH`，解决 `mfmp4srcsnk` / `mfmpeg2srcsnk` 拒绝直播字节流导致的无法出画；同时优化 fMP4 400ms 分片直播首帧对齐关键帧，实现秒开直播画面。
  - **彻底修复 2K/4K 播放卡顿与周期性掉帧**：移除正常播放热路径中每 4 帧一次的 4K GPU→CPU 同步回读阻塞（改为截图/OCR 按需触发），将 `HttpRangeByteSource` 升级为 2 MiB 双缓冲异步后台预读，并优化 60fps 亚毫秒级帧节拍与 Go 侧 4ms 唤醒轮询。
  - **彻底修复播放抽帧回跳（「播放一帧又回去一帧」）**：在 `IMFSample` 仍存活时立即将 DXVA GPU 切片拷贝至私有源纹理并 `Flush()`，防止 B 帧 DPB 解码池复用覆写，同时对 `(nt_handle, native_id, width, height, frame_seq)` 实行原子发布与单调 PTS 防回跳保护。
  - **彻底修复刷 4K 视频偶发黑屏**：新增原生 10-bit 4K HDR `DXGI_FORMAT_P010`（`R16_UNORM` / `R16G16_UNORM`）GPU 转色与 `MFVideoFormat_P010` 协商、跨格式 `B8G8R8X8_UNORM` / `R8G8B8A8_UNORM` Shader 通道转换、GPU→CPU 自动降级兜底；共享纹理环缩至 3 槽并在切视频关闭会话时立即释放旧 4K 句柄，降低连刷 4K 显存占用。
  - **彻底修复真实抖音 22–34 MB MP4 报错与硬件解码兼容**：修复 `XoComByteStream::EndRead` 异步字节数读取、`D3D_MANAGER` 互斥属性（`0x80070057`）、进程级单次 `MFStartup(FULL)`、`0xC00D36C4` 跨块短读与三段解码自动降级（DXGI → HW → SW），支持原生 `NV12` GPU HLSL BT.709/BT.601 转色与精确错误信息透传。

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
