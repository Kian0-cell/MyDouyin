## v0.3.4

- 彻底根治 iOS 26 端点击评论按钮即刻闪退问题：
  - 将评论区重构为原生透明毛玻璃 .sheet 抽屉（.presentationBackground(.ultraThinMaterial) + .presentationBackgroundInteraction），移除嵌套在 LazyVStack 与 UnevenRoundedRectangle 内的 GlassEffectContainer / .glassEffect 渲染冲突，同时天然遮盖底栏且透出背后播放视频；
  - 精简播放器卡片上的多重弹窗挂载并将评论图预览与作者页移入评论抽屉内部，删除重复挂载的 fullScreenCover；
  - 修复 Go 内核 shortComments 误把所有抖音静态 .webp 评论图全部标为动图（animated: true）的问题，仅对真表情包与 GIF 启用动图解码器。
- 彻底消除 iOS 冷启动连续 3 次 4~5 秒加载转圈：
  - 冷启动 0ms 立即挂载默认抖音首页，不再阻塞等待模式列表接口，且首屏推荐只拉取 1 页立刻出片（不再串行空转 3 页）；
  - iOS 抖音点播 MP4 直连 CDN 播放（绕过 127.0.0.1 回环代理的同步预检 GET 与二次拷贝），/api/v1/play 响应降至毫秒级，异常时自动无缝回退代理与备用线路；
  - 播放器首帧缓冲调整为 1.0 秒立即起播（playImmediately），开播 2 秒后后台平滑扩容至 5 秒防卡顿缓冲。
