//! `xo-player` — Self-developed Rust Desktop Audio/Video Player Engine (Route A Experimental).
//!
//! Integrates 6 native subsystems behind a single unified `XoPlayerEngine`:
//! 1. **Media Foundation Hardware Decode** (`win_mf`, `windows-rs` DXVA/D3D11VA)
//! 2. **D3D11 10-Tap & 14-Tap 4K Super-Resolution HLSL Shaders** (`sr_shader`, `windows-rs` `D3DCompile`)
//! 3. **WASAPI Low-Latency Audio + 10-Band ISO EQ + WSOLA Pitch-Preserving Tempo** (`win_wasapi` + `dsp`)
//! 4. **CENC AES-128-CTR / DASH fMP4 / FLV / MPEG-TS Streaming Remuxer** (`remux`)
//! 5. **Smooth-Compatible Windows SMTC with HD PNG Brand Logo** (`win_smtc`, `windows-rs`)
//! 6. **Zero-AI Native WinRT Hard-Subtitle OCR** (`win_ocr`, `windows-rs`)

pub mod dsp;
pub mod remux;
pub mod session;
#[cfg(target_os = "windows")]
pub mod session_win;
pub mod sr_shader;
pub mod stream_source;
#[cfg(target_os = "windows")]
pub mod win_bytestream;
pub mod win_mf;
pub mod win_ocr;
pub mod win_smtc;
pub mod win_wasapi;

use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::Arc;

use base64::Engine;
use parking_lot::{Mutex, RwLock};
use serde::{Deserialize, Serialize};

use crate::dsp::{AudioDspChain, EqConfig};
use crate::sr_shader::{probe_d3d11_super_res, D3d11SrProbe, SuperResConfig};
use crate::win_mf::{probe_media_foundation, MfProbe};
use crate::win_ocr::{probe_winrt_ocr, recognize_rgba8, OcrProbe, OcrRecognizeRequest, OcrRecognizeResult};
use crate::win_smtc::{probe_smtc, push_smtc_update, SmtcProbe, SmtcUpdateRequest};
use crate::win_wasapi::{probe_wasapi_audio, WasapiProbe};

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PlayerConfig {
    #[serde(default)]
    pub experimental_enabled: bool,
    #[serde(default)]
    pub super_res: SuperResConfig,
    #[serde(default)]
    pub eq: EqConfig,
    #[serde(default = "default_tempo")]
    pub tempo: f64,
    #[serde(default = "default_volume")]
    pub volume: f32,
    #[serde(default)]
    pub loudness_norm: bool,
    #[serde(default = "default_smtc_mode")]
    pub smtc_artwork_mode: String,
}

fn default_tempo() -> f64 {
    1.0
}
fn default_volume() -> f32 {
    1.0
}
fn default_smtc_mode() -> String {
    "logo".into()
}

