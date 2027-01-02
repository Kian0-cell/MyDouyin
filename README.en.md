<div align="center">

<p>
  <img src="docs/douyin-icon.png" width="56" height="56" alt="XoDouyin icon">
  &nbsp;
  <img src="docs/hongguo-icon.png" width="56" height="56" alt="MyHongguo icon">
  &nbsp;
  <img src="docs/tiktok-icon.png" width="56" height="56" alt="MyTikTok icon">
  &nbsp;
  <img src="docs/bilibili-icon.png" width="56" height="56" alt="MyBili icon">
  &nbsp;
  <img src="docs/youtube-icon.png" width="56" height="56" alt="MyYouTube icon">
  &nbsp;
  <img src="docs/renren-icon.png" width="56" height="56" alt="MyRenren icon">
  &nbsp;
  <img src="docs/tvbox-icon.png" width="56" height="56" alt="MyTV icon">
  &nbsp;
  <img src="docs/fanqie-icon.png" width="56" height="56" alt="MyFanqie icon">
  &nbsp;
  <img src="docs/live-icon.png" width="56" height="56" alt="MyLive icon">
  &nbsp;
  <img src="docs/ximalaya-icon.png" width="56" height="56" alt="MyXimalaya icon">
</p>

# XoDouyin

**Open-source native 10-in-1 video, multi-live, novel, and audiobook client (macOS / Windows / Linux / iOS / Android / Android TV / Docker Companion)**

[简体中文](README.md) · **English**

