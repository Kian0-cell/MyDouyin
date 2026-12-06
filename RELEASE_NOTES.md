## MyDouyin v0.2.97 更新说明

- 根治 iOS 端频繁出现 dy: /aweme/v1/web/aweme/detail/ 403 Forbidden：切后台释放内存时不再清空已拉取的视频元数据缓存，并修复切换频道（如点「关注」）时残留旧频道视频列表的问题
- 大幅提升 iOS 视频起播速度并消除黑屏等待：新增封面图首帧瞬显占位、自动预加载下一条视频播放会话（playCache 0ms 命中），并将 AVPlayer 起播缓冲下调为 3 秒且启用 playImmediately 秒开
- 修复底部 2pt 超细进度条与简介微压底部液态玻璃 Dock 上沿的问题，留足安全区与呼吸间距
