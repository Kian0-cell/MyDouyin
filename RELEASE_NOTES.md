## v0.2.117

- 全部 9 项全端体检修复一次性落地（电脑端 + 移动端）：
  - 移动端评论大图预览支持真图保存相册：点击分享/保存时先拉取真实图片转 UIImage 再调系统分享，直接显示「存储图像」；
  - 移动端作者主页全屏连刷（AuthorFeedPlayerView）改用独立 bottomClearance=24，消除底部多余 76pt 空隙；
  - 移动端切换集数、切换画质与加载新视频时重置 5.5 秒卡顿看门狗，红果短剧连续刷剧每集都受保护；
  - 移动端直播间新增液态玻璃底部公屏发弹幕输入框，后端接入抖音直播发评论接口（SendLiveComment）；
  - 移动端监听系统内存警告（didReceiveMemoryWarningNotification），自动清理 CoreClient/FeedCardPool/URLCache 缓存；
  - 电脑端设置页新增「边缘加速引擎（Edge Turbo v4）」完整可视化面板（开关、智能/全量/仅DNS 策略、节点与密码、测延迟/测下行/预热DNS/五大平台体检）并持久化到 settings.json；
  - 共享 Go 核心接入 B 站评论回复/点赞/发评论与红果短剧评论回复展开；
  - DefaultEdgeToken 改为可编译期 -ldflags 注入变量，并修复 Windows 下 TestSettingsBackupThroughWebDAV 权限断言差异。
