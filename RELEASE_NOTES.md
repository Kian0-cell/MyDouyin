## v0.2.125

- 评论区动态表情包（GIF / Animated WebP）双端动画支持：
  - Go 内核 dy/client.go 修正表情包解析逻辑，优先取 Animate 动画源而非 Static 静态缩略图，彻底解决电脑端与移动端动态表情包被识别成静态图片的问题；
  - iOS 新增原生 ImageIO 多帧动图渲染组件 AnimatedImageView（支持 GIF 与动态 WebP 多帧与帧延迟解码及内存缓存），评论列表与全屏大图预览均流畅播放动态表情包并显示「动图」角标。
- 移动端评论实况图（Live Photo）播放与真实保存到相册：
  - 解析抖音评论图片自带的 live_photo / video 实况视频流，缩略图显示「实况」角标，全屏预览支持一键播放实况动态视频；
  - 全屏预览新增一键「下载保存到相册」按钮（支持实况视频与原图/动图保存），分享按钮支持导出原始动图文件。
- 修复移动端真实系统分享：
  - 彻底替换此前无效的 127.0.0.1 本地回环地址，改为生成抖音/B站/YouTube/TikTok/红果真实可访问的官方分享链接，并直接从顶层 UIViewController 弹出系统原生 UIActivityViewController（附带「复制分享链接」快捷项）。
- 移动端推荐视频显示作者头像 + 双端推荐算法优化：
  - Go 内核补齐 MediaCard 与 PlaySession 的 authorAvatar 代理头像字段，移动端推荐流右侧操作栏顶部新增 46pt 圆形作者头像与一键「+」关注角标（点击头像直达作者作品主页）；
  - 双端推荐流（dy.OptimizeRecommendBatch + iOS RecommendDeduper）新增广告过滤、批内去重、互动与高清画质加权、以及作者多样性交错重排（杜绝同作者连刷），提升推荐内容新鲜度。
