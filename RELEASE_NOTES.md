## v0.2.121

- 1:1 下放电脑端红果短剧手机号 / 网页登录及完整云同步校验逻辑到移动端：
  - Go 内核 mode_hongguo.go 新增 ImportAuth，完整复用电脑端 hg.IsSessionCookie 校验与 AccountService.CompleteCookieLogin 官方账号接口校验和持久化会话保存；
  - iOS 登录页为红果短剧接入官方 hongguoduanju.com 手机号短信验证码登录（支持 +86 / +60 / +852 等海外区号与滑块验证），页面加载后自动注入桌面同款弹窗滚动样式并自动唤起官方登录框，登录成功自动回传 Cookie 并同步云端追剧与记录，同时保留官方扫码登录切换；
  - 设置页账号管理更新红果短剧为「手机号/扫码登录」，并补齐人人视频登录入口。
- 修复 v0.2.120 iOS Swift 编译错误（LoginSheetView.swift 中 LoginMethod 枚举误写为 .manualCookie 应为 .cookie），并拆分 VideoPlayerView 工具菜单视图以加速 Xcode 编译。
