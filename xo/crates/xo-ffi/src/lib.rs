//! `xo-ffi` exposes the C-ABI static/dynamic library interface for the **Xo** Rust core.
//!
//! Exports both native **`XoCore*`** symbols and 100% drop-in compatible
//! **`MyDouyinCore*`** symbols so iOS (`MyDouyinCore.xcframework`), Android TV,
//! and Desktop hosts can swap out the upstream Go core with zero client code changes.

use std::ffi::{c_char, c_int, CStr, CString};
use std::panic::catch_unwind;
use std::sync::{Arc, OnceLock};

use parking_lot::Mutex;
use tokio::runtime::Runtime;
use xo_protocol::{CoreConfig, CoreInfo, XO_ENGINE_NAME, XO_PROTOCOL_VERSION};
use xo_server::XoCore;

static RUNTIME: OnceLock<Runtime> = OnceLock::new();
static RUNNING: Mutex<Option<Arc<XoCore>>> = Mutex::new(None);

fn runtime() -> &'static Runtime {
    RUNTIME.get_or_init(|| {
        tokio::runtime::Builder::new_multi_thread()
            .worker_threads(4)
            .thread_name("xo-core")
            .enable_all()
            .build()
            .expect("failed to build Xo tokio runtime")
    })
}

fn cstr_to_string(ptr: *const c_char) -> String {
    if ptr.is_null() {
        return String::new();
    }
    unsafe { CStr::from_ptr(ptr) }
        .to_string_lossy()
        .into_owned()
}

fn to_c_string(s: String) -> *mut c_char {
    CString::new(s)
        .unwrap_or_else(|_| CString::new("{}").unwrap())
        .into_raw()
}

