## MyDouyin v0.2.93 更新说明

- 新增原生 iOS SwiftUI 客户端（支持 iOS 17+，在 iOS 26 自动启用苹果原生 Liquid Glass 液态玻璃 .glassEffect 与 GlassEffectContainer，iOS 17~18 自动回退高通透毛玻璃）
- iOS 端内置完整 Go 4K 内核（cmd/ioscore 静态库）与 WKWebView 原生签名桥，独立运行即可刷抖音、红果短剧、B 站、TikTok、YouTube、人人与网盘，无需连接电脑
- iOS 播放器支持硬件 4K HEVC/HDR 解码、16:9 横屏智能无黑边铺满、双击点赞、长按 2 倍速液态玻璃提示、可隐藏右侧按钮、液态玻璃评论抽屉与后台自动释放内存
- 新增 GitHub Actions 自动打包无签名 IPA（MyDouyin-v0.2.93-ios-arm64-unsigned.ipa），直接支持巨魔 TrollStore、AltStore、SideStore、Sideloadly 及个人证书自签安装
