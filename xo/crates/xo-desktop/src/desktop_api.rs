//! Desktop Shell RPC & Embedded UI Router for `xo-desktop`.
//!
//! Bridges the transparent WebView2 UI directly to in-process `xo-player` sessions,
//! DirectComposition viewport updates, Win32 window controls, native login popup,
//! 4K GPU screenshot capture, WinRT OCR, and all `xo-server` `/api/v1/*` + `/media/*` routes.

use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;

use axum::extract::State;
use axum::http::header::CONTENT_TYPE;
use axum::http::StatusCode;
use axum::response::{Html, IntoResponse, Response};
use axum::routing::{get, post};
use axum::{Json, Router};
use parking_lot::Mutex;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use tokio::sync::mpsc;
use xo_player::PlayerConfig;
use xo_protocol::Mode;
use xo_server::XoCore;

use crate::dcomp_video::{PresenterControl, VideoViewport};
use crate::legacy_import::{save_douyin_cookies, LegacyCookieEntry};

#[derive(Debug, Clone)]
pub enum WindowCommand {
    Minimize,
    ToggleMaximize,
    Close,
    StartDrag,
    ToggleFullscreen,
    SetPinned(bool),
    TogglePip,
    OpenDouyinLogin,
    OpenLocalFile(Arc<Mutex<Option<String>>>),
}

#[derive(Debug, Clone, Default, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct WindowFlags {
    pub maximized: bool,
    pub fullscreen: bool,
    pub pinned: bool,
    pub pip: bool,
}

#[derive(Debug, Clone)]
struct ActivePlaybackMeta {
    session_id: u64,
    url: String,
    playing: bool,
    muted: bool,
    loop_on: bool,
    volume: f64,
    rate: f64,
}

impl Default for ActivePlaybackMeta {
    fn default() -> Self {
        Self {
            session_id: 0,
            url: String::new(),
            playing: false,
            muted: false,
            loop_on: true,
            volume: 1.0,
            rate: 1.0,
        }
    }
}

pub struct DesktopState {
    pub core: Arc<XoCore>,
    pub presenter_ctrl: Arc<PresenterControl>,
    pub window_tx: mpsc::UnboundedSender<WindowCommand>,
    pub window_flags: Arc<Mutex<WindowFlags>>,
    pub douyin_dir: PathBuf,
    pub auth_changed: AtomicBool,
    active: Mutex<ActivePlaybackMeta>,
    preloaded: Mutex<Option<(String, u64)>>,
}

impl DesktopState {
    pub fn new(
        core: Arc<XoCore>,
        presenter_ctrl: Arc<PresenterControl>,
        window_tx: mpsc::UnboundedSender<WindowCommand>,
        window_flags: Arc<Mutex<WindowFlags>>,
        douyin_dir: PathBuf,
    ) -> Arc<Self> {
        Arc::new(Self {
            core,
            presenter_ctrl,
            window_tx,
            window_flags,
            douyin_dir,
            auth_changed: AtomicBool::new(false),
            active: Mutex::new(ActivePlaybackMeta::default()),
            preloaded: Mutex::new(None),
        })
    }

    pub fn close_all_sessions(&self) {
        let active_id = {
            let mut a = self.active.lock();
            let id = a.session_id;
            a.session_id = 0;
            a.playing = false;
            id
        };
        let pre_id = self.preloaded.lock().take().map(|(_, id)| id).unwrap_or(0);
        self.presenter_ctrl.set_active_session(0);
        if active_id != 0 {
            xo_player::session_win::close_session(active_id);
        }
        if pre_id != 0 && pre_id != active_id {
            xo_player::session_win::close_session(pre_id);
        }
    }

    pub fn on_login_cookies_captured(&self, cookies: Vec<LegacyCookieEntry>) {
        if let Ok(n) = save_douyin_cookies(&self.core.state().storage, &self.douyin_dir, &cookies) {
            if n > 0 {
                self.auth_changed.store(true, Ordering::Release);
            }
        }
    }
}

