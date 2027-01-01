## v0.3.65

- **全面上线自研 Rust 内核 `Xo`（桌面端 + iOS 端正式切换接入）**：
  - 全新构建 7-crate Rust 内核工作区 `xo/`（协议层 `xo-protocol`、AES-256-GCM 加密会话库与原子存储 `xo-storage`、HTTP/2 Range / HLS / SSRF 防护图片回环代理 `xo-media`、全平台深度协议 `xo-providers`、异步 HTTP/WebSocket 引擎 `xo-server`、零开销 C-ABI `xo-ffi` 与自检 CLI `xo-cli`），冷启动仅 ~7 ms；
  - 补全抖音（Web 搜索 / 评论与楼中楼 / 直播解析 / 纯 Rust Protobuf 直播弹幕）、B站（WBI 签名 / 搜索 / 播放 / XML 弹幕）、YouTube（InnerTube 4K/2K 自适应流与官方字幕）、聚合直播（B站/斗鱼/虎牙/抖音 + B站直播二进制帧）、红果短剧（多清晰度 `video_model`）、番茄小说（目录与段落阅读器）及 TVBox（MacCMS 多线路与片源原子持久化）；
  - 桌面端零 CGO 动态加载 `xo_core.dll`，iOS 端默认切换 `scripts/build-xo-core.sh` 构建免改签名的 `MyDouyinCore.xcframework`（并彻底修复 `internal/media/eq.go` 在 `GOOS=ios` 下误拉 `mygo`/`purego` 依赖的构建报错）。
- **纯 Rust 抖音 `a_bogus` 签名 + 30 秒零常驻 WebView2 + 7 天加密验证密库**：
  - 将国密 SM3 + `a_bogus` + `msToken` 算法完整迁移至 Xo Rust 内核并导出进程内 C-ABI `XoCoreSignDouyin`（< 30 µs，零浏览器纯算）；
  - 隐藏 WebView2 空闲 30 秒自动销毁进程树、切出抖音模式立即回收（日常从 9 进程降至 1 进程，释放 ~47 MB 内存 / 208 线程 / 4,102 句柄），仅在扫码登录或风控验证时按需唤起；
  - 统一验证通行期与 Token 留存期为 **7 天**，同步双写 `verify-state.json` 与 Xo AES-256-GCM 加密密库，销毁 WebView2 与重启均无损续期；温和收紧 Go GC 目标至 `65%` 减少主进程闲置堆膨胀。
- **2K / 4K 高帧率播放与 D3D11 超分稳定性全面优化**：
  - 移除逐帧 `ctxClearState()` 改为轻量 SRV/RTV 解绑，将 DXGI KeyedMutex 提前至解码/VSR 之前并以 0 ms 快探空闲 3 槽纹理环，消除 4K 重复 GPU 渲染；引入 ≥45fps 三倍轮询、离群点阻尼 PTS 帧率平滑与适配 4 GB 显存的 10-Tap `psFast` 路径，显著改善 2K/4K 掉帧与卡顿。
