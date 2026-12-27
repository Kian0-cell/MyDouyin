## v0.3.54

- **彻底根治「每 5~10 分钟自动掉登录 / 频繁弹出正在确认登录」问题**：
  - **补齐 `signPage` 安全脚本全域名国内直连绕过（`webview_smart_proxy_windows.go`）**：将 `douyinstatic.com`（`ucSecureConsumerSDK` / `DTraitSDK`）、`yhgfb-cn-static.com`（`verifyCenter` 验证码脚本）与 `bytedanceapi.com` 等全部国内安全/CDN 域名纳入直连绕过列表，杜绝「主站国内直连 + 安全 SDK 绕代理」导致的签名失配与超时；
  - **补齐后台观看历史上报与全部写接口的 `bd-ticket-guard` / `DTrait` 签名（`signpage.go` + `write.go`）**：将 `/aweme/v1/web/history/write`、`/aweme/v2/web/aweme/stats`、`/aweme/v1/web/user/profile/self`、`/aweme/v1/web/comment/digg`、`/aweme/v1/web/aweme/collect`、`/aweme/v1/web/watchlater/*` 等全部写路径接入安全签名并在 `signPage` 上严格等待 `localStorage` 票据就绪，彻底消除后台每 5 分钟上报观看历史触发服务端踢号的问题；
  - **轻量签名页 20 分钟温热保活 + 写域名 Cookie 完整镜像（`web.go`）**：已登录轻量 `signPage` 空闲保活从 10 秒升级为 20 分钟（避免反复冷启动握手），并补齐 `www-hj.douyin.com` 写域名所需的 `uid_tt` / `sid_ucp_v1` / `d_ticket` / `odin_tt` / `_bd_ticket_crypt_cookie`。
- **升级长效登录存储与 12 小时跨重启验证持久化系统（`verify_store.go` + `client.go`）**：
  - **新增 `verify-state.json` 跨重启持久化（按账号隔离）**：搜索、看评论、展开二级回复的验证通行窗口从 **10 分钟升级为 12 小时**，活跃阅读自动滑动续期，并持久化最新 `verifyFp`（`s_v_web_id`）与 `msToken`（最长 7 天兜底补齐），重启软件后无需反复重新验证；
  - **HTTP `Set-Cookie` 实时吸收与防抖落盘**：自动捕获 Go 直连请求响应头刷新的 `msToken`、`s_v_web_id`、`ttwid`、`UIFID`、`odin_tt`、`sid_guard` 等并原子落盘至 `cookies.json`（严禁空值或过期头误清 `sessionid`），退出时自动刷盘；
  - **防误判退登与 WebView Cookie 自动自愈（`app.go` + `web_login.go`）**：`LoginCheckJS` 与 `LoginOwner` 遇到 `verify_data` / `x-vc-bdturing-parameters` 风控不再误判为退登；`recheckLogin` 改为 WebView 与 `cookies.json` 交叉校验，WebView 单侧掉 Cookie 时自动从本地 `cookies.json` 静默回填自愈。