pub fn build_desktop_router(desktop: Arc<DesktopState>) -> Router {
    let core_router = xo_server::build_router(desktop.core.state().clone());

    let ui_routes = Router::new()
        .route("/", get(serve_index))
        .route("/ui/app.css", get(serve_css))
        .route("/ui/app.js", get(serve_js))
        .route("/desktop/player/open", post(handle_player_open))
        .route("/desktop/player/preload", post(handle_player_preload))
        .route("/desktop/player/control", post(handle_player_control))
        .route("/desktop/player/viewport", post(handle_player_viewport))
        .route("/desktop/player/state", get(handle_player_state))
        .route("/desktop/player/config", post(handle_player_config))
        .route("/desktop/player/screenshot", post(handle_player_screenshot))
        .route("/desktop/player/ocr", post(handle_player_ocr))
        .route("/desktop/window/action", post(handle_window_action))
        .route("/desktop/window/state", get(handle_window_state))
        .with_state(desktop);

    core_router.merge(ui_routes)
}

async fn serve_index(State(st): State<Arc<DesktopState>>) -> Html<String> {
    let info = st.core.info();
    let boot = json!({
        "token": info.token,
        "apiBase": "",
        "version": env!("CARGO_PKG_VERSION"),
        "appVersion": "0.3.70-rust",
    });
    let tpl = include_str!("ui/index.html");
    let html = tpl.replace("__XO_BOOT_JSON__", &boot.to_string());
    Html(html)
}

async fn serve_css() -> Response {
    (
        [(CONTENT_TYPE, "text/css; charset=utf-8")],
        include_str!("ui/app.css"),
    )
        .into_response()
}