impl Default for PlayerConfig {
    fn default() -> Self {
        Self {
            experimental_enabled: true,
            super_res: SuperResConfig::default(),
            eq: EqConfig::default(),
            tempo: 1.0,
            volume: 1.0,
            loudness_norm: false,
            smtc_artwork_mode: default_smtc_mode(),
        }
    }
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PlayerCapabilities {
    pub backend: String,
    pub mf: MfProbe,
    pub d3d11_sr: D3d11SrProbe,
    pub wasapi: WasapiProbe,
    pub smtc: SmtcProbe,
    pub ocr: OcrProbe,
    pub remux_formats: Vec<String>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct LivePlayerDiagnostics {
    pub render_fps: f32,
    pub dropped_frames: u64,
    pub decode_mode: String,
    pub sr_pipeline: String,
    pub resolution: String,
    pub gpu_render_us: u32,
    pub av_sync_ms: f32,
    pub live_buffer_kb: u32,
    pub live_catchup_rate: f32,
    pub video_queue_depth: u32,
    pub loudness_gain_db: f32,
    pub async_decode_active: bool,
    pub event_wake_active: bool,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PlayerTelemetry {
    pub smtc_updates: u64,
    pub ocr_calls: u64,
    pub dsp_frames_processed: u64,
    pub remux_packets_processed: u64,
    pub active_sessions: usize,
    pub frames_rendered: u64,
    #[serde(default)]
    pub live: LivePlayerDiagnostics,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PlayerStatus {
    pub experimental_enabled: bool,
    pub config: PlayerConfig,
    pub capabilities: PlayerCapabilities,
    pub telemetry: PlayerTelemetry,
}

/// Process-wide native Rust player engine embedded inside `xo-server` & `xo-ffi`.
pub struct XoPlayerEngine {
    enabled: AtomicBool,
    config: RwLock<PlayerConfig>,
    caps: RwLock<Option<PlayerCapabilities>>,
    dsp: Mutex<AudioDspChain>,
    smtc_updates: AtomicU64,
    ocr_calls: AtomicU64,
    dsp_frames: AtomicU64,
    remux_packets: AtomicU64,
}

impl XoPlayerEngine {
    pub fn new() -> Arc<Self> {
        #[cfg(target_os = "windows")]
        session_win::prewarm();
        Arc::new(Self {
            enabled: AtomicBool::new(true),
            config: RwLock::new(PlayerConfig::default()),
            caps: RwLock::new(None),
            dsp: Mutex::new(AudioDspChain::new(48_000, 2)),
            smtc_updates: AtomicU64::new(0),
            ocr_calls: AtomicU64::new(0),
            dsp_frames: AtomicU64::new(0),
            remux_packets: AtomicU64::new(0),
        })
    }

    pub fn is_enabled(&self) -> bool {
        self.enabled.load(Ordering::Relaxed)
    }

    pub fn set_enabled(&self, on: bool) {
        self.enabled.store(on, Ordering::Relaxed);
        self.config.write().experimental_enabled = on;
    }

    pub fn backend_label(&self) -> String {
        if self.is_enabled() {
            "xo-player-rust 0.9.0 (SharedD3D11+AsyncDecode+EventWake+14Tap4K+HDR10+E-FLV+AutoLevel)".into()
        } else {
            "standby".into()
        }
    }

    /// Probes all native Windows hardware backends lazily and caches the capability report.
    pub fn probe_capabilities(&self) -> PlayerCapabilities {
        if let Some(cached) = self.caps.read().clone() {
            return cached;
        }
        let fresh = PlayerCapabilities {
            backend: if cfg!(target_os = "windows") {
                "windows-rs (MF + D3D11 + WASAPI + SMTC + WinRT OCR)".into()
            } else {
                "cross-platform (pure-Rust DSP + Remuxer)".into()
            },
            mf: probe_media_foundation(),
            d3d11_sr: probe_d3d11_super_res(),
            wasapi: probe_wasapi_audio(),
            smtc: probe_smtc(),
            ocr: probe_winrt_ocr(),
            remux_formats: vec![
                "cenc".into(),
                "dash-fmp4".into(),
                "dual-dash".into(),
                "hls-m3u8".into(),
                "flv-live".into(),
                "mpeg-ts".into(),
            ],
        };
        *self.caps.write() = Some(fresh.clone());
        fresh
    }

    pub fn status(&self) -> PlayerStatus {
        let caps = self.probe_capabilities();
        let cfg = self.config.read().clone();
        PlayerStatus {
            experimental_enabled: self.is_enabled(),
            config: cfg,
            capabilities: caps,
            telemetry: PlayerTelemetry {
                smtc_updates: self.smtc_updates.load(Ordering::Relaxed),
                ocr_calls: self.ocr_calls.load(Ordering::Relaxed),
                dsp_frames_processed: self.dsp_frames.load(Ordering::Relaxed),
                remux_packets_processed: self.remux_packets.load(Ordering::Relaxed),
                active_sessions: session::active_session_count(),
                frames_rendered: session::total_frames_rendered(),
                live: session::live_telemetry_snapshot(),
            },
        }
    }

    /// Lightweight config read for the real-time decode/render loop (avoids cloning capabilities/telemetry).
    pub fn current_config(&self) -> PlayerConfig {
        self.config.read().clone()
    }

    pub fn update_config(&self, mut next: PlayerConfig) -> PlayerConfig {
        next.tempo = next.tempo.clamp(0.25, 4.0);
        next.volume = next.volume.clamp(0.0, 4.0);
        next.super_res.sharpness = next.super_res.sharpness.clamp(0.0, 1.0);
        self.enabled
            .store(next.experimental_enabled, Ordering::Relaxed);

        {
            let mut dsp = self.dsp.lock();
            dsp.eq.set_config(next.eq.clone());
            dsp.tempo.set_tempo(next.tempo);
            dsp.loudness.enabled = next.loudness_norm;
            dsp.volume = next.volume;
        }
        *self.config.write() = next.clone();
        next
    }

    /// Processes interleaved `f32` stereo PCM through the active Rust 10-band EQ + WSOLA tempo chain.
    pub fn process_audio_pcm(&self, interleaved: &[f32]) -> Vec<f32> {
        let out = self.dsp.lock().process(interleaved);
        self.dsp_frames
            .fetch_add((out.len() / 2) as u64, Ordering::Relaxed);
        out
    }

    pub fn record_remux_packets(&self, n: u64) {
        self.remux_packets.fetch_add(n, Ordering::Relaxed);
    }

    /// Pushes Smooth-compatible Windows SMTC now-playing metadata + PNG artwork.
    pub fn push_smtc(&self, req: &SmtcUpdateRequest) -> Result<(), String> {
        push_smtc_update(req)?;
        self.smtc_updates.fetch_add(1, Ordering::Relaxed);
        Ok(())
    }

    /// Runs zero-AI native WinRT OCR over a base64-encoded RGBA8 subtitle band frame.
    pub fn run_ocr(&self, req: &OcrRecognizeRequest) -> Result<OcrRecognizeResult, String> {
        let rgba = base64::engine::general_purpose::STANDARD
            .decode(req.rgba_base64.trim())
            .map_err(|e| format!("invalid rgbaBase64: {e}"))?;
        let res = recognize_rgba8(req.width, req.height, &rgba)?;
        self.ocr_calls.fetch_add(1, Ordering::Relaxed);
        Ok(res)
    }
}

impl Default for XoPlayerEngine {
    fn default() -> Self {
        Arc::try_unwrap(Self::new()).ok().unwrap()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn xo_player_engine_toggle_config_and_probe_work() {
        let engine = XoPlayerEngine::new();
        assert!(engine.is_enabled());

        let mut cfg = PlayerConfig::default();
        cfg.experimental_enabled = true;
        cfg.tempo = 1.5;
        cfg.eq = dsp::preset_by_id("harman").unwrap();
        let saved = engine.update_config(cfg);
        assert!(engine.is_enabled());
        assert_eq!(saved.tempo, 1.5);
        assert_eq!(saved.eq.preset, "harman");

        let st = engine.status();
        assert!(st.experimental_enabled);
        assert_eq!(st.capabilities.remux_formats.len(), 6);
        #[cfg(target_os = "windows")]
        {
            assert!(st.capabilities.d3d11_sr.ready, "expected D3D11 10/14-Tap SR ready on Windows");
            assert!(st.capabilities.mf.ready, "expected Media Foundation ready on Windows");
        }
    }
}
