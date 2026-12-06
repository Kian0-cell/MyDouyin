## MyDouyin v0.2.101 更新说明

- 修复从抖音切换到红果短剧、B 站、YouTube、影视等其他平台时无法出画的核心媒体层缺陷：iOS 原生 AVPlayer 与 macOS 同属 AVFoundation，现已在 internal/media 中为 GOOS=ios 开启 HLSv7 分离 fMP4、hev1 转 hvc1 重写以及 HEVC TS 转 fMP4，彻底打通红果 CENC 加密剧集与 B 站/油管 DASH 播放
- 修复切换平台后右上角仍错误沿用抖音「已登录」状态的问题：为每个平台绑定独立 FeedView 实例（.id(mode.id)），切换时立即重置登录态并并行拉取当前平台的真实登录状态与频道列表
