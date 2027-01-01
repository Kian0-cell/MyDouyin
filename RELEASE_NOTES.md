## v0.3.66

- **无损合并上游至 `v0.3.47`（含百余项桌面端/移动端体验与稳定性更新）**：
  - 抖音纯 Go 上报观看历史与统计（`guard.json`）、纯 Go 优先搜索与评论/楼中楼回复树、轻量级 `readSignPage` 兜底，进一步消除隐藏 WebView 峰值；
  - 聚合直播升级：虎牙直播官方签名防两分钟花屏、斗鱼弹幕自动换端口、关注独立频道与分平台浏览、多宫格旋转与拖动互换格子、独立窗口任意拖动与最小化后台持续同步、左栏开播时长与直播历史；
  - 红果桌面版支持发表评论/回复/剧评与观看时长统计，YouTube 评论总数修复与首页原生推荐顺序/语言地区选择，桌面端同组模式多行悬停面板、小窗防误全屏与网盘影视音轨/排序/集号增强；
  - **100% 完整保留全部自研功能**：Xo Rust 内核与全平台深度协议、30 秒零常驻 WebView2 + 7 天加密验证密库、零液态玻璃胶囊桌面 UI、iOS 26 原生液态玻璃、10/14-Tap 4K 超分与 2K/4K 帧率稳帧、四层跳广告、免 AI 硬字幕 OCR、Smooth SMTC、10 段 EQ、56 MiB 封面缓存与 Cloudflare R2 加速更新。
- **桌面端热更新自动静默同步 `xo_core.dll`（彻底免手动放 DLL）**：
  - 热更新替换 `XoDouyin.exe` 时自动从 Cloudflare R2（`xo.976896.xyz`）满速拉取对应版本 `xo_core.dll`，校验精确字节数与 PE `MZ` 头后原子替换（已加载时自动改名 `.old` 或暂存 `.new` 于下次启动映射前晋升），旧版缺 DLL 时亦自动后台补齐。
- **修复 iOS Xo Rust `libxo_core.a` 符号裁剪导致 `build-xo-core.sh` 退出码 1 的问题**：
  - `xo/Cargo.toml` 改为 `strip = "debuginfo"`（保留静态库 C-ABI 导出符号供 `nm -gU` 与 Xcode 链接），清除 2 条无效 `workspace.package` 警告，并加固 `scripts/build-xo-core.sh` 符号校验与 `xcodebuild` 诊断输出。
