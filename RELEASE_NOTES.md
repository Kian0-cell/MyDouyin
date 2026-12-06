## MyDouyin v0.2.96 更新说明

- 修复 iOS 竖屏刷视频滑走后仍残留上一个视频声音的问题：严格按当前活跃视频页（isActive）与 Tab 状态即时静音并暂停非当前播放器，切到搜索/设置或打开登录页时自动暂停播放
- 修复 iOS 扫码登录获取不到抖音二维码的问题：修正 NativeWebBridge 的 webview.eval 参数键（js）并改用 callAsyncJavaScript 正确等待异步 Promise，同时支持直接解码 qrPoll 返回的 Base64 二维码图像
- 修复抖音手机号网页登录提示「请到手机端登录」的问题：默认使用桌面视口（preferredContentMode = .desktop）打开抖音官方创作者登录页（creator.douyin.com），支持直接输入手机号验证码或扫码登录并自动捕获同步会话
