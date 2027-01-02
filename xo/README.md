# Xo — Self-Developed Rust Core & `xo-player 0.9.0`

**Xo** is the ground-up Rust engine powering **XoDouyin** (`xo-core` + `xo-player 0.9.0`) with zero GC pauses, low memory footprint, 100% pure-Rust Windows playback (completely replacing Go's legacy `mfEngine`), and drop-in C-ABI / HTTP compatibility across Desktop, iOS, Android TV, and Web.

## Workspace Layout

| Crate | Role |
| --- | --- |
| `xo-player` (`0.9.0`) | **Pure-Rust Windows playback engine**: DXVA hardware decode via `IMFSourceReader`, shared multithreaded D3D11 device + 6 HLSL shaders (**10-Tap Fast 4K**, **14-Tap Flagship 4K**, **5-Tap Native 4K RCAS**, **true 10-bit HDR10 PQ / HLG → BT.709 ACES tone mapping**), zero-copy NT shared surfaces (`IDXGIKeyedMutex`), dual-thread async decode (`xo-decode` + 6-slot GPU staging pool + 4-frame video / 20-chunk audio lookahead), event-driven Condvar wakeup (`wait_session`), Enhanced-FLV (`hvc1`/`av01`) + HLS (`.m3u8`) in-memory `IMFByteStream` with CDN auto-reconnect, live WSOLA buffer catchup, WASAPI 10-band EQ / pitch-preserving WSOLA tempo / Auto-Level dynamic RMS loudness / hot-plug auto-recovery, D3D11 TDR sleep-wake recovery, Smooth SMTC, WinRT OCR, and live Geek OSD telemetry |
| `xo-protocol` | Wire-compatible JSON schema (`Mode`, `MediaCard`, `FeedPage`, `DetailResponse`, `PlaySession`, `CoreInfo`, `CoreConfig`, `ApiError`) |
| `xo-storage` | AES-256-GCM encrypted session/cookie vault (`sessions.xo.enc`) + atomic JSON persistence for settings, history, bookmarks, recent searches, downloads |
| `xo-media` | Async HTTP/1.1 + HTTP/2 loopback Range streaming proxy, multi-CDN failover, HLS `.m3u8` rewriter, SSRF-guarded LRU image proxy, silent WAV generator |
| `xo-providers` | Unified async `ModeProvider` trait + pure-Rust engines (Bilibili WBI signer/feed/search/playurl/XML danmaku, Douyin feed/hot-search/session, YouTube suggest/InnerTube, plus Live/Hongguo/Fanqie/TikTok/TVBox/Renren/Ximalaya registry) |
| `xo-server` | `axum` + `tokio` authenticated HTTP/WebSocket core server (`/api/v1/*`, `/api/v1/player/*`, `/media/{stream_id}`, `/api/v1/events`) |
| `xo-ffi` | C-ABI `staticlib` + `cdylib` (`xo_core.dll` / `libxo_core.a`) exporting `XoCore*`, `MyDouyinCore*`, and real-time `XoPlayerSession*` / `XoPlayerSessionWait` symbols (`include/xo_core.h`) |
| `xo-cli` | Standalone `xo` daemon and `--self-test` end-to-end live verification runner |

## `xo-player 0.9.0` Key Subsystems

1. **Shared D3D11 + 10/14-Tap 4K & True HDR10/HLG (`session_win.rs`)**: Single process-wide multithreaded D3D11 device with 6 compiled HLSL shaders (`ps_pass`, `ps_10tap`, `ps_14tap`, `ps_4k_rcas`, `ps_nv12` with BT.2020/PQ/HLG → BT.709 ACES filmic tone map) and automatic `GetDeviceRemovedReason()` TDR recovery.
2. **Dual-Thread Async Decode + Event-Driven Wakeup (`session_win.rs`)**: `xo-decode` worker pre-decodes and GPU-stages up to 4 frames into a 6-slot private texture pool while `run_playback_loop` handles A/V pacing, frame-accurate fast-skip seeking, and zero-stutter rate transitions; `XoPlayerSessionWait` wakes Go's `xoEngine` via `Condvar` with 0% idle polling.
3. **Enhanced-FLV / HLS Live & Adaptive Catchup (`live_stream.rs`, `remux.rs`)**: Zero-disk `IMFByteStream` memory feeder supporting AVC, HEVC (`hvc1`), and AV1 (`av01`) Enhanced-FLV + HLS live streams with exponential-backoff CDN reconnect, monotonic DTS/PTS stitching, and live buffer-level WSOLA catchup (`1.00× ↔ 1.06× / 0.96×`).
4. **WASAPI Audio DSP (`dsp.rs`, `session_win.rs`)**: 10-band biquad EQ, pitch-preserving WSOLA tempo, Auto-Level dynamic RMS loudness normalizer + soft limiter, and automatic `AUDCLNT_E_DEVICE_INVALIDATED` headphone/Bluetooth hot-plug recovery.
5. **Telemetry & Geek OSD (`lib.rs`, `session_win.rs`)**: Exports live render FPS, dropped frames, DXVA/HDR decode format, SR pipeline, GPU render microseconds, video queue depth, A/V sync drift, live buffer KB / catchup rate, and loudness gain dB to `Ctrl+Shift+D`.

## Local Test & Build

```powershell
# Run full Rust unit + integration + FFI test suite (including live HLS, backward seek, and 2.5x boost tests)
cargo test -p xo-player -p xo-server -p xo-ffi

# Build release xo_core.dll for Windows desktop
cargo build --release -p xo-ffi
```

```bash
# Build drop-in iOS MyDouyinCore.xcframework powered by Xo Rust Core
./scripts/build-xo-core.sh --copy-to ios/Frameworks
```
