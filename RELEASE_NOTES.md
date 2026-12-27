## v0.3.53

- **彻底根治 Windows 登录页 `ERR_PROXY_CONNECTION_FAILED` 代理白屏**：
  - 新增默认 WebView2 本地智能分流直连代理（`webview_smart_proxy_windows.go` + `mygo.SetDefaultWebViewArgs`），对抖音、字节系、B站、红果短剧、直播、喜马拉雅与极验验证码等全部国内登录域名通过 `--proxy-bypass-list` 原生强制直连，彻底不受系统代理切换/断连/残留影响，登录提速 3× 并避免代理触发异常风控验证码；
  - 对海外域名继续实时读取 Windows 系统代理，且当系统代理关闭或端口不可达时自动回退直连，不再白屏；原有 `DefaultSession` Cookie 与 `overseas` 独立代理会话完全保留。
- **修复抖音扫码登录弹窗底层网页透穿重影（`internal/app/web.go` + `ui.go`）**：
  - 将扫码登录卡片背后用于抓取二维码的隐藏 WebView2 设为 `Opacity(0).ZIndex(-3)`，并为扫码卡片覆层改用 100% 不透明背景色，彻底消除底层抖音网页（「Get APP / 精选 / 推荐 / 请使用…」）透过半透明玻璃弹窗叠字重影的问题。
- **修复 2 处真实空指针闪退（`0xc0000005`）**：
  - **修复登录收尾竞态闪退（`internal/app/web.go`）**：在 `evalFullPageNow`、`Eval` 与 `Load` 中对 `w.v.Page()` 增加空指针校验，防止登录页关闭瞬间回调触发 `(*Page).EvalContext` 崩溃；
  - **修复视频切软解 COM 空指针闪退（`sw_decode_windows.go` + `mf_windows.go`）**：重构 `buildEngineInstance` 不再无锁临时覆盖 `e.engine`/`e.ex`（杜绝与 `Close()` 并发竞态），并在 `callRaw`/`method` 中增加空 COM 指针保护（安全返回 `E_POINTER`）。
- **官网与 R2 更新源优化**：
  - Cloudflare Pages `/api/latest` 缓存缩短至 15 秒并补充跨站 CORS 兜底，新版本发布后官网版本号与更新日志秒级自动刷新；R2 同步脚本默认直走 Cloudflare R2 REST API，无 `wrangler` 警告且上传更快。
