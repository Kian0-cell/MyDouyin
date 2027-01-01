# Xo — Self-Developed Rust Core

**Xo** is the ground-up Rust core engineered to replace the upstream Go core (`internal/core`, `cmd/ioscore`, `cmd/tvcore`, and the loopback media proxy) with zero GC pauses, tiny memory footprint (~15–25 MB RSS), and 100% wire-contract + C-ABI compatibility across Desktop, iOS, Android TV, and Web.

## Workspace Layout

| Crate | Role |
| --- | --- |
| `xo-protocol` | Wire-compatible JSON schema (`Mode`, `MediaCard`, `FeedPage`, `DetailResponse`, `PlaySession`, `CoreInfo`, `CoreConfig`, `ApiError`) |
| `xo-storage` | AES-256-GCM encrypted session/cookie vault (`sessions.xo.enc`) + atomic JSON persistence for settings, history, bookmarks, recent searches, downloads |
| `xo-media` | Async HTTP/1.1 + HTTP/2 loopback Range streaming proxy, multi-CDN failover, HLS `.m3u8` rewriter, SSRF-guarded LRU image proxy, silent WAV generator |
| `xo-providers` | Unified async `ModeProvider` trait + pure-Rust engines (Bilibili WBI signer/feed/search/playurl/XML danmaku, Douyin feed/hot-search/session, YouTube suggest/InnerTube, plus Live/Hongguo/Fanqie/TikTok/TVBox/Renren/Ximalaya registry) |
| `xo-server` | `axum` + `tokio` authenticated HTTP/WebSocket core server (`/api/v1/*`, `/media/{stream_id}`, `/api/v1/events`) |
| `xo-ffi` | C-ABI `staticlib` + `cdylib` (`xo_core.dll` / `libxo_core.a`) exporting native `XoCore*` and drop-in `MyDouyinCore*` symbols (`include/xo_core.h`) |
| `xo-cli` | Standalone `xo` daemon and `--self-test` end-to-end live verification runner |

## Local Test & Build

```powershell
# Run full Rust unit + integration + FFI test suite and live self-test
./scripts/build-xo-windows.ps1 -Test
```

```bash
# Build drop-in iOS MyDouyinCore.xcframework powered by Xo Rust Core
./scripts/build-xo-core.sh --copy-to ios/Frameworks
```