[![Latest Release](https://img.shields.io/github/v/release/Kian0-cell/MyDouyin?style=flat-square&label=latest&color=fe2c55)](https://github.com/Kian0-cell/MyDouyin/releases/latest) ![Xo Rust Engine](https://img.shields.io/badge/Xo%20Rust-xo--player%200.9.0-dea584?style=flat-square&logo=rust&logoColor=white) ![macOS 13+ Apple Silicon | Intel](https://img.shields.io/badge/macOS%2013%2B-Apple%20Silicon%20%7C%20Intel-111111?style=flat-square&logo=apple&logoColor=white) ![Windows 10/11 x64 | ARM64](https://img.shields.io/badge/Windows-10%20%7C%2011%20x64%20%7C%20ARM64-0078d4?style=flat-square) ![iOS 17–26+ Liquid Glass](https://img.shields.io/badge/iOS%2017--26%2B-Liquid%20Glass%20IPA-000000?style=flat-square&logo=apple&logoColor=white) ![Android & TV](https://img.shields.io/badge/Android%20%26%20TV-API%2022%2B-3ddc84?style=flat-square&logo=android&logoColor=white) ![Go + MyGo](https://img.shields.io/badge/Go-MyGo%20Native-00add8?style=flat-square&logo=go&logoColor=white) [![Apache-2.0](https://img.shields.io/badge/License-Apache%202.0-2563eb?style=flat-square)](LICENSE)

[![Listed on Awesome MyGo](https://awesomemygo.dev/badge.svg)](https://awesomemygo.dev/apps/mydouyin)

**[Official Website](https://xodouyin.pages.dev/)** · **[Download Latest](https://github.com/Kian0-cell/MyDouyin/releases/latest)** · [Rust `xo-player 0.9.0`](#self-developed-rust-xo-core--xo-player-090) · [Platforms](#platform-and-endpoint-compatibility) · [Modes & Guides](#supported-modes-and-guide-directory) · [Install](#quick-download-and-installation) · [Global Features](#global-features-and-shortcuts) · [Changelog](CHANGELOG.md)

<br>

<img src="docs/screenshots/hero.webp" width="860" alt="XoDouyin Orbit home screen showing Porcelain Light and Pure Black Dark themes with floating navigation rail">

</div>

**XoDouyin** combines a native **Go + [MyGo](https://github.com/egoist/mygo) desktop UI** with our **self-developed Rust core (`xo-core` + `xo-player 0.9.0`)**, unifying **Douyin, Hongguo Short Dramas, TikTok, bilibili, YouTube, Renren Video, MyTV (TVBox), Fanqie Novel, 4-Platform Multi-Live, and Ximalaya** plus an on-demand **Plugin Market** inside one native binary, alongside a native **iOS 26 Liquid Glass** SwiftUI client. Zero Electron, zero Android emulator, zero FFmpeg, and zero Node / Deno / yt-dlp. On Windows, playback is now **100% pure-Rust `xo-player 0.9.0`** (DXVA hardware decode + shared D3D11 10/14-Tap 4K super-resolution + true 10-bit HDR10/HLG ACES tone mapping + WASAPI 10-band EQ/WSOLA/Auto-Level loudness).

> [!IMPORTANT]
> XoDouyin is an independent open-source enhanced client unaffiliated with Douyin, Hongguo, Fanqie Novel, TikTok, ByteDance, bilibili, YouTube / Google, Renren Video, Huya, Douyu, or Ximalaya. All data stays local with zero telemetry. Use only with your own accounts and follow each platform's terms of service.
>
> MyTV ships with no built-in content or recommended sources. MyFanqie reads free chapters directly and never bypasses paid authentication. Custom book sources, subscriptions, and third-party plugins are user-supplied; verify that you have the right to use them.

---

## Platform and endpoint compatibility

| Platform / Endpoint | Requirements | UI and media pipeline | Guide |
| --- | --- | --- | --- |
| **Windows Desktop** | Windows 10 / 11 (`x64` / `ARM64`) | **100% Pure-Rust `xo-player 0.9.0`** (DXVA HW decode + shared D3D11 context + dual-thread async decode + event-driven wakeup + **10/14-Tap 4K SR / 5-Tap 4K RCAS + true 10-bit HDR10/HLG ACES tone mapping** + WASAPI 10-band EQ / WSOLA / Auto-Level loudness / hot-plug auto-recovery + D3D11 TDR wake recovery + `Ctrl+Shift+D` Geek OSD), zero FFmpeg, 0% background GPU | [Rust Core Docs](xo/README.md) · [Global & Diagnostics](guides/en/global-and-shortcuts.md) |
| **macOS Desktop** | macOS 13 Ventura or later (`Apple Silicon` / `Intel`) | Native AVFoundation zero-disk-cache decode (~65 MB at 1080p) with custom brand title and in-app updates | [Global & FAQ](guides/en/global-and-shortcuts.md) |
| **Linux Desktop** | `x86_64` packages or build from source (experimental) | MyGo (OpenGL) + GStreamer (VA-API / NVDEC) + WebKitGTK 4.1 | [Linux Source Build](guides/en/global-and-shortcuts.md#5-linux-source-build-experimental) |
| **iOS Native App (iPhone / iPad)** | iOS 17.0+ / optimized for **iOS 26 Liquid Glass** (`arm64` unsigned IPA for TrollStore / sideloading) | Native SwiftUI Liquid Glass UI + embedded Go core (`libmydouyincore.a`) + AVPlayer hardware decode; supports Douyin, bilibili, Hongguo (SMS login), TVBox, original-quality live rooms, multi-platform Gravity Field, animated stickers/Live Photos, native share & domestic DoH/DNS acceleration | [iOS Source](ios/) · [Releases](https://github.com/Kian0-cell/MyDouyin/releases/latest) |
| **Android Phone & Tablet** | Android 6.0+ (`arm64-v8a` / `armeabi-v7a` / `universal`) | Immersive transparent status-bar fullscreen, swipe channel switching, touch typography, and sleep timer | [Android Guide](guides/en/android-tv-and-companion.md) |
| **Android TV** | Standard Android 6.0+ and legacy **Android 5.1 (API 22+)** | D-pad remote UI, 4-tab settings with mode visibility manager, air-mouse seek bar, sleep timer, and self-updater | [Android TV Guide](guides/en/android-tv-and-companion.md) |
| **Headless Linux / Docker Companion** | `linux/amd64` / `linux/arm64` (`xodouyin-companion`) | Zero-GUI static Go daemon + JRE 21 (TVBox T3 spiders) + authenticated dark WebUI (`43221`) | [Companion Guide](guides/en/android-tv-and-companion.md#4-desktop-companion-and-headless-linux--docker-companion-server) · [NAS Deploy](deploy/README.md) |

---

## Supported modes and guide directory

Desktop organizes the ten built-in modes into six content groups (`Cmd+1`–`Cmd+6` on macOS, `Ctrl+1`–`Ctrl+6` on Windows / Linux; press again to cycle sibling modes). Untouched modes remain lazily uninitialized with zero background traffic.

| Group shortcut | Mode | Summary | Detailed guide |
| --- | --- | --- | --- |
| `Cmd+1` / `Ctrl+1` | **Douyin (`XoDouyin`)** | Orbit home, 1080p/4K hardware decode, built-in D3D11 super-resolution, smart borderless, 7-level video zoom/crop, clickable chapter menu & previews, expandable descriptions, customizable rail, double-tap Space like, live & animated/image comments | [Douyin & TikTok](guides/en/douyin-tiktok.md) |
| `Cmd+1` / `Ctrl+1` | **TikTok (`MyTikTok`)** | For You, Following & Live, WebVTT multilingual subtitle translation, caption translation, Windows DPAPI encrypted sessions, and isolated overseas proxy | [Douyin & TikTok](guides/en/douyin-tiktok.md#mytiktok-mode) |
| `Cmd+2` / `Ctrl+2` | **Hongguo (`MyHongguo`)** | Login-free short & animated dramas, Dual-Wing Orbit, streaming CENC decryption, auto next season, Fanqie novel & adaptation cross-links, New Releases filter | [Hongguo Short Dramas](guides/en/hongguo.md) |
| `Cmd+3` / `Ctrl+3` | **bilibili (`MyBili`)** | App/Web dual feed, multi-account VIP stream borrowing, multi-CDN DASH acceleration, pure-Go batch downloads, favorites batch manage, segmented danmaku, and 3-tab login | [bilibili](guides/en/bilibili.md) |
| `Cmd+3` / `Ctrl+3` | **YouTube (`MyYouTube`)** | Pure-Go SABR hardware playback (no Node / yt-dlp), multi-language audio track selector, bilingual subtitles, chapter drawer, and one-click YouTube TV OAuth2 login | [YouTube & Renren](guides/en/youtube-renren.md) |
| `Cmd+4` / `Ctrl+4` | **Renren Video (`MyRenren`)** | US/KR/JP dramas, movies & anime via pure-Go client, Alibaba Cloud CDN failover, curated danmaku seek, and SMS/QR/WebView zero-copy login | [YouTube & Renren](guides/en/youtube-renren.md#myrenren-mode) |
| `Cmd+4` / `Ctrl+4` | **MyTV (`TVBox`)** | TVBox subscriptions (FongMi / alist-tvbox), OpenList/WebDAV drives, pure-Go MKV multi-audio & embedded subtitles, M3U live TV, DLNA cast, and optional T3 spider engine | [MyTV / TVBox](guides/en/mytv-tvbox.md) |
| `Cmd+5` / `Ctrl+5` | **Multi-Live (`MyLive`)** | Huya, Douyu, bilibili & Douyin pure-Go streams, five grid layouts (`1x1` to `2x2`), instant `#1` swap, 300% volume boost, WebSocket danmaku, and PiP cycling | [Multi-Live Hub](guides/en/mylive.md) |
| `Cmd+6` / `Ctrl+6` | **Fanqie Novel (`MyFanqie`)** | Login-free free chapters, paragraph/chapter/book comments, 50–2000 WPM auto-read, cloud shelf & progress sync, offline/OpenAI TTS, split-pane reader, and custom sources | [Fanqie & Ximalaya](guides/en/fanqie-ximalaya.md) |
| `Cmd+6` / `Ctrl+6` | **Ximalaya (`MyXimalaya`)** | Audiobooks & podcasts, track manuscripts, `nyx` cloud history resume, persistent bottom mini-bar while reading novels, and honest lite listen-time unlocking | [Fanqie & Ximalaya](guides/en/fanqie-ximalaya.md#myximalaya-mode-ximalaya) |
| By manifest | **Plugin Market / Dongpian** | Pure-Go `moejs` TypeScript plugin runtime with on-demand install and updates; ships Dongpian plugin with fast startup, line fallback, and millisecond full danmaku | [Plugins & Dongpian](guides/en/plugins.md) |

---

## Self-Developed Rust `xo-core` & `xo-player 0.9.0`

The legacy Go `mfEngine` has been completely removed on Windows. All VOD, live streams, Bilibili/YouTube Dual-Track DASH, HLS (`.m3u8`), Enhanced-FLV, and local playback now run natively on our Rust engine **`xo_core.dll` (`xo-player 0.9.0`)** (see [xo/README.md](xo/README.md)):

- **Shared D3D11, Flagship 4K Super-Resolution & Zero-Crop Panorama (`#1`, `#2`, `#7`)**: Process-wide multithreaded D3D11 device + 6 precompiled HLSL shaders (**10-Tap Fast 4K**, **14-Tap Flagship 4K**, **5-Tap Native 4K RCAS** fast path), **4-tier dual-scale detail sharpening**, **true GPU Left-Original | Right-SuperRes split-screen comparison**, **non-linear center-1:1 zero-crop Smart Full Cover** (keeping portrait untouched), and **true 10-bit HDR10 (PQ) / HLG → BT.709 ACES filmic tone mapping**—all updating in `<0.3ms` live even while paused.
- **Dual-Thread Async Decode & Zero-Polling Wakeup (`#3`, `#4`)**: Dedicated `xo-decode` worker with 6-slot GPU staging pool (4-frame video / 20-chunk audio lookahead), Condvar-driven `XoPlayerSessionWait` wakeup (0% idle CPU), frame-accurate fast-skip seeking, and glitch-free long-press speed-boost clock re-anchoring.
- **Enhanced-FLV / HLS Live & 60fps Zero-Hitch Pipeline (`#5`, `#6`)**: Native `hvc1` (HEVC) / `av01` (AV1) Enhanced-FLV & HLS in-memory `IMFByteStream` feeder with audio-master smooth clocking, 12-slot live GPU staging pool, dynamic 60fps FLV→fMP4 muxing, exponential-backoff CDN auto-reconnect, adaptive WSOLA catchup, centered 4-column visual gift catalog, and honor/fan-club badge decoding with minimal-badge toggle.
- **30-Day Hardened Storage & Cold-Start Self-Healing**: Dual-layer encrypted persistence (`securestore` DPAPI/Keychain + Rust `xo-storage` AES-256-GCM with `MoveFileExW` atomic swaps and `.bak` recovery), 30-day verification trust & token retention, and automatic WebView2 cookie re-seeding before writes to prevent spurious re-login prompts.
- **WASAPI Audio DSP & Auto-Recovery (`#8`, `#9`, `#10`)**: 10-band EQ, pitch-preserving WSOLA tempo, Auto-Level dynamic RMS loudness normalizer, millisecond headphone/Bluetooth hot-plug recovery, and automatic D3D11 TDR / sleep-wake recovery.
- **High-Refresh UI & Geek OSD (`#11`)**: 144Hz/240Hz interpolated danmaku rendering, floating centered danmaku composer, upgraded progress bar with `0:00 - X:XX` duration capsule, and live **`Ctrl+Shift+D` Geek Diagnostics OSD**.

---

## XoDouyin exclusive enhancements

- **100% Pure-Rust `xo-player 0.9.0` 10/14-Tap 4K Super-Resolution + GPU Split-Compare + True HDR10/HLG**: Zero external player or FFmpeg required. Supports live `<0.3ms` switching (even while paused) across **10-Tap Fast 4K**, **14-Tap Flagship 4K**, **4-tier sharpness**, **true GPU Left-Original | Right-SR split comparison**, **zero-crop center-1:1 Smart Full Cover**, and 4 GPU color/eye-care presets with a clickable top-right status badge and `Ctrl+Shift+D` Geek Diagnostics OSD.
- **Customizable top-left brand title & capsule UI**: Defaults to `XoDouyin` and can be renamed live under **Settings > Appearance & Window**; includes centered floating danmaku input, compact toolbar, upgraded seek bar with `0:00 - X:XX` capsule, and capsule toggles in Settings.
- **Native iOS 26 Liquid Glass client (standalone)**: SwiftUI Liquid Glass app embedding the Go core (`libmydouyincore.a`) for direct standalone playback across Douyin, Hongguo (with SMS login & auto-swipe episodes), bilibili, and TVBox—featuring original-quality live rooms, multi-platform Gravity Field search, translucent Liquid Glass comments (author avatars, animated stickers, Live Photo viewer/save), native share sheet, and offline TikTok-style swipe.
- **4-layer ad skipping & Windows Smooth SMTC**: Combines chapter markers, danmaku/comment radar, WinRT OCR subtitle scanning, and community SponsorBlock; pushes crisp PNG brand logos & artwork to Windows SMTC (`fursonek/smooth`).

---

## Quick download and installation

All installers and packages are published on [GitHub Releases](https://github.com/Kian0-cell/MyDouyin/releases/latest).

### 1. Desktop (macOS / Windows / Linux)

- **macOS (13 Ventura or later)**: Download `XoDouyin-<version>-arm64.dmg` (Apple Silicon) or `amd64.dmg` (Intel) and drag **XoDouyin.app** into `/Applications`. For unnotarized builds, allow in **System Settings > Privacy & Security** or run:

```sh
xattr -dr com.apple.quarantine /Applications/XoDouyin.app
```

- **Windows 10 / 11 (`x64` / `ARM64`)**: Download `XoDouyin-setup-<version>-amd64.exe` or the portable archive from Releases.

  Built-in D3D11 super-resolution and Media Foundation hardware decoding require no FFmpeg, mpv, yt-dlp, or HEIF extension. For Hongguo HEVC videos, click **One-click install** (`一键安装`) in the player to install Microsoft's free HEVC extension automatically.

- **Linux (`x86_64`, experimental)**: Download `.deb`, `.rpm`, or `.tar.gz` from Releases (requires GTK3, WebKitGTK 4.1, and GStreamer plugins).

  Offline system TTS on Linux (for MyFanqie read-aloud) requires installing [Piper](https://github.com/rhasspy/piper) and a Chinese voice model (`.onnx`).

### 2. iOS Native App (iPhone / iPad, iOS 17–26+)

- Download `XoDouyin-<version>-ios-arm64-unsigned.ipa` from [GitHub Releases](https://github.com/Kian0-cell/MyDouyin/releases/latest).
- Install via **TrollStore** or sideload with **AltStore / SideStore / personal certificate**—runs completely standalone with the embedded Go core.

### 3. Android Phone, Tablet, and Android TV

- Standard (Android 6.0+): Install `mydouyin-tv-<version>-universal.apk` if unsure, or the smaller `arm64-v8a` / `armeabi-v7a` build matching your OS ABI.
- Legacy Android 5.1 (API 22) TVs: Install `mydouyin-tv-api22-<version>-<abi>.apk` (separate package `dev.margbug.mydouyin.tv.legacy`).
- Full ABI guide, TCL / Thunderbird TV installation steps, and companion pairing live in [Android & Companion guide](guides/en/android-tv-and-companion.md).

### 4. Headless Docker companion server (NAS / Linux)

Run 24/7 encrypted Android TV sync, 10-platform WebUI cookie/QR management, and built-in JRE 21 TVBox T3 spider execution without keeping a desktop PC awake (see [deploy/README.md](deploy/README.md)):

```sh
mkdir -p data && chown 10001:10001 data && docker compose up -d --build
```

Open `http://<NAS_IP>:43221` with the admin token from `./data/admin-token` (keep `43221` on LAN only; forward only `43220/tcp` for remote TVs).

---

## Global features and shortcuts

- **Same-process dual-window split screen**: Press `T` to split, then click **Pop out window** to move the side player or `MyLive` grid into an independent native window on a second monitor (`--new-window [mode]` via CLI) without multi-process WebView session conflicts.
- **Stealth mode, Always on Top, and 0% background GPU**: Toggle Stealth mode from the player bar or a global hotkey to make the window transparent, click-through, and auto-paused whenever the pointer leaves; toggle pin with `Cmd+Shift+T` / `Ctrl+Shift+T`; Windows stops background GPU texture decoding 2 seconds after minimizing to tray.
- **Loudness normalization and global AI subtitles**: Normalize audio loudness globally, set a persistent default playback speed, and attach a local `whisper-server` or OpenAI-compatible transcription API for live bilingual AI subtitles.
- **Shortcuts, CLI, and diagnostics**: Rebind shortcuts under **Settings > Shortcuts** (press `?` in-app), control playback without stealing focus (`xodouyin toggle / pause / next / prev / mute`), and export full diagnostics (HDR state, super-resolution engine, process counters) via **Settings > Update > Copy**.

See the complete shortcut table, CLI commands, Windows compatibility rendering mode, data paths, and FAQ in [Global features, shortcuts, and FAQ](guides/en/global-and-shortcuts.md).

---

## Measured performance highlights

Full benchmarks live in [PERFORMANCE.md](PERFORMANCE.md); release history lives in [CHANGELOG.md](CHANGELOG.md):

- **~65 MB 1080p decode on macOS**: `AVPlayerLayer` cut `VTDecoderXPCService` physical memory from ~180 MB to ~65 MB.
- **Zero persistent video disk writes on macOS**: `AVURLAssetUsesNoPersistentCacheKey` eliminates ~300 MB of temporary MP4 writes to `$TMPDIR/MediaCache` per 8 watched videos.
- **Auto-freed helper pages**: Douyin's ~80 MB signing page destroys after 10 seconds idle; YouTube's hidden BotGuard/signature WebView destroys after 3 minutes idle.
- **Fast startup and bounded lists**: Virtualized lists with 12-way cover download and 4-way decode releasing CPU pixels after GPU upload; `512 KiB` single-RTT Hongguo CENC probes; chunked RAM caching and 6-way multi-CDN bilibili DASH acceleration.

---

## Build from source and test

Requires **Go 1.27.3+** (invokes the bundled MyGo toolchain via `go tool mygo`) and **Rust 1.85+ (`cargo`)** when modifying `xo/` on Windows:

```sh
# 1. Build & test the self-developed Rust core + xo-player 0.9.0 (Windows)
cd xo && cargo test -p xo-player -p xo-server -p xo-ffi && cargo build --release -p xo-ffi

# 2. Run locally in development
go run .

# 3. Run unit tests and repository invariants
go test -short . ./internal/...
```

- **macOS cross-platform release build** (`darwin/arm64`, `darwin/amd64`, `windows/amd64`, `windows/arm64`, `linux/amd64`): `./scripts/build-release.sh` (retains the latest 1 `build.noindex/release-*` by default).
- **Publish to Cloudflare R2 and GitHub Releases**: `./scripts/publish-release.sh` (pass `--r2-only` for R2 only).
- **Windows local build (PowerShell 7)**: `./scripts/build-windows.ps1` (`-Arch amd64`, `-Arch arm64`, or `-Arch all`).

---

## Roadmap, contributing, and license

- **Roadmap**: Long-term platform plans live in [ROADMAP.md](ROADMAP.md).
- **Issues & PRs**: Use [GitHub Issues](https://github.com/Kian0-cell/MyDouyin/issues/new/choose) (one issue per problem) and read [CONTRIBUTING.md](CONTRIBUTING.md) before opening a PR.
- **Acknowledgements**: Enhanced on top of upstream [MyDouyin](https://github.com/margbug01/MyDouyin), and built with [MyGo](https://github.com/egoist/mygo), [openhongguo](https://github.com/beilunyang/openhongguo) (and [J3n5en/openhongguo](https://github.com/J3n5en/openhongguo)), [purego](https://github.com/ebitengine/purego), [gen2brain/h265](https://github.com/gen2brain/h265), [FongMi/TV](https://github.com/FongMi/TV), [alist-tvbox](https://github.com/power721/alist-tvbox), [xiugou-tv](https://github.com/qfw66/xiugou-tv), and [moejs](https://github.com/MoeForge/moejs).
- **Community**: [LINUX DO](https://linux.do).
- **License**: Licensed under [Apache License 2.0](LICENSE).
