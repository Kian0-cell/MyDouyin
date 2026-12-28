## v0.3.64

- **iOS 端全面同步上游最新版本并接入「iOS 26 原生液态玻璃」+ 自动打包未签名 IPA**：
  - 同步上游最新 iOS 端 19 项更新（空降助手分类型跳过、播放器锁屏、单视频独立倍速、清屏/红果播放自动隐藏进度条、抖音推荐直进直播间、关注页直播列表、B站/YouTube 列表连播、漫画页码记忆跳转、TikTok 作者页验证等）与新版 `cmd/ioscore`；
  - 新建统一 [LiquidGlass.swift](ios/MyDouyin/DesignSystem/LiquidGlass.swift)（同时覆盖 UIKit 原生 `UIGlassEffect` 与 SwiftUI `.glassEffect` / `GlassEffectContainer`，在 iOS 15–18 优雅回退原生材质），全面接入迷你音频条、iPad 侧边栏、浏览页顶栏、长/短视频悬浮 HUD、漫画阅读器 HUD、详情页顶栏、媒体卡片行动胶囊与全局 Toast；
  - 更新 `.github/workflows/release-ios.yml` 对接 `scripts/build-ios-core.sh` 自动构建 `MyDouyinCore.xcframework` 与 `XoDouyin-v0.3.64-ios-arm64-unsigned.ipa`，并自动附带发布到 GitHub Releases 与 Cloudflare R2。
- **桌面端彻底清扫残留液态玻璃（含引力场、红果引力场、底部菜单与设置页）**：
  - 移除引力场中央搜索框/海报卡片、红果引力场、播放器底部菜单浮层、历史/全站搜索与设置卡片剩余的全部镜面 `InsetShadow` 与玻璃渐变边框，桌面端仅保留开关（Switch）与滑块（Slider）的液态玻璃手感。