fn info_json(info: CoreInfo) -> String {
    serde_json::to_string(&info).unwrap_or_else(|_| r#"{"error":"json marshal failed"}"#.into())
}

fn start_inner(data_dir: String, cache_dir: String, config_json: String) -> String {
    let mut guard = RUNNING.lock();
    if let Some(existing) = guard.as_ref() {
        return info_json(existing.info());
    }
    let cfg: CoreConfig = if config_json.trim().is_empty() {
        CoreConfig::default()
    } else {
        match serde_json::from_str(&config_json) {
            Ok(c) => c,
            Err(e) => {
                return info_json(CoreInfo {
                    error: format!("configJson: {e}"),
                    ..Default::default()
                });
            }
        }
    };

    match runtime().block_on(XoCore::start(data_dir, cache_dir, cfg)) {
        Ok(core) => {
            let info = core.info();
            *guard = Some(core);
            info_json(info)
        }
        Err(err) => info_json(CoreInfo {
            error: err,
            ..Default::default()
        }),
    }
}

fn stop_inner() {
    let mut guard = RUNNING.lock();
    if let Some(core) = guard.take() {
        core.stop();
    }
}

fn trim_inner(level: c_int) {
    let core = RUNNING.lock().clone();
    if let Some(c) = core {
        c.trim(level as i32);
    }
}

fn suspend_inner() {
    let core = RUNNING.lock().clone();
    if let Some(c) = core {
        c.suspend();
    }
}

fn resume_inner() -> String {
    let core = RUNNING.lock().clone();
    match core {
        Some(c) => info_json(c.resume()),
        None => info_json(CoreInfo {
            error: "core not running".into(),
            ..Default::default()
        }),
    }
}

// ============================================================================
// Native Xo C-ABI exports
// ============================================================================

#[unsafe(no_mangle)]
pub extern "C" fn XoCoreStart(
    data_dir: *const c_char,
    cache_dir: *const c_char,
    config_json: *const c_char,
) -> *mut c_char {
    let out = catch_unwind(|| {
        start_inner(
            cstr_to_string(data_dir),
            cstr_to_string(cache_dir),
            cstr_to_string(config_json),
        )
    })
    .unwrap_or_else(|_| {
        info_json(CoreInfo {
            error: "xo core panic".into(),
            ..Default::default()
        })
    });
    to_c_string(out)
}

#[unsafe(no_mangle)]
pub extern "C" fn XoCoreStop() {
    let _ = catch_unwind(stop_inner);
}

#[unsafe(no_mangle)]
pub extern "C" fn XoCoreTrim(level: c_int) {
    let _ = catch_unwind(|| trim_inner(level));
}

#[unsafe(no_mangle)]
pub extern "C" fn XoCoreSuspend() {
    let _ = catch_unwind(suspend_inner);
}

#[unsafe(no_mangle)]
pub extern "C" fn XoCoreResume() -> *mut c_char {
    let out = catch_unwind(resume_inner).unwrap_or_else(|_| {
        info_json(CoreInfo {
            error: "xo core panic".into(),
            ..Default::default()
        })
    });
    to_c_string(out)
}

#[unsafe(no_mangle)]
pub extern "C" fn XoCoreFreeString(ptr: *mut c_char) {
    if !ptr.is_null() {
        unsafe {
            let _ = CString::from_raw(ptr);
        }
    }
}

#[unsafe(no_mangle)]
pub extern "C" fn XoCoreVersion() -> *mut c_char {
    to_c_string(format!(
        "{}/{} ({})",
        XO_ENGINE_NAME,
        env!("CARGO_PKG_VERSION"),
        XO_PROTOCOL_VERSION
    ))
}

/// Computes a pure-Rust Douyin `a_bogus` signature directly in-process (< 30 us, zero WebView2).
#[unsafe(no_mangle)]
pub extern "C" fn XoCoreSignDouyin(
    query: *const c_char,
    body: *const c_char,
    user_agent: *const c_char,
) -> *mut c_char {
    let out = catch_unwind(|| {
        let q = cstr_to_string(query);
        let b = cstr_to_string(body);
        let ua = cstr_to_string(user_agent);
        xo_server::record_sign_served();
        xo_providers::douyin_sign::sign_abogus(&q, &b, &ua)
    })
    .unwrap_or_default();
    to_c_string(out)
}

/// Computes a pure-Rust Bilibili WBI `w_rid` signature in-process (< 4 us, zero Go GC allocation).
#[unsafe(no_mangle)]
pub extern "C" fn XoCoreSignBiliWbi(
    params_json: *const c_char,
    mixin_key: *const c_char,
    wts: i64,
) -> *mut c_char {
    let out = catch_unwind(|| {
        let raw = cstr_to_string(params_json);
        let mixin = cstr_to_string(mixin_key);
        if mixin.is_empty() {
            return String::new();
        }
        let params: std::collections::BTreeMap<String, String> =
            serde_json::from_str(&raw).unwrap_or_default();
        xo_server::record_sign_served();
        xo_providers::bili::sign_wbi_rid(&params, &mixin, wts.max(0) as u64)
    })
    .unwrap_or_default();
    to_c_string(out)
}

// ============================================================================
// Drop-in MyDouyinCore C-ABI compatibility exports (replaces cmd/ioscore & cmd/tvcore)
// ============================================================================

#[unsafe(no_mangle)]
pub extern "C" fn MyDouyinCoreStart(
    data_dir: *const c_char,
    cache_dir: *const c_char,
    config_json: *const c_char,
) -> *mut c_char {
    XoCoreStart(data_dir, cache_dir, config_json)
}

#[unsafe(no_mangle)]
pub extern "C" fn MyDouyinCoreStop() {
    XoCoreStop()
}

#[unsafe(no_mangle)]
pub extern "C" fn MyDouyinCoreTrim(level: c_int) {
    XoCoreTrim(level)
}

#[unsafe(no_mangle)]
pub extern "C" fn MyDouyinCoreSuspend() {
    XoCoreSuspend()
}

#[unsafe(no_mangle)]
pub extern "C" fn MyDouyinCoreResume() -> *mut c_char {
    XoCoreResume()
}

#[unsafe(no_mangle)]
pub extern "C" fn MyDouyinCoreFreeString(ptr: *mut c_char) {
    XoCoreFreeString(ptr)
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSetEnabled(enabled: c_int) {
    let _ = catch_unwind(|| {
        if let Some(core) = RUNNING.lock().clone() {
            core.state().player.set_enabled(enabled != 0);
        }
    });
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerProbe() -> *mut c_char {
    let out = catch_unwind(|| {
        let st = if let Some(core) = RUNNING.lock().clone() {
            core.state().player.status()
        } else {
            xo_player::XoPlayerEngine::new().status()
        };
        serde_json::to_string(&st).unwrap_or_else(|_| "{}".into())
    })
    .unwrap_or_else(|_| "{}".into());
    to_c_string(out)
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSessionOpen(url: *const c_char) -> u64 {
    catch_unwind(|| {
        let u = cstr_to_string(url);
        let engine = RUNNING
            .lock()
            .clone()
            .map(|c| c.state().player.clone())
            .unwrap_or_else(xo_player::XoPlayerEngine::new);
        xo_player::session::open_session(engine, &u)
    })
    .unwrap_or(0)
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSessionClose(id: u64) {
    let _ = catch_unwind(|| xo_player::session::close_session(id));
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSessionPlay(id: u64) {
    let _ = catch_unwind(|| xo_player::session::play_session(id));
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSessionPause(id: u64) {
    let _ = catch_unwind(|| xo_player::session::pause_session(id));
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSessionSeek(id: u64, pos_us: i64) {
    let _ = catch_unwind(|| xo_player::session::seek_session(id, pos_us));
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSessionSetRateMilli(id: u64, rate_milli: u32) {
    let _ = catch_unwind(|| {
        let rate = (rate_milli.max(250) as f64) / 1000.0;
        xo_player::session::set_session_rate(id, rate);
    });
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSessionSetVolumeMilli(id: u64, vol_milli: u32) {
    let _ = catch_unwind(|| {
        let vol = (vol_milli as f64) / 1000.0;
        xo_player::session::set_session_volume(id, vol);
    });
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSessionOpenDual(
    video_url: *const c_char,
    audio_url: *const c_char,
) -> u64 {
    catch_unwind(|| {
        let v = cstr_to_string(video_url);
        let a = cstr_to_string(audio_url);
        let engine = RUNNING
            .lock()
            .clone()
            .map(|c| c.state().player.clone())
            .unwrap_or_else(xo_player::XoPlayerEngine::new);
        xo_player::session::open_dual_session(engine, &v, &a)
    })
    .unwrap_or(0)
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSessionOpenMemory(data: *const u8, len: usize) -> u64 {
    if data.is_null() || len == 0 {
        return 0;
    }
    catch_unwind(|| {
        let bytes = unsafe { std::slice::from_raw_parts(data, len) }.to_vec();
        let engine = RUNNING
            .lock()
            .clone()
            .map(|c| c.state().player.clone())
            .unwrap_or_else(xo_player::XoPlayerEngine::new);
        xo_player::session::open_memory_session(engine, bytes)
    })
    .unwrap_or(0)
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSessionSetMuted(id: u64, muted: c_int) {
    let _ = catch_unwind(|| xo_player::session::set_session_muted(id, muted != 0));
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSessionSetLoop(id: u64, loop_on: c_int) {
    let _ = catch_unwind(|| xo_player::session::set_session_loop(id, loop_on != 0));
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSessionPoll(
    id: u64,
    out: *mut xo_player::session::XoFramePacket,
) -> c_int {
    if out.is_null() {
        return 0;
    }
    catch_unwind(|| match xo_player::session::poll_session(id) {
        Some(pkt) => {
            unsafe { *out = pkt };
            1
        }
        None => 0,
    })
    .unwrap_or(0)
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSessionWait(
    id: u64,
    last_seq: u64,
    last_state: u32,
    timeout_ms: u32,
    out: *mut xo_player::session::XoFramePacket,
) -> c_int {
    if out.is_null() {
        return 0;
    }
    catch_unwind(|| match xo_player::session::wait_session(id, last_seq, last_state, timeout_ms) {
        Some(pkt) => {
            unsafe { *out = pkt };
            1
        }
        None => 0,
    })
    .unwrap_or(0)
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSessionReadBack(
    id: u64,
    dst: *mut u8,
    cap: usize,
    out_w: *mut u32,
    out_h: *mut u32,
) -> usize {
    if dst.is_null() || cap == 0 {
        return 0;
    }
    catch_unwind(|| {
        let slice = unsafe { std::slice::from_raw_parts_mut(dst, cap) };
        match xo_player::session::readback_session(id, slice) {
            Some((w, h, n)) => {
                if !out_w.is_null() {
                    unsafe { *out_w = w };
                }
                if !out_h.is_null() {
                    unsafe { *out_h = h };
                }
                n
            }
            None => 0,
        }
    })
    .unwrap_or(0)
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSessionError(id: u64) -> *mut c_char {
    let msg = catch_unwind(|| xo_player::session::session_error(id)).unwrap_or_default();
    to_c_string(msg)
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSetSmartWarp(wx_milli: u32, wy_milli: u32) {
    let _ = catch_unwind(|| xo_player::session::set_smart_warp(wx_milli, wy_milli));
}

#[unsafe(no_mangle)]
pub extern "C" fn XoPlayerSetSrLive(
    mode: u32,
    sharpness_milli: u32,
    color_mode: u32,
    split_milli: u32,
    target_mode: u32,
    upscale_2k: u32,
) {
    let _ = catch_unwind(|| {
        xo_player::session::set_sr_live(
            mode,
            sharpness_milli,
            color_mode,
            split_milli,
            target_mode,
            upscale_2k,
        )
    });
}

// Keep all C-ABI entry points anchored so LTO / staticlib dead-code passes never drop them.
#[repr(transparent)]
struct ExportPtr(*const ());
unsafe impl Sync for ExportPtr {}

#[used]
static XO_ABI_EXPORTS_ANCHOR: [ExportPtr; 27] = [
    ExportPtr(MyDouyinCoreStart as *const ()),
    ExportPtr(MyDouyinCoreStop as *const ()),
    ExportPtr(MyDouyinCoreTrim as *const ()),
    ExportPtr(MyDouyinCoreSuspend as *const ()),
    ExportPtr(MyDouyinCoreResume as *const ()),
    ExportPtr(MyDouyinCoreFreeString as *const ()),
    ExportPtr(XoCoreSignDouyin as *const ()),
    ExportPtr(XoCoreSignBiliWbi as *const ()),
    ExportPtr(XoPlayerSetEnabled as *const ()),
    ExportPtr(XoPlayerProbe as *const ()),
    ExportPtr(XoPlayerSessionOpen as *const ()),
    ExportPtr(XoPlayerSessionOpenDual as *const ()),
    ExportPtr(XoPlayerSessionOpenMemory as *const ()),
    ExportPtr(XoPlayerSessionClose as *const ()),
    ExportPtr(XoPlayerSessionPlay as *const ()),
    ExportPtr(XoPlayerSessionPause as *const ()),
    ExportPtr(XoPlayerSessionSeek as *const ()),
    ExportPtr(XoPlayerSessionSetRateMilli as *const ()),
    ExportPtr(XoPlayerSessionSetVolumeMilli as *const ()),
    ExportPtr(XoPlayerSessionSetMuted as *const ()),
    ExportPtr(XoPlayerSessionSetLoop as *const ()),
    ExportPtr(XoPlayerSessionPoll as *const ()),
    ExportPtr(XoPlayerSessionWait as *const ()),
    ExportPtr(XoPlayerSessionReadBack as *const ()),
    ExportPtr(XoPlayerSessionError as *const ()),
    ExportPtr(XoPlayerSetSmartWarp as *const ()),
    ExportPtr(XoPlayerSetSrLive as *const ()),
];

#[cfg(test)]
mod tests {
    use super::*;
    use std::fs;

    #[test]
    fn ffi_dropin_lifecycle_works_end_to_end() {
        let dir = std::env::temp_dir().join(format!("xo_ffi_test_{}", rand::random::<u64>()));
        let data = CString::new(dir.join("data").to_string_lossy().as_ref()).unwrap();
        let cache = CString::new(dir.join("cache").to_string_lossy().as_ref()).unwrap();
        let cfg = CString::new(r#"{"deviceName":"XoFFITest"}"#).unwrap();

        let raw = MyDouyinCoreStart(data.as_ptr(), cache.as_ptr(), cfg.as_ptr());
        assert!(!raw.is_null());
        let json_str = unsafe { CStr::from_ptr(raw) }.to_string_lossy().into_owned();
        MyDouyinCoreFreeString(raw);

        let info: CoreInfo = serde_json::from_str(&json_str).unwrap();
        assert!(info.error.is_empty(), "unexpected error: {}", info.error);
        assert!(info.api_base_url.starts_with("http://127.0.0.1:"));
        assert_eq!(info.engine.as_deref(), Some("xo-rust"));

        MyDouyinCoreTrim(1);
        MyDouyinCoreSuspend();

        let resumed_ptr = MyDouyinCoreResume();
        let resumed_str = unsafe { CStr::from_ptr(resumed_ptr) }
            .to_string_lossy()
            .into_owned();
        MyDouyinCoreFreeString(resumed_ptr);
        let resumed: CoreInfo = serde_json::from_str(&resumed_str).unwrap();
        assert_eq!(resumed.api_base_url, info.api_base_url);

        let q = CString::new("device_platform=webapp&aid=6383").unwrap();
        let b = CString::new("").unwrap();
        let ua = CString::new("Mozilla/5.0 Chrome/134.0.0.0").unwrap();
        let sig_ptr = XoCoreSignDouyin(q.as_ptr(), b.as_ptr(), ua.as_ptr());
        let sig = unsafe { CStr::from_ptr(sig_ptr) }.to_string_lossy().into_owned();
        XoCoreFreeString(sig_ptr);
        assert!(sig.len() > 100);

        let wbi_params = CString::new(r#"{"foo":"114","bar":"514","baz":"1919810"}"#).unwrap();
        let wbi_mixin = CString::new("ea1db124af3c7062474693fa704f4ff8").unwrap();
        let rid_ptr = XoCoreSignBiliWbi(wbi_params.as_ptr(), wbi_mixin.as_ptr(), 1702204169);
        let rid = unsafe { CStr::from_ptr(rid_ptr) }.to_string_lossy().into_owned();
        XoCoreFreeString(rid_ptr);
        assert_eq!(rid.len(), 32);

        MyDouyinCoreStop();
        let _ = fs::remove_dir_all(&dir);
    }
}