async fn serve_js() -> Response {
    (
        [(CONTENT_TYPE, "application/javascript; charset=utf-8")],
        include_str!("ui/app.js"),
    )
        .into_response()
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct PlayerOpenReq {
    url: String,
    #[serde(default)]
    audio_url: String,
    #[serde(default = "default_true")]
    autoplay: bool,
    #[serde(default)]
    loop_on: bool,
    #[serde(default)]
    muted: bool,
    #[serde(default = "default_one")]
    volume: f64,
    #[serde(default = "default_one")]
    rate: f64,
}

fn default_true() -> bool {
    true
}
fn default_one() -> f64 {
    1.0
}

async fn handle_player_open(
    State(st): State<Arc<DesktopState>>,
    Json(req): Json<PlayerOpenReq>,
) -> Json<Value> {
    let url = req.url.trim().to_string();
    if url.is_empty() {
        return Json(json!({ "ok": false, "error": "empty url" }));
    }

    // Reuse preloaded session instantaneously if URL matches!
    let reused_sid = {
        let mut pre = st.preloaded.lock();
        if let Some((ref purl, _pid)) = *pre {
            if purl == &url {
                pre.take().map(|(_, id)| id)
            } else {
                None
            }
        } else {
            None
        }
    };

    let engine = st.core.state().player.clone();
    let new_sid = if let Some(sid) = reused_sid {
        sid
    } else if !req.audio_url.trim().is_empty() {
        xo_player::session_win::open_dual_session(engine, &url, req.audio_url.trim())
    } else {
        xo_player::session_win::open_session(engine, &url)
    };

    if new_sid == 0 {
        return Json(json!({ "ok": false, "error": "failed to open xo-player session" }));
    }

    xo_player::session_win::set_session_loop(new_sid, req.loop_on);
    xo_player::session_win::set_session_muted(new_sid, req.muted);
    xo_player::session_win::set_session_volume(new_sid, req.volume);
    xo_player::session_win::set_session_rate(new_sid, req.rate);
    if req.autoplay {
        xo_player::session_win::play_session(new_sid);
    } else {
        xo_player::session_win::pause_session(new_sid);
    }

    let old_sid = {
        let mut a = st.active.lock();
        let prev = a.session_id;
        *a = ActivePlaybackMeta {
            session_id: new_sid,
            url: url.clone(),
            playing: req.autoplay,
            muted: req.muted,
            loop_on: req.loop_on,
            volume: req.volume,
            rate: req.rate,
        };
        prev
    };

    st.presenter_ctrl.set_active_session(new_sid);
    if old_sid != 0 && old_sid != new_sid {
        xo_player::session_win::close_session(old_sid);
    }

    Json(json!({ "ok": true, "sessionId": new_sid, "reusedPreload": reused_sid.is_some() }))
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct PlayerPreloadReq {
    url: String,
}

async fn handle_player_preload(
    State(st): State<Arc<DesktopState>>,
    Json(req): Json<PlayerPreloadReq>,
) -> Json<Value> {
    let url = req.url.trim().to_string();
    if url.is_empty() {
        return Json(json!({ "ok": false }));
    }
    if st.active.lock().url == url {
        return Json(json!({ "ok": true, "skipped": true }));
    }
    let old_pre = {
        let pre = st.preloaded.lock();
        if let Some((ref purl, _)) = *pre {
            if purl == &url {
                return Json(json!({ "ok": true, "alreadyPreloaded": true }));
            }
        }
        drop(pre);
        st.preloaded.lock().take().map(|(_, id)| id)
    };
    if let Some(old_id) = old_pre {
        xo_player::session_win::close_session(old_id);
    }

    let sid = xo_player::session_win::open_session(st.core.state().player.clone(), &url);
    if sid != 0 {
        xo_player::session_win::pause_session(sid);
        xo_player::session_win::set_session_muted(sid, true);
        *st.preloaded.lock() = Some((url, sid));
    }
    Json(json!({ "ok": sid != 0, "sessionId": sid }))
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct PlayerControlReq {
    action: String,
    #[serde(default)]
    value: f64,
    #[serde(default)]
    flag: bool,
}

async fn handle_player_control(
    State(st): State<Arc<DesktopState>>,
    Json(req): Json<PlayerControlReq>,
) -> Json<Value> {
    let mut a = st.active.lock();
    let sid = a.session_id;
    match req.action.as_str() {
        "play" => {
            a.playing = true;
            if sid != 0 {
                xo_player::session_win::play_session(sid);
            }
        }
        "pause" => {
            a.playing = false;
            if sid != 0 {
                xo_player::session_win::pause_session(sid);
            }
        }
        "toggle" => {
            a.playing = !a.playing;
            if sid != 0 {
                if a.playing {
                    xo_player::session_win::play_session(sid);
                } else {
                    xo_player::session_win::pause_session(sid);
                }
            }
        }
        "seek" => {
            if sid != 0 {
                xo_player::session_win::seek_session(sid, (req.value.max(0.0) * 1_000_000.0) as i64);
            }
        }
        "rate" => {
            let r = req.value.clamp(0.25, 4.0);
            a.rate = r;
            if sid != 0 {
                xo_player::session_win::set_session_rate(sid, r);
            }
        }
        "volume" => {
            let v = req.value.clamp(0.0, 4.0);
            a.volume = v;
            if sid != 0 {
                xo_player::session_win::set_session_volume(sid, v);
            }
        }
        "muted" => {
            a.muted = req.flag;
            if sid != 0 {
                xo_player::session_win::set_session_muted(sid, req.flag);
            }
        }
        "loop" => {
            a.loop_on = req.flag;
            if sid != 0 {
                xo_player::session_win::set_session_loop(sid, req.flag);
            }
        }
        "close" => {
            a.session_id = 0;
            a.playing = false;
            st.presenter_ctrl.set_active_session(0);
            if sid != 0 {
                xo_player::session_win::close_session(sid);
            }
        }
        _ => {}
    }
    Json(json!({ "ok": true, "playing": a.playing, "muted": a.muted, "volume": a.volume, "rate": a.rate, "loopOn": a.loop_on }))
}

async fn handle_player_viewport(
    State(st): State<Arc<DesktopState>>,
    Json(vp): Json<VideoViewport>,
) -> Json<Value> {
    st.presenter_ctrl.set_viewport(vp);
    Json(json!({ "ok": true }))
}

async fn handle_player_state(State(st): State<Arc<DesktopState>>) -> Json<Value> {
    let meta = st.active.lock().clone();
    let cfg = st.core.state().player.current_config();
    if meta.session_id == 0 {
        return Json(json!({
            "active": false,
            "state": 0,
            "width": 0,
            "height": 0,
            "durationSec": 0.0,
            "positionSec": 0.0,
            "fps": 0,
            "frameSeq": 0,
            "playing": false,
            "muted": meta.muted,
            "volume": meta.volume,
            "rate": meta.rate,
            "loopOn": meta.loop_on,
            "error": "",
            "config": cfg,
        }));
    }
    let pkt = xo_player::session_win::poll_session(meta.session_id);
    let err = xo_player::session_win::session_error(meta.session_id);
    let (state, w, h, dur_us, pos_us, iv_us, seq) = match pkt {
        Some(p) => (
            p.state,
            p.width,
            p.height,
            p.duration_us,
            p.position_us,
            p.interval_us,
            p.frame_seq,
        ),
        None => (0, 0, 0, 0, 0, 16_667, 0),
    };
    let fps = if iv_us > 0 {
        (1_000_000.0 / (iv_us as f64)).round() as u32
    } else {
        30
    };
    let long_e = w.max(h);
    let res_tag = if long_e >= 3600 {
        "4K"
    } else if long_e >= 2400 {
        "2K"
    } else if long_e >= 1800 {
        "1080P"
    } else if long_e >= 1200 {
        "720P"
    } else if long_e > 0 {
        "540P"
    } else {
        ""
    };
    Json(json!({
        "active": true,
        "sessionId": meta.session_id,
        "state": state,
        "width": w,
        "height": h,
        "resTag": res_tag,
        "durationSec": (dur_us.max(0) as f64) / 1_000_000.0,
        "positionSec": (pos_us.max(0) as f64) / 1_000_000.0,
        "fps": fps,
        "frameSeq": seq,
        "playing": meta.playing,
        "muted": meta.muted,
        "volume": meta.volume,
        "rate": meta.rate,
        "loopOn": meta.loop_on,
        "error": err,
        "config": cfg,
    }))
}

async fn handle_player_config(
    State(st): State<Arc<DesktopState>>,
    Json(cfg): Json<PlayerConfig>,
) -> Json<Value> {
    let saved = st.core.state().player.update_config(cfg);
    Json(json!({ "ok": true, "config": saved }))
}

async fn handle_player_screenshot(State(st): State<Arc<DesktopState>>) -> Json<Value> {
    let sid = st.active.lock().session_id;
    if sid == 0 {
        return Json(json!({ "ok": false, "error": "当前无正在播放的视频" }));
    }
    let mut buf = vec![0u8; 3840 * 2160 * 4];
    let Some((w, h, n)) = xo_player::session_win::readback_session(sid, &mut buf) else {
        return Json(json!({ "ok": false, "error": "读取视频帧失败" }));
    };
    buf.truncate(n);
    let png = encode_rgba_png(w, h, &buf);
    let dir = std::env::var("USERPROFILE")
        .map(|p| PathBuf::from(p).join("Pictures").join("XoDouyin"))
        .unwrap_or_else(|_| st.douyin_dir.join("screenshots"));
    let _ = std::fs::create_dir_all(&dir);
    let filename = format!(
        "XoDouyin_{}_{}x{}.png",
        chrono::Local::now().format("%Y%m%d_%H%M%S"),
        w,
        h
    );
    let out_path = dir.join(filename);
    match std::fs::write(&out_path, &png) {
        Ok(()) => Json(json!({
            "ok": true,
            "path": out_path.to_string_lossy(),
            "width": w,
            "height": h
        })),
        Err(e) => Json(json!({ "ok": false, "error": format!("保存截图失败: {e}") })),
    }
}

async fn handle_player_ocr(State(st): State<Arc<DesktopState>>) -> Json<Value> {
    let sid = st.active.lock().session_id;
    if sid == 0 {
        return Json(json!({ "ok": false, "error": "当前无正在播放的视频" }));
    }
    let mut buf = vec![0u8; 3840 * 2160 * 4];
    let Some((w, h, n)) = xo_player::session_win::readback_session(sid, &mut buf) else {
        return Json(json!({ "ok": false, "error": "读取画面失败" }));
    };
    buf.truncate(n);
    match xo_player::win_ocr::recognize_rgba8(w, h, &buf) {
        Ok(res) => Json(json!({ "ok": true, "text": res.text, "lines": res.lines, "language": res.language })),
        Err(e) => Json(json!({ "ok": false, "error": e })),
    }
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct WindowActionReq {
    action: String,
    #[serde(default)]
    flag: bool,
}

async fn handle_window_action(
    State(st): State<Arc<DesktopState>>,
    Json(req): Json<WindowActionReq>,
) -> Response {
    match req.action.as_str() {
        "minimize" => {
            let _ = st.window_tx.send(WindowCommand::Minimize);
        }
        "maximize" => {
            let _ = st.window_tx.send(WindowCommand::ToggleMaximize);
        }
        "close" => {
            let _ = st.window_tx.send(WindowCommand::Close);
        }
        "drag" => {
            let _ = st.window_tx.send(WindowCommand::StartDrag);
        }
        "fullscreen" => {
            let _ = st.window_tx.send(WindowCommand::ToggleFullscreen);
        }
        "pin" => {
            let _ = st.window_tx.send(WindowCommand::SetPinned(req.flag));
        }
        "pip" => {
            let _ = st.window_tx.send(WindowCommand::TogglePip);
        }
        "login_douyin" => {
            let _ = st.window_tx.send(WindowCommand::OpenDouyinLogin);
        }
        "open_local_file" => {
            let slot = Arc::new(Mutex::new(None));
            let _ = st.window_tx.send(WindowCommand::OpenLocalFile(slot.clone()));
            for _ in 0..300 {
                if let Some(path) = slot.lock().take() {
                    return Json(json!({ "ok": true, "path": path })).into_response();
                }
                tokio::time::sleep(std::time::Duration::from_millis(50)).await;
            }
            return Json(json!({ "ok": false, "path": "" })).into_response();
        }
        _ => return (StatusCode::BAD_REQUEST, Json(json!({ "ok": false }))).into_response(),
    }
    Json(json!({ "ok": true })).into_response()
}

async fn handle_window_state(State(st): State<Arc<DesktopState>>) -> Json<Value> {
    let flags = st.window_flags.lock().clone();
    let sess = st.core.state().storage.vault.get(&Mode::Douyin);
    let logged_in = sess
        .as_ref()
        .is_some_and(|s| !s.cookie_header.trim().is_empty());
    let account_name = sess
        .as_ref()
        .map(|s| s.account.clone())
        .unwrap_or_default();
    let auth_changed = st.auth_changed.swap(false, Ordering::AcqRel);
    Json(json!({
        "maximized": flags.maximized,
        "fullscreen": flags.fullscreen,
        "pinned": flags.pinned,
        "pip": flags.pip,
        "loggedIn": logged_in,
        "accountName": account_name,
        "authChanged": auth_changed,
    }))
}

/// Minimal zero-dependency pure-Rust PNG encoder for 4K RGBA8 frames.
fn encode_rgba_png(w: u32, h: u32, rgba: &[u8]) -> Vec<u8> {
    use flate2::write::ZlibEncoder;
    use flate2::Compression;
    use std::io::Write;

    let mut out = Vec::with_capacity(rgba.len() / 2);
    out.extend_from_slice(&[137, 80, 78, 71, 13, 10, 26, 10]);

    let mut ihdr = Vec::with_capacity(13);
    ihdr.extend_from_slice(&w.to_be_bytes());
    ihdr.extend_from_slice(&h.to_be_bytes());
    ihdr.push(8); // bit depth
    ihdr.push(6); // RGBA
    ihdr.push(0);
    ihdr.push(0);
    ihdr.push(0);
    write_png_chunk(&mut out, b"IHDR", &ihdr);

    let row_bytes = (w as usize) * 4;
    let mut enc = ZlibEncoder::new(Vec::new(), Compression::fast());
    for y in 0..(h as usize) {
        let _ = enc.write_all(&[0u8]); // filter type None
        let start = y * row_bytes;
        let end = (start + row_bytes).min(rgba.len());
        if start < end {
            let _ = enc.write_all(&rgba[start..end]);
        }
    }
    let idat = enc.finish().unwrap_or_default();
    write_png_chunk(&mut out, b"IDAT", &idat);
    write_png_chunk(&mut out, b"IEND", &[]);
    out
}

fn write_png_chunk(out: &mut Vec<u8>, kind: &[u8; 4], data: &[u8]) {
    out.extend_from_slice(&(data.len() as u32).to_be_bytes());
    out.extend_from_slice(kind);
    out.extend_from_slice(data);
    let mut crc: u32 = 0xFFFF_FFFF;
    for &b in kind.iter().chain(data.iter()) {
        crc ^= b as u32;
        for _ in 0..8 {
            crc = if (crc & 1) != 0 {
                (crc >> 1) ^ 0xEDB8_8320
            } else {
                crc >> 1
            };
        }
    }
    out.extend_from_slice(&(!crc).to_be_bytes());
}
