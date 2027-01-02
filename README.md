<div align="center">

<p>
  <img src="docs/douyin-icon.png" width="56" height="56" alt="XoDouyin 抖音图标">
  &nbsp;
  <img src="docs/hongguo-icon.png" width="56" height="56" alt="MyHongguo 红果短剧图标">
  &nbsp;
  <img src="docs/tiktok-icon.png" width="56" height="56" alt="MyTikTok 图标">
  &nbsp;
  <img src="docs/bilibili-icon.png" width="56" height="56" alt="MyBili 哔哩哔哩图标">
  &nbsp;
  <img src="docs/youtube-icon.png" width="56" height="56" alt="MyYouTube 图标">
  &nbsp;
  <img src="docs/renren-icon.png" width="56" height="56" alt="MyRenren 人人视频图标">
  &nbsp;
  <img src="docs/tvbox-icon.png" width="56" height="56" alt="MyTV 影视图标">
  &nbsp;
  <img src="docs/fanqie-icon.png" width="56" height="56" alt="MyFanqie 番茄小说图标">
  &nbsp;
  <img src="docs/live-icon.png" width="56" height="56" alt="MyLive 聚合直播图标">
  &nbsp;
  <img src="docs/ximalaya-icon.png" width="56" height="56" alt="MyXimalaya 喜马拉雅图标">
</p>

# XoDouyin

**开源原生十合一视频、直播、小说与有声书多端客户端（macOS / Windows / Linux / iOS / Android / Android TV / Docker 伴侣）**

**简体中文** · [English](README.en.md)

