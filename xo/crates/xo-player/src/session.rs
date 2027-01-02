//! Cross-platform session manager and C-ABI frame packet layout for `xo-player`.
//!
//! On Windows, delegates to `session_win` (Media Foundation hardware decode +
//! D3D11 10/14-Tap 4K Super-Resolution HLSL pass into a 3-slot NT-handle shared
//! BGRA texture ring + WASAPI 10-band EQ / WSOLA tempo audio render + Audio-Master
//! A/V Sync clock). On non-Windows targets, provides safe no-op stubs so Linux /
//! macOS / iOS CI builds stay 100% green.

use std::sync::Arc;

#[cfg(not(target_os = "windows"))]
use crate::LivePlayerDiagnostics;
use crate::XoPlayerEngine;

/// Flat C-ABI frame snapshot returned by `XoPlayerSessionPoll` (zero JSON, zero allocations).
#[repr(C)]
#[derive(Debug, Clone, Copy, Default)]
pub struct XoFramePacket {
    /// 0=Loading, 1=Ready, 2=Buffering, 3=Ended, 4=Failed
    pub state: u32,
    pub width: u32,
    pub height: u32,
    pub duration_us: i64,
    pub position_us: i64,
    pub interval_us: i64,
    /// Shared D3D11 NT texture HANDLE (protected by IDXGIKeyedMutex key 0).
    pub nt_handle: usize,
    /// Monotonically unique ID per created shared texture so the host GPU renderer caches it once.
    pub native_id: u64,
    /// Increments every time a new decoded+upscaled video frame is published to the ring.
    pub frame_seq: u64,
}

#[cfg(target_os = "windows")]
pub use crate::session_win::{
    active_session_count, close_session, live_telemetry_snapshot, open_dual_session,
    open_memory_session, open_session, pause_session, play_session, poll_session,
    readback_session, seek_session, session_error, set_session_loop, set_session_muted,
    set_session_rate, set_session_volume, set_smart_warp, set_sr_live, total_frames_rendered,
    wait_session,
};

#[cfg(not(target_os = "windows"))]
pub fn open_session(_engine: Arc<XoPlayerEngine>, _url: &str) -> u64 {
    0
}
#[cfg(not(target_os = "windows"))]
pub fn open_dual_session(_engine: Arc<XoPlayerEngine>, _video_url: &str, _audio_url: &str) -> u64 {
    0
}
#[cfg(not(target_os = "windows"))]
pub fn open_memory_session(_engine: Arc<XoPlayerEngine>, _data: Vec<u8>) -> u64 {
    0
}
#[cfg(not(target_os = "windows"))]
pub fn close_session(_id: u64) {}
#[cfg(not(target_os = "windows"))]
pub fn play_session(_id: u64) {}
#[cfg(not(target_os = "windows"))]
pub fn pause_session(_id: u64) {}
#[cfg(not(target_os = "windows"))]
pub fn seek_session(_id: u64, _pos_us: i64) {}
#[cfg(not(target_os = "windows"))]
pub fn set_session_rate(_id: u64, _rate: f64) {}
#[cfg(not(target_os = "windows"))]
pub fn set_session_volume(_id: u64, _vol: f64) {}
#[cfg(not(target_os = "windows"))]
pub fn set_session_muted(_id: u64, _muted: bool) {}
#[cfg(not(target_os = "windows"))]
pub fn set_session_loop(_id: u64, _loop_on: bool) {}
#[cfg(not(target_os = "windows"))]
pub fn set_smart_warp(_wx_milli: u32, _wy_milli: u32) {}
#[cfg(not(target_os = "windows"))]
pub fn set_sr_live(_m: u32, _s: u32, _c: u32, _sp: u32, _t: u32, _u2k: u32) {}
#[cfg(not(target_os = "windows"))]
pub fn poll_session(_id: u64) -> Option<XoFramePacket> {
    None
}
#[cfg(not(target_os = "windows"))]
pub fn wait_session(
    _id: u64,
    _last_seq: u64,
    _last_state: u32,
    _timeout_ms: u32,
) -> Option<XoFramePacket> {
    None
}
#[cfg(not(target_os = "windows"))]
pub fn live_telemetry_snapshot() -> LivePlayerDiagnostics {
    LivePlayerDiagnostics::default()
}
#[cfg(not(target_os = "windows"))]
pub fn readback_session(_id: u64, _dst: &mut [u8]) -> Option<(u32, u32, usize)> {
    None
}
#[cfg(not(target_os = "windows"))]
pub fn session_error(_id: u64) -> String {
    String::new()
}
#[cfg(not(target_os = "windows"))]
pub fn active_session_count() -> usize {
    0
}
#[cfg(not(target_os = "windows"))]
pub fn total_frames_rendered() -> u64 {
    0
}

#[allow(dead_code)]
pub fn _keep_engine_import(_: &Arc<XoPlayerEngine>) {}
