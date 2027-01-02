## v0.3.72

- **自研 Rust 播放内核跃升至 `xo-player 0.9.0`（全 11 项底层突破全部落地）**：
  - **#1 全局共享多线程 D3D11 设备 + 6 套预编译 HLSL 着色器**：全进程复用 D3D11 设备，消除每次切视频/切直播重建设备与编译 Shader 的开销。
  - **#2 14-Tap 旗舰 4K 超分 + 5-Tap 原生 4K RCAS 快路径**：完整接通 14-Tap 旗舰 4K 与 10-Tap 极速 4K 实时切换，原生 4K 片源自动走单 Pass 5-Tap RCAS 轻锐化降耗提速。
  - **#3 双线程异步解码流水线**：独立 `xo-decode` 线程 + **6 槽私享 GPU 预备池**（预解 **4 帧视频 + 20 块音频**），高码率 4K 60fps 与 2.5×/3.0× 加速丝滑零掉帧。
  - **#4 Condvar 事件驱动零轮询唤醒**：新增 `XoPlayerSessionWait` 跨 FFI 事件唤醒，取代 Go 侧轮询，待机 CPU 近乎 0%。
  - **#5 直播水位自适应无感追帧**：按 `LiveBytePipe` 实时缓冲动态微调 WSOLA 速率（`1.00× ↔ 1.06× / 0.96×`），直播延迟稳定在 2 秒左右且不跳画、不变声。
  - **#6 Enhanced-FLV（HEVC `hvc1` / AV1 `av01`）+ 断流无缝自愈**：原生支持 4K 蓝光直播四字符封装解析与指数退避 CDN 重连，断连无黑屏闪断。
  - **#7 真 10-bit HDR10（PQ）/ HLG → BT.709 ACES 色调映射**：自动解析 MF 原色/传输/矩阵/范围元数据，4K HDR 画面色彩通透、高光不过曝、暗部不死黑。
  - **#8 音频设备热插拔无缝自愈**：捕获 `AUDCLNT_E_DEVICE_INVALIDATED` 毫秒级自动重建 WASAPI 输出，拔耳机/切蓝牙音箱 0 中断。
  - **#9 Auto-Level 动态 RMS 智能响度均衡**：在 `AudioDspChain` 尾部接入动态 RMS 归一化 + 柔和限幅器并联动设置页「音量均衡」开关，连刷短视频告别突然爆音。
  - **#10 休眠唤醒 / 显卡驱动重置（TDR）自愈**：渲染前检测 `GetDeviceRemovedReason()`，异常时自动重建共享 D3D11 上下文无缝续播，杜绝合盖唤醒黑屏。
  - **#11 极客性能诊断 OSD（`Ctrl+Shift+D`）**：实时展示渲染 FPS、丢帧数、DXVA/HDR 格式、超分管线、GPU 耗时（ms）、预解队列（`x/4`）、A/V 同步偏差、响度增益与直播缓冲追帧率，支持快捷键、`···` 工具箱、右上角超分胶囊与设置页一键开关。
- **彻底修复快退回弹与长按方向键加速按下/松开微卡顿**：
  - 修复长按 `→` 进入/松开 `2.5×`/`3.0×` 加速时的时钟重锚、WASAPI 队列时长未按倍速折算（消除 `±105ms` 跳变）与 `mp4Split` 视频流切速支点漂移，做到按下即刻丝滑加速、松手零顿挫回常速。
  - 修复 `←` `-5s` 快退卡画面或弹回原位：加入 `seek_in_flight` 隔离旧时间戳、DXVA GOP 精准快跳 preroll（长 GOP 抖音 MP4 也能精准落帧）与暂停态快退即刻出画。
- **全新进度条与胶囊视觉打磨 + 文档与官网全面更新**：
  - 升级全模式进度条视觉与交互，新增进度条末端 `0:00 - X:XX` 胶囊时长徽章；设置页「右侧操作栏按钮」升级为胶囊多选；全面更新 `README.md`、`README.en.md`、`xo/README.md` 与官网（`docs/`）至 `xo-player 0.9.0`。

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
