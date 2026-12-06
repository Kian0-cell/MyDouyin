## MyDouyin v0.2.98 更新说明

- 修复杀后台冷重启后一直转圈加载不出画面的两处根因：RootShellView 改用 .task(id: runtime.info) 配合自动重试彻底消除冷启动竞态；AVPlayer 恢复 automaticallyWaitsToMinimizeStalling = true + 2 秒轻缓冲与 AVPlayerLayer.isReadyForDisplay 精准首帧淡入，并监听 item.status 失败与卡顿自动恢复
- 修复顶栏频道切换卡顿与快速切换丢请求问题：取消主线程列表清空动画，增加按频道快照缓存（切回「推荐」0ms 秒显），切换新频道自动取消旧请求不再被 isLoading 吞掉
- 加固 NativeWebBridge 生命周期：切后台唤醒或本地 WebSocket 意外断开时自动重连，确保抖音扫码与签名桥接长期稳定在线