[![最新版本](https://img.shields.io/github/v/release/Kian0-cell/MyDouyin?style=flat-square&label=%E6%9C%80%E6%96%B0%E7%89%88%E6%9C%AC&color=fe2c55)](https://github.com/Kian0-cell/MyDouyin/releases/latest) ![Xo Rust Engine](https://img.shields.io/badge/Xo%20Rust-xo--player%200.9.0-dea584?style=flat-square&logo=rust&logoColor=white) ![macOS 13+ Apple Silicon | Intel](https://img.shields.io/badge/macOS%2013%2B-Apple%20Silicon%20%7C%20Intel-111111?style=flat-square&logo=apple&logoColor=white) ![Windows 10/11 x64 | ARM64](https://img.shields.io/badge/Windows-10%20%7C%2011%20x64%20%7C%20ARM64-0078d4?style=flat-square) ![iOS 17–26+ Liquid Glass](https://img.shields.io/badge/iOS%2017--26%2B-Liquid%20Glass%20IPA-000000?style=flat-square&logo=apple&logoColor=white) ![Android & TV](https://img.shields.io/badge/Android%20%26%20TV-API%2022%2B-3ddc84?style=flat-square&logo=android&logoColor=white) ![Go + MyGo](https://img.shields.io/badge/Go-MyGo%20Native-00add8?style=flat-square&logo=go&logoColor=white) [![Apache-2.0](https://img.shields.io/badge/License-Apache%202.0-2563eb?style=flat-square)](LICENSE)

[![Listed on Awesome MyGo](https://awesomemygo.dev/badge.svg)](https://awesomemygo.dev/apps/mydouyin)

**[官网与在线实验室](https://xodouyin.pages.dev/)** · **[下载最新版](https://github.com/Kian0-cell/MyDouyin/releases/latest)** · [自研 Rust 内核](#自研-rust-xo-core-与-xo-player-090-播放内核) · [端侧兼容矩阵](#端侧与平台兼容矩阵) · [模式目录](#内置模式与插件导航目录) · [安装与部署](#快速下载与安装) · [全局特性](#全局能力与快捷键概览) · [性能实测](#性能与资源占用亮点) · [更新日志](CHANGELOG.md)

<br>

<img src="docs/screenshots/hero.webp" width="860" alt="XoDouyin 引力场首页截图，展示极净瓷白浅色与纯黑黑洞深色双主题及左侧悬浮导航栏">

</div>

**XoDouyin** 采用 **Go + [MyGo](https://github.com/egoist/mygo) 原生桌面外壳 + 自研 Rust 内核（`xo-core` + `xo-player 0.9.0`）** 架构，在一个轻量原生窗口内集成 **抖音、红果短剧、TikTok、哔哩哔哩、YouTube、人人视频、TVBox 影视、番茄小说、四平台聚合直播、喜马拉雅** 十种模式与按需扩展的 **插件市场**，并提供深度适配 **iOS 26 Liquid Glass** 的原生 SwiftUI 客户端。无需 Electron、安卓模拟器、FFmpeg 或 Node / Deno / yt-dlp；Windows 端现已全面切换为 **100% 纯 Rust `xo-player 0.9.0` 音视频管线**（原生 DXVA 硬解 + D3D11 10/14-Tap 4K 超分 + 真 10-bit HDR10/HLG ACES 色调映射 + WASAPI 10 段 EQ/保调变速/响度均衡），国内平台直连与海外代理自动隔离。

> [!IMPORTANT]
> XoDouyin 是个人开源增强项目，与抖音、红果短剧、番茄小说、TikTok、字节跳动、哔哩哔哩、YouTube / Google、人人视频、虎牙直播、斗鱼直播及喜马拉雅没有任何官方关联。所有数据仅存于本地，零遥测收集；请仅使用个人账号并遵守对应平台条款。
>
> MyTV 模式不内置、不提供也不推荐任何片源；MyFanqie 模式仅直读免费章节，不绕过任何付费鉴权。自定义书源、订阅源与第三方插件均由用户自行配置，请自行确认其合法性。

---

## 端侧与平台兼容矩阵

| 端侧 / 平台 | 架构与系统要求 | 界面与解码管线 | 详细说明 |
| --- | --- | --- | --- |
| **Windows 桌面端** | Windows 10 / 11（`x64` / `ARM64`） | **100% 纯 Rust 自研 `xo-player 0.9.0`**（DXVA 硬解 + 共享 D3D11 设备 + 双线程异步预解 + 事件驱动零轮询 + **10/14-Tap 旗舰 4K 超分 / 5-Tap 4K RCAS + 真 10-bit HDR10/HLG ACES 色调映射** + WASAPI 10 段 EQ/WSOLA 保调变速/Auto-Level 响度均衡/热插拔自愈 + TDR 唤醒自愈 + `Ctrl+Shift+D` 极客诊断 OSD），零 FFmpeg 依赖，后台 0% GPU 省电 | [自研内核文档](xo/README.md) · [全局与诊断](guides/global-and-shortcuts.md) |
| **macOS 桌面端** | macOS 13 Ventura 及以上（`Apple Silicon` / `Intel`） | AVFoundation 原生零写盘硬解（1080p 约 65 MB），支持自定义左上角品牌名与应用内增量更新 | [全局与 FAQ](guides/global-and-shortcuts.md) |
| **Linux 桌面端** | `x86_64` 发行版包或源码编译（实验性） | MyGo（OpenGL）+ GStreamer（VA-API / NVDEC）+ WebKitGTK 4.1 | [Linux 源码构建](guides/global-and-shortcuts.md#五linux-从源码编译与运行实验性) |
| **iOS 原生端（iPhone / iPad）** | iOS 17.0+ / 深度适配 **iOS 26 Liquid Glass**（`arm64` 未签名 IPA，支持自签 / TrollStore） | SwiftUI 原生液态玻璃界面 + 内嵌 Go 核心（`libmydouyincore.a`）+ AVPlayer 原生硬解，支持抖音 / B 站 / 红果 / TVBox、原画直播、全平台引力场、动态表情/实况评论图、系统分享、离线刷屏与国内 DoH/DNS 加速 | [iOS 源码与构建](ios/) · [Releases 下载](https://github.com/Kian0-cell/MyDouyin/releases/latest) |
| **Android 手机与平板** | Android 6.0+（`arm64-v8a` / `armeabi-v7a` / `universal`） | 触屏沉浸式透明状态栏全屏播放、手势切台、独立触屏排版与定时关闭 | [Android 端指南](guides/android-tv-and-companion.md) |
| **Android TV** | 标准版 Android 6.0+ 与独立老电视版 **Android 5.1（API 22+）** | 遥控器 D-pad 界面、四栏设置与平台显隐管理、飞鼠进度条、定时关闭与自更新 | [Android TV 指南](guides/android-tv-and-companion.md) |
| **无头 Linux / Docker 伴侣** | `linux/amd64` / `linux/arm64`（`xodouyin-companion`） | 零 GUI 静态 Go 服务 + 内置 JRE 21（TVBox T3 引擎）+ 独立鉴权暗色 WebUI（`43221`） | [伴侣与 Docker 指南](guides/android-tv-and-companion.md#四桌面客厅伴侣与无头-linux--docker-伴侣服务端) · [NAS 部署](deploy/README.md) |

---

## 内置模式与插件导航目录

桌面端将十种内置模式归并为六大分类组（`⌘1`–`⌘6` 或 `Ctrl+1`–`Ctrl+6`，同组再按切子模式），未进入的模式按需懒加载、零后台请求。点击右侧链接查看各模式完整功能、快捷键与排查指南：

| 分组快捷键 | 模式 | 核心能力摘要 | 详细指南 |
| --- | --- | --- | --- |
| `⌘1` / `Ctrl+1` | **抖音（XoDouyin）** | 引力场首页、1080p/4K 硬解、D3D11 内置超分、智能无黑边、7 档画面缩放裁切、章节清单与预览、长简介展开、自定义侧栏、双击空格点赞、直播与动图/带图评论 | [抖音 / TikTok 指南](guides/douyin-tiktok.md) |
| `⌘1` / `Ctrl+1` | **TikTok（MyTikTok）** | For You / 关注 / 直播、WebVTT 多语言字幕自动译中、文案翻译、Windows DPAPI 加密会话与海外代理隔离 | [抖音 / TikTok 指南](guides/douyin-tiktok.md#tiktok-模式mytiktok) |
| `⌘2` / `Ctrl+2` | **红果短剧（MyHongguo）** | 免登录看真人短剧与漫剧、双星引力场、流式 CENC 解密、播完自动连下一季、番茄原著与同原著改编清单、上新筛选 | [红果短剧指南](guides/hongguo.md) |
| `⌘3` / `Ctrl+3` | **哔哩哔哩（MyBili）** | 个性化 App / 网页双推荐源、多账号借用大会员 4K 流、海外多 CDN DASH 加速、纯 Go 批量下载、收藏夹批量管理、分段弹幕与三标签登录 | [哔哩哔哩指南](guides/bilibili.md) |
| `⌘3` / `Ctrl+3` | **YouTube（MyYouTube）** | 纯 Go SABR 硬解（无 Node / yt-dlp）、多语言原声音轨切换、中英双语字幕、章节抽屉与 YouTube TV 一键 OAuth2 登录 | [YouTube / 人人指南](guides/youtube-renren.md) |
| `⌘4` / `Ctrl+4` | **人人视频（MyRenren）** | 美剧 / 韩剧 / 日剧 / 电影 / 动漫纯 Go 直连、阿里云 CDN 容灾、全部/精选弹幕跳转与短信 / 扫码 / 网页三方式登录 | [YouTube / 人人指南](guides/youtube-renren.md#人人视频模式myrenren) |
| `⌘4` / `Ctrl+4` | **影视（MyTV / TVBox）** | TVBox 订阅（FongMi / 摸鱼源 / alist-tvbox）、OpenList / WebDAV 网盘、纯 Go MKV 多音轨与内嵌字幕、M3U 直播、DLNA 投屏与可选 T3 引擎 | [MyTV 影视指南](guides/mytv-tvbox.md) |
| `⌘5` / `Ctrl+5` | **聚合直播（MyLive）** | 虎牙 / 斗鱼 / B 站 / 抖音四平台纯 Go 直连、`1x1` 到 `2x2` 五种多宫格布局、主画面互换、300% 音量增益、实时弹幕与小窗轮切 | [聚合直播指南](guides/mylive.md) |
| `⌘6` / `Ctrl+6` | **番茄小说（MyFanqie）** | 免登录直读免费章节、段评/章评/书评同步、50–2000 字/分自动阅读、云书架与进度自动推进、离线/OpenAI 听书、分栏伴读与自定义书源 | [番茄 / 喜马拉雅指南](guides/fanqie-ximalaya.md) |
| `⌘6` / `Ctrl+6` | **喜马拉雅（MyXimalaya）** | 有声书与播客、文稿抽屉、`nyx` 云端历史跨端续播、切去读小说时底部迷你条后台常驻播放、极速版收听时长解锁 | [番茄 / 喜马拉雅指南](guides/fanqie-ximalaya.md#喜马拉雅模式myximalaya) |
| 按清单归组 | **插件市场 / 懂片帝（Dongpian）** | 纯 Go `moejs` TypeScript 插件运行时按需安装与更新；首批上线懂片帝插件，支持秒开切线与毫秒级全量弹幕 | [插件生态与懂片帝指南](guides/plugins.md) |

---

## 自研 Rust `xo-core` 与 `xo-player 0.9.0` 播放内核

Windows 桌面端已彻底移除旧版 Go `mfEngine`，全部点播、直播、B 站/YouTube 双轨 DASH、HLS（`.m3u8`）、Enhanced-FLV 与本地文件统一由自研 Rust 动态库 **`xo_core.dll`（`xo-player 0.9.0`）** 驱动（详见 [xo/README.md](xo/README.md)）：

| 维度 | 底层突破（`xo-player 0.9.0` 全 11 项优化） | 观影体验收益 |
| --- | --- | --- |
| **画质与超分** | 进程级共享多线程 D3D11 设备（`#1`）、**10-Tap 极速 4K / 14-Tap 旗舰 4K / 5-Tap 原生 4K RCAS 快路径**（`#2`）、**真 10-bit HDR10（PQ）/ HLG → BT.709 ACES 色调映射**（`#7`）、**4 档双尺度细节精修 + 真 GPU 左右原画/超分对比 + 非线性中心 1:1 零裁剪智能全覆盖** | 切视频零重建 GPU、4K HDR 通透不过曝、暂停态 `<0.3ms` 实时调参与左右分屏对比、横屏 0 黑边 0 裁字幕且竖屏不动 |
| **解码与调度** | **双线程异步预解流水线**（`xo-decode` 独立线程 + 6 槽私享 GPU 预备池 + 4 帧视频 / 20 块音频预解队列，`#3`）+ **Condvar 事件驱动零轮询唤醒**（`#4`）+ **GOP 精准快跳 Seek & 无卡顿长按倍速时钟重锚** | 2K/4K 60fps 与长按 `→` 2.5×/3.0× 加速丝滑零掉帧，`-5s/+5s` 精准落帧不回弹，待机 0% 轮询 CPU |
| **直播与弱网** | **Enhanced-FLV（HEVC `hvc1` / AV1 `av01`）+ HLS 内存喂流器**（`#6`）、**音频单主时钟 + 12 槽 GPU 预备池 + 动态 60fps FLV 转封装** + **CDN 指数退避无缝自愈重连** + **LiveBytePipe 水位自适应 WSOLA 无感追帧**（`#5`） | 抖音 / B 站 / 聚合直播 4K 60fps 蓝光原画零顿挫直出，弱网断连无黑屏，支持居中 4 列全量高清图送礼、极简勋章抽屉与推荐流荣誉/粉丝团徽章 |
| **安全存储与自愈** | **Go `securestore`（Windows DPAPI / macOS Keychain）+ Rust `xo-storage`（AES-256-GCM + `MoveFileExW` 原子替换）双层 `.bak` 快照自愈** + **30 天长效验证信任** + **冷启 WebView2 Cookie 静默回注** | 崩溃或杀软锁文件绝不丢登录与配置，显式退出彻底清理不复活，告别误弹「请重新扫码登录」与反复验证 |
| **音频与健壮性** | **WASAPI 10 段 EQ + WSOLA 原声保调变速 + Auto-Level 动态 RMS 响度均衡**（`#9`）+ **耳机/蓝牙热插拔毫秒级自愈**（`#8`）+ **D3D11 TDR / 休眠唤醒自动重建自愈**（`#10`） | 刷短视频音量始终平稳舒适，切蓝牙/拔耳机 0 中断，合盖休眠唤醒告别黑屏 |
| **交互与诊断** | **高刷插值 144Hz/240Hz 丝滑弹幕** + **悬浮居中发弹幕与极简底部控条** + **全新进度条与 `0:00 - X:XX` 胶囊时长徽章** + **`Ctrl+Shift+D` 极客性能诊断 OSD**（`#11`） | 弹幕无掉帧拖影、进度微调更顺手，实时透出渲染 FPS、掉帧、DXVA 格式、GPU 耗时、队列深度与 A/V 偏差 |

---

## XoDouyin 独家增强功能与自定义玩法

- **免外置播放器 · 自研 Rust `xo-player 0.9.0` 10/14-Tap 4K 超分 + 左右真原画对比 + 真 HDR10/HLG**：基于共享 D3D11 多线程设备与零拷贝 NT 共享表面，覆盖 480P / 720P / 1080P / 2K 实时升频至 4K，原生 4K 片源自动走 5-Tap RCAS 快路径；支持 **10-Tap / 14-Tap 旗舰 4K**、**4 档细节精修（轻度/标准/强效/极致）**、**真 GPU 左右原画｜超分分屏对比**、**非线性中心 1:1 零裁剪智能全覆盖** 与 4 档色彩/护眼预设，全部参数 `<0.3ms` 实时生效（含暂停态预览），右上角配有实时超分胶囊与 `Ctrl+Shift+D` 极客诊断浮层。
- **自定义左上角品牌名称 & 胶囊级精细 UI**：默认显示 `XoDouyin`，可在 **设置 → 外观与窗口 → 左上角品牌名称** 自由修改；底部播放栏升级为悬浮居中发弹幕、精简工具箱与带 `0:00 - X:XX` 时长胶囊的高精度进度条；设置页支持一键胶囊开关切换右侧操作栏、音量均衡与诊断浮层。
- **iOS 26 液态玻璃原生客户端（独立直连）**：SwiftUI 液态玻璃原生界面 + 内嵌纯 Go 核心（`libmydouyincore.a`），无需电脑挂后台；支持抖音 / 红果短剧（含手机号验证码登录与自动连刷）/ B 站 / TVBox、原画质液态玻璃直播间、全平台引力场搜索、半透明液态玻璃评论区（作者头像跳转、评论图预览、动态表情包播放、实况图查看与下载）、原生系统分享与离线连刷。
- **四层全场景智能跳过广告 & Windows Smooth SMTC 适配**：同时支持进度条章节、弹幕/热评空降雷达、WinRT OCR 字幕口播与社区空降库四层去广告；主动向 Windows SMTC（兼容 `fursonek/smooth`）推送高清 PNG 品牌 Logo 与视频封面。

---

## 快速下载与安装

所有安装包与校验文件发布在 [GitHub Releases](https://github.com/Kian0-cell/MyDouyin/releases/latest)。

### 1. 桌面端（macOS / Windows / Linux）

- **macOS（需 13 Ventura 及以上）**：从 Releases 下载 `XoDouyin-<版本>-arm64.dmg`（Apple Silicon）或 `amd64.dmg`（Intel），拖入 `/Applications`。首次打开未公证包时在「系统设置 › 隐私与安全性」点「仍要打开」，或执行：

```sh
xattr -dr com.apple.quarantine /Applications/XoDouyin.app
```

- **Windows 10 / 11（`x64` / `ARM64`）**：从 [官网 R2 极速通道](https://xodouyin.pages.dev/#download) 或 Releases 下载 `XoDouyin-setup-<版本>-amd64.exe` 或免安装压缩包直接运行。

  Windows 版内置自研 Rust `xo_core.dll`（`xo-player 0.9.0`）全套音视频硬解、D3D11 10/14-Tap 4K 超分、HDR10/HLG 色调映射与 WASAPI 音频引擎，无需 FFmpeg、mpv、yt-dlp 或 HEIF 扩展；播红果短剧缺少 HEVC 解码器时在播放页点 **一键安装** 即可获取微软官方免费 HEVC 扩展。

- **Linux（`x86_64`，实验性）**：从 Releases 下载 `.deb` / `.rpm` / `.tar.gz` 安装（依赖 GTK3、WebKitGTK 4.1 与 GStreamer 插件）。

  Linux 端使用番茄小说离线听书（系统 TTS）需自行安装 [Piper](https://github.com/rhasspy/piper) 及中文语音模型（`.onnx`）。

### 2. iOS 原生端（iPhone / iPad，iOS 17–26+）

- 从 [GitHub Releases](https://github.com/Kian0-cell/MyDouyin/releases/latest) 下载 `XoDouyin-<版本>-ios-arm64-unsigned.ipa`。
- 支持 **TrollStore 巨魔永久安装** 或 **AltStore / SideStore / 爱思 / 个人证书自签安装**，内嵌纯 Go 核心直连（无需后台挂电脑），开箱支持抖音、红果短剧（含手机号验证码登录）、B 站、TVBox、原画直播与液态玻璃沉浸交互。

### 3. Android 手机 / 平板与 Android TV

- 标准版（Android 6.0+）：不确定架构装 `mydouyin-tv-<版本>-universal.apk`（也可按系统位数选 `arm64-v8a` 或 `armeabi-v7a`）。
- Android 5.1（API 22）老电视：装独立包 `mydouyin-tv-api22-<版本>-<架构>.apk`（`dev.margbug.mydouyin.tv.legacy`）。
- 完整选包、TCL / 雷鸟国行电视安装方法与伴侣配对步骤见 [Android 端与客厅伴侣指南](guides/android-tv-and-companion.md)。

### 4. 无头 Docker 客厅伴侣服务端（NAS / Linux）

无需电脑常开，即可为 Android TV 提供 24 小时加密同步、十平台 WebUI 扫码 / Cookie 管理与内置 JRE 21 的 TVBox T3 引擎（详见 [deploy/README.md](deploy/README.md)）：

```sh
mkdir -p data && chown 10001:10001 data && docker compose up -d --build
```

启动后访问 `http://<NAS_IP>:43221`，口令见 `./data/admin-token`（`43221` 仅限局域网，异地连接电视只转发 `43220/tcp`）。

---

## 全局能力与快捷键概览

- **同进程双屏独立副窗口**：按 `T` 开启分屏，点击 **弹出独立窗口** 可在单进程内将副屏视频或 `MyLive` 网格迁出到第二块显示器独立缩放与全屏（支持 CLI `--new-window [模式]`），关闭或点 **收回分屏** 无损迁回且不互踢登录态。
- **隐身模式、置顶与后台省电**：播放栏眼睛按钮或全局热键开启隐身模式，鼠标移出即完全透明、点击穿透并自动暂停播放；`⌘⇧T` / `Ctrl+Shift+T` 随时置顶；Windows 最小化或缩到托盘 2 秒后停止视频纹理硬解，后台 GPU 解码占用降至 `0%`。
- **响度均衡与全局 AI 字幕**：内置跨流响度均衡与全局默认倍速；支持接入本机 `whisper-server` 或 OpenAI 兼容语音转写接口生成实时双语 AI 字幕。
- **完整快捷键、CLI 与诊断**：支持自定义全部播放与各模式快捷键（应用内按 `?` 查看），支持 CLI 唤起与无焦点后台控播（`xodouyin toggle / pause / next / prev / mute`），并在「设置 → 更新」提供一键复制诊断信息（含 HDR 状态、超分引擎与进程资源计数）。

查看完整快捷键总表、CLI 命令、Windows 兼容渲染模式、数据存储路径与常见问题：[全局功能、快捷键与 FAQ 指南](guides/global-and-shortcuts.md)。

---

## 性能与资源占用亮点

所有实测方法与数据记录于 [PERFORMANCE.md](PERFORMANCE.md)，版本演进记录于 [CHANGELOG.md](CHANGELOG.md)：

- **macOS 1080p 解码约 65 MB**：使用 `AVPlayerLayer` 原生视频层后，`VTDecoderXPCService` 物理内存由约 180 MB 降至约 65 MB。
- **macOS 刷视频零写盘**：显式启用 `AVURLAssetUsesNoPersistentCacheKey`，避免连看 8 条视频向 `$TMPDIR/MediaCache` 写入约 300 MB 临时文件。
- **按需签名页闲置自动释放**：抖音写操作签名页约 80 MB（闲置 10 秒销毁）；YouTube 隐藏 WebView 仅在铸造 PoToken / 签名时拉起（闲置 3 分钟销毁）。
- **起播延迟与并发控制**：虚拟化列表与 12 路封面下载 / 4 路解码上传 GPU 即释放 CPU 像素；红果 CENC 首轮 512 KiB 单次探测拉齐 `moov` 盒；代理分块缓存与 B 站 6 路多 CDN 并发加速显著缩短起播与拖拽等待。

---

## 从源码构建与测试

需要 **Go 1.27.3+**（通过 `go tool mygo` 调用内置 MyGo 工具链）；Windows 端若修改自研 Rust 内核（`xo/`）还需安装 **Rust 1.85+ (`cargo`)**：

```sh
# 1. 构建并测试自研 Rust 内核与 xo-player 0.9.0（Windows）
cd xo && cargo test -p xo-player -p xo-server -p xo-ffi && cargo build --release -p xo-ffi

# 2. 本地开发运行 Go + MyGo 桌面端
go run .

# 3. 运行 Go 单元测试与仓库不变量校验
go test -short . ./internal/...
```

- **macOS 跨平台发版打包**（`darwin/arm64`、`darwin/amd64`、`windows/amd64`、`windows/arm64`、`linux/amd64`）：`./scripts/build-release.sh`（默认仅保留最新 1 份 `build.noindex/release-*`）。
- **发布至 Cloudflare R2 与 GitHub Releases**：`./scripts/publish-release.sh`（只发 R2 可加 `--r2-only`）。
- **Windows 本地打包（PowerShell 7）**：`./scripts/build-windows.ps1`（支持 `-Arch amd64`、`-Arch arm64`、`-Arch all`）。

---

## 路线图、贡献与开源许可

- **规划路线**：跨端与长期规划见 [ROADMAP.md](ROADMAP.md)。
- **反馈与贡献**：提交 bug 或建议请前往 [GitHub Issues](https://github.com/Kian0-cell/MyDouyin/issues/new/choose)（每个 issue 只写一件事）。提交 PR 前请先阅读 [CONTRIBUTING.md](CONTRIBUTING.md)。
- **致谢**：本项目基于上游 [MyDouyin](https://github.com/margbug01/MyDouyin) 持续增强，感谢 [MyGo](https://github.com/egoist/mygo)、[openhongguo](https://github.com/beilunyang/openhongguo)（及 [J3n5en/openhongguo](https://github.com/J3n5en/openhongguo)）、[purego](https://github.com/ebitengine/purego)、[gen2brain/h265](https://github.com/gen2brain/h265)、[FongMi/TV](https://github.com/FongMi/TV)、[alist-tvbox](https://github.com/power721/alist-tvbox)、[xiugou-tv](https://github.com/qfw66/xiugou-tv) 与 [moejs](https://github.com/MoeForge/moejs) 等开源项目。
- **友链**：[LINUX DO](https://linux.do)（真诚、友善、团结、专业的开源与技术交流社区）。
- **开源许可**：本项目基于 [Apache License 2.0](LICENSE) 开源。
