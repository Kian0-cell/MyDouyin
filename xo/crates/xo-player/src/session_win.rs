//! Real-Time Windows Native Video Decode + D3D11 10/14-Tap 4K Super-Resolution +
//! WASAPI Audio Render + Audio-Master A/V Sync Playback Loop (`windows-rs`).
//!
//! Architecture:
//! - Each session spawns a dedicated hardware D3D11 device + 3-slot shared BGRA
//!   texture ring (`D3D11_RESOURCE_MISC_SHARED_NTHANDLE | KEYEDMUTEX`).
//! - Decodes video (DXVA2/D3D11VA hardware `IMFSourceReader` -> `MFVideoFormat_RGB32`)
//!   and audio (`MFAudioFormat_Float` stereo PCM resampled directly to WASAPI mix rate).
//! - Runs our 10-Tap / 14-Tap 4K Super-Resolution HLSL `ps_5_0` pixel shader on every
//!   decoded frame straight into the next shared ring texture (keyed mutex key 0),
//!   delivering zero-copy NT `HANDLE` textures directly to the host window GPU renderer.
//! - Feeds stereo `f32` PCM through pure-Rust `AudioDspChain` (10-band ISO EQ + WSOLA
//!   pitch-preserving tempo + soft limiter) into WASAPI `IAudioRenderClient`, driving
//!   an Audio-Master A/V Sync clock with smooth catch-up, pause/resume, loop, and <50ms Seek.

#![cfg(target_os = "windows")]

use std::collections::{BTreeMap, VecDeque};
use std::ffi::c_void;
use std::sync::atomic::{AtomicBool, AtomicI64, AtomicU32, AtomicU64, Ordering};
use std::sync::{Arc, OnceLock};
use std::thread::JoinHandle;
use std::time::{Duration, Instant};

use parking_lot::{Condvar, Mutex};
use windows::core::{Interface, HSTRING, PROPVARIANT};
use windows::Win32::Foundation::{CloseHandle, HANDLE};
use windows::Win32::Graphics::Direct3D::Fxc::D3DCompile;
use windows::Win32::Graphics::Direct3D::{
    D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST, D3D_DRIVER_TYPE_HARDWARE, D3D_DRIVER_TYPE_WARP,
    D3D_FEATURE_LEVEL_11_0, D3D_FEATURE_LEVEL_11_1,
};
use windows::Win32::Graphics::Direct3D11::{
    D3D11CreateDevice, ID3D11Buffer, ID3D11Device, ID3D11DeviceContext, ID3D11Multithread,
    ID3D11PixelShader, ID3D11RenderTargetView, ID3D11SamplerState, ID3D11ShaderResourceView,
    ID3D11Texture2D, ID3D11VertexShader, D3D11_BIND_CONSTANT_BUFFER, D3D11_BIND_RENDER_TARGET,
    D3D11_BIND_SHADER_RESOURCE, D3D11_BOX, D3D11_BUFFER_DESC, D3D11_COMPARISON_NEVER,
    D3D11_CPU_ACCESS_READ, D3D11_CREATE_DEVICE_BGRA_SUPPORT, D3D11_CREATE_DEVICE_VIDEO_SUPPORT,
    D3D11_FILTER_MIN_MAG_MIP_LINEAR, D3D11_MAPPED_SUBRESOURCE, D3D11_MAP_READ,
    D3D11_RESOURCE_MISC_SHARED_KEYEDMUTEX, D3D11_RESOURCE_MISC_SHARED_NTHANDLE,
    D3D11_SAMPLER_DESC, D3D11_SDK_VERSION, D3D11_SHADER_RESOURCE_VIEW_DESC,
    D3D11_SHADER_RESOURCE_VIEW_DESC_0, D3D11_TEX2D_SRV, D3D11_TEXTURE2D_DESC,
    D3D11_TEXTURE_ADDRESS_CLAMP, D3D11_USAGE_DEFAULT, D3D11_USAGE_STAGING, D3D11_VIEWPORT,
};
use windows::Win32::Graphics::Direct3D::D3D11_SRV_DIMENSION_TEXTURE2D;
use windows::Win32::Graphics::Dxgi::Common::{
    DXGI_FORMAT, DXGI_FORMAT_B8G8R8A8_UNORM, DXGI_FORMAT_B8G8R8X8_UNORM, DXGI_FORMAT_NV12,
    DXGI_FORMAT_P010, DXGI_FORMAT_R16G16_UNORM, DXGI_FORMAT_R16_UNORM, DXGI_FORMAT_R8G8B8A8_UNORM,
    DXGI_FORMAT_R8G8_UNORM, DXGI_FORMAT_R8_UNORM, DXGI_SAMPLE_DESC,
};
use windows::Win32::Graphics::Dxgi::{
    IDXGIKeyedMutex, IDXGIResource1, DXGI_SHARED_RESOURCE_READ, DXGI_SHARED_RESOURCE_WRITE,
};
use windows::Win32::Media::Audio::{
    eMultimedia, eRender, IAudioClient, IAudioRenderClient, IMMDeviceEnumerator,
    MMDeviceEnumerator, AUDCLNT_E_DEVICE_INVALIDATED, AUDCLNT_E_SERVICE_NOT_RUNNING,
    AUDCLNT_SHAREMODE_SHARED,
};
use windows::Win32::Media::MediaFoundation::{
    IMF2DBuffer, IMFDXGIBuffer, IMFSample, IMFSourceReader, MFCreateAttributes,
    MFCreateDXGIDeviceManager, MFCreateMediaType, MFCreateSourceReaderFromByteStream,
    MFCreateSourceReaderFromURL, MFStartup, MFAudioFormat_Float, MFMediaType_Audio,
    MFMediaType_Video, MFSTARTUP_FULL, MFVideoFormat_ARGB32, MFVideoFormat_NV12,
    MFVideoFormat_P010, MFVideoFormat_RGB32, MF_MT_AUDIO_NUM_CHANNELS,
    MF_MT_AUDIO_SAMPLES_PER_SECOND,
    MF_MT_DEFAULT_STRIDE, MF_MT_FRAME_RATE, MF_MT_FRAME_SIZE, MF_MT_MAJOR_TYPE,
    MF_MT_MINIMUM_DISPLAY_APERTURE, MF_MT_SUBTYPE, MF_MT_TRANSFER_FUNCTION,
    MF_MT_VIDEO_NOMINAL_RANGE, MF_MT_YUV_MATRIX, MF_PD_DURATION,
    MF_READWRITE_ENABLE_HARDWARE_TRANSFORMS, MF_SOURCE_READER_ALL_STREAMS,
    MF_SOURCE_READER_D3D_MANAGER, MF_SOURCE_READER_ENABLE_ADVANCED_VIDEO_PROCESSING,
    MF_SOURCE_READER_ENABLE_VIDEO_PROCESSING, MF_SOURCE_READER_FIRST_AUDIO_STREAM,
    MF_SOURCE_READER_FIRST_VIDEO_STREAM, MF_SOURCE_READER_MEDIASOURCE,
    MF_SOURCE_READERF_CURRENTMEDIATYPECHANGED, MF_SOURCE_READERF_ENDOFSTREAM, MF_VERSION,
};
use windows::Win32::System::Com::{
    CoCreateInstance, CoInitializeEx, CoTaskMemFree, CLSCTX_ALL, COINIT_MULTITHREADED,
};

use crate::dsp::AudioDspChain;
use crate::session::XoFramePacket;
use crate::sr_shader::{SrMode, HLSL_SR_10TAP_PS, HLSL_SR_14TAP_PS, HLSL_SR_4K_RCAS_PS};
use crate::stream_source::{resolve_stream_source, MemoryByteSource, XoByteSource};
use crate::win_bytestream::XoComByteStream;
use crate::{LivePlayerDiagnostics, XoPlayerEngine};

const RING_SLOTS: usize = 3;

const STATE_LOADING: u32 = 0;
const STATE_READY: u32 = 1;
const STATE_ENDED: u32 = 3;
const STATE_FAILED: u32 = 4;

const HLSL_FULLSCREEN_VS: &str = r#"
struct VSOut {
    float4 pos : SV_POSITION;
    float2 uv  : TEXCOORD0;
};
VSOut VSMain(uint vid : SV_VertexID) {
    VSOut o;
    float2 p = float2((vid == 1) ? 3.0 : -1.0, (vid == 2) ? -3.0 : 1.0);
    o.pos = float4(p, 0.0, 1.0);
    o.uv  = float2(0.5 * (p.x + 1.0), 0.5 * (1.0 - p.y));
    return o;
}
"#;

const HLSL_PASSTHROUGH_PS: &str = r#"
Texture2D srcTex : register(t0);
SamplerState linSamp : register(s0);
cbuffer SrParams : register(b0) {
    float2 texelSize;
    float sharpness;
    float colorMode;
    float warpX;
    float warpY;
    float splitX;
    float _pad1;
};
struct PSIn {
    float4 pos : SV_POSITION;
    float2 uv  : TEXCOORD0;
};
float2 applySmartWarp(float2 uv, float wx, float wy) {
    if (wx > 1.001) {
        float a = clamp(wx, 1.0, 1.25);
        float x = uv.x * 2.0 - 1.0;
        uv.x = saturate((a * x + (1.0 - a) * x * x * x) * 0.5 + 0.5);
    }
    if (wy > 1.001) {
        float a = clamp(wy, 1.0, 1.25);
        float y = uv.y * 2.0 - 1.0;
        uv.y = saturate((a * y + (1.0 - a) * y * y * y) * 0.5 + 0.5);
    }
    return uv;
}
float luma(float3 c) { return dot(c, float3(0.299, 0.587, 0.114)); }
float4 PSMain(PSIn i) : SV_TARGET {
    float2 uv = applySmartWarp(i.uv, warpX, warpY);
    float3 c = srcTex.Sample(linSamp, uv).rgb;
    if (splitX > 0.01) {
        if (abs(i.uv.x - splitX) < max(texelSize.x * 1.2, 0.0009)) {
            return float4(0.18, 0.88, 0.98, 1.0);
        }
        if (i.uv.x < splitX) {
            return float4(c, 1.0);
        }
    }
    if (colorMode > 0.5 && colorMode < 1.5) {
        float l = luma(c);
        c = lerp(float3(l, l, l), c, 1.18);
        c = saturate((c - 0.5) * 1.07 + 0.5);
    } else if (colorMode >= 1.5 && colorMode < 2.5) {
        c = saturate(pow(max(c, 0.0), 1.06) * float3(1.03, 1.00, 0.94));
    } else if (colorMode >= 2.5) {
        c = saturate(c * float3(1.04, 0.97, 0.84));
    }
    return float4(c, 1.0);
}
"#;

/// Full-featured YUV -> BGRA pixel shader supporting NV12 & 10-bit P010,
/// BT.601 / BT.709 / BT.2020 color matrices, Limited & Full nominal ranges,
/// and true HDR10 (ST.2084 PQ) / HLG -> BT.709 SDR ACES filmic tone mapping!
const HLSL_NV12_TO_BGRA_PS: &str = r#"
Texture2D<float> yTex : register(t0);
Texture2D<float2> uvTex : register(t1);
SamplerState linSamp : register(s0);
cbuffer Nv12Params : register(b0) {
    float2 uvScale;
    float colorMeta; // matrix (0=BT.601, 1=BT.709, 2=BT.2020) + 10.0 if full-range
    float hdrMode;   // 0=SDR, 1=HDR10 PQ (ST.2084), 2=HLG
};
struct PSIn {
    float4 pos : SV_POSITION;
    float2 uv  : TEXCOORD0;
};

float3 pqToLinear(float3 pq) {
    float3 p = pow(max(pq, 0.0), 1.0 / 78.84375);
    float3 num = max(p - 0.8359375, 0.0);
    float3 den = max(18.8515625 - 18.6875 * p, 1e-6);
    return pow(num / den, 1.0 / 0.1593017578125) * 24.0;
}

float3 hlgToLinear(float3 hlg) {
    float3 v = max(hlg, 0.0);
    float3 lo = (v * v) / 3.0;
    float3 hi = (exp((v - 0.55991073) / 0.17883277) + 0.28466892) / 12.0;
    float3 lin = (v <= 0.5) ? lo : hi;
    return lin * 4.5;
}

float3 bt2020ToBt709(float3 c) {
    float3 r;
    r.r =  1.6604910 * c.r - 0.5876411 * c.g - 0.0728499 * c.b;
    r.g = -0.1245505 * c.r + 1.1328999 * c.g - 0.0083494 * c.b;
    r.b = -0.0181508 * c.r - 0.1005789 * c.g + 1.1187297 * c.b;
    return max(r, 0.0);
}

float3 acesToneMap(float3 x) {
    float a = 2.51;
    float b = 0.03;
    float c = 2.43;
    float d = 0.59;
    float e = 0.14;
    return saturate((x * (a * x + b)) / (x * (c * x + d) + e));
}

float3 linearToSrgb(float3 c) {
    c = saturate(c);
    float3 lo = c * 12.92;
    float3 hi = 1.055 * pow(max(c, 1e-6), 1.0 / 2.4) - 0.055;
    return (c <= 0.0031308) ? lo : hi;
}

float4 PSMain(PSIn i) : SV_TARGET {
    float2 suv = i.uv * uvScale;
    float fullRange = (colorMeta >= 9.5) ? 1.0 : 0.0;
    float matrixId = colorMeta - fullRange * 10.0;

    float rawY = yTex.Sample(linSamp, suv);
    float2 rawUV = uvTex.Sample(linSamp, suv) - float2(0.5, 0.5);
    float y = (fullRange > 0.5) ? rawY : (rawY - (16.0 / 255.0)) * (255.0 / 219.0);
    float u = (fullRange > 0.5) ? rawUV.x : rawUV.x * (255.0 / 224.0);
    float v = (fullRange > 0.5) ? rawUV.y : rawUV.y * (255.0 / 224.0);

    float3 rgb;
    if (matrixId >= 1.5) {
        // BT.2020 NCL
        rgb.r = y + 1.4746 * v;
        rgb.g = y - 0.164553 * u - 0.571353 * v;
        rgb.b = y + 1.8814 * u;
    } else if (matrixId >= 0.5) {
        // BT.709
        rgb.r = y + 1.5748 * v;
        rgb.g = y - 0.187324 * u - 0.468124 * v;
        rgb.b = y + 1.8556 * u;
    } else {
        // BT.601
        rgb.r = y + 1.402 * v;
        rgb.g = y - 0.344136 * u - 0.714136 * v;
        rgb.b = y + 1.772 * u;
    }
    rgb = saturate(rgb);

    if (hdrMode >= 0.5 && hdrMode < 1.5) {
        float3 lin = bt2020ToBt709(pqToLinear(rgb));
        rgb = linearToSrgb(acesToneMap(lin));
    } else if (hdrMode >= 1.5) {
        float3 lin = bt2020ToBt709(hlgToLinear(rgb));
        rgb = linearToSrgb(acesToneMap(lin));
    }
    return float4(saturate(rgb), 1.0);
}
"#;

#[repr(C)]
#[derive(Clone, Copy)]
struct SrCBuffer {
    texel_w: f32,
    texel_h: f32,
    sharpness: f32,
    color_mode: f32,
    warp_x: f32,
    warp_y: f32,
    split_x: f32,
    _pad1: f32,
}

static SMART_WARP_X_MILLI: AtomicU32 = AtomicU32::new(1000);
static SMART_WARP_Y_MILLI: AtomicU32 = AtomicU32::new(1000);
static SR_LIVE_GEN: AtomicU64 = AtomicU64::new(0);
static SR_LIVE_MODE: AtomicU32 = AtomicU32::new(1); // 0=Off, 1=Tap10, 2=Tap14
static SR_LIVE_SHARP_MILLI: AtomicU32 = AtomicU32::new(500);
static SR_LIVE_COLOR: AtomicU32 = AtomicU32::new(0); // 0=standard, 1=vivid, 2=cinema, 3=eyecare
static SR_LIVE_SPLIT_MILLI: AtomicU32 = AtomicU32::new(0); // 0=off, 500=50% split
static SR_LIVE_TARGET: AtomicU32 = AtomicU32::new(0); // 0=auto 4K, 1=2K, 2=4K max
static SR_LIVE_UPSCALE_2K: AtomicU32 = AtomicU32::new(1); // 1=upscale 2K->4K, 0=keep 2K native

/// Sets GPU non-linear panorama warp factors (in thousandths: 1000 = 1.0x off, up to 1250 = 1.25x).
/// Keeps center 1:1 true aspect ratio while smoothly absorbing minor stage-vs-video aspect gaps
/// at outer edges with 0% top/bottom/side cropping and 0% black bars.
pub fn set_smart_warp(wx_milli: u32, wy_milli: u32) {
    SMART_WARP_X_MILLI.store(wx_milli.clamp(1000, 1250), Ordering::Release);
    SMART_WARP_Y_MILLI.store(wy_milli.clamp(1000, 1250), Ordering::Release);
}

/// Zero-latency synchronous FFI setter for all D3D11 Super-Resolution, Sharpness,
/// Color Preset, Split-Screen A/B Compare, and Target Resolution controls.
/// Updates take effect immediately on both playing AND paused frames (<0.3ms).
pub fn set_sr_live(
    mode: u32,
    sharpness_milli: u32,
    color_mode: u32,
    split_milli: u32,
    target_mode: u32,
    upscale_2k: u32,
) {
    SR_LIVE_MODE.store(mode.min(2), Ordering::Release);
    SR_LIVE_SHARP_MILLI.store(sharpness_milli.min(1000), Ordering::Release);
    SR_LIVE_COLOR.store(color_mode.min(3), Ordering::Release);
    SR_LIVE_SPLIT_MILLI.store(split_milli.min(950), Ordering::Release);
    SR_LIVE_TARGET.store(target_mode.min(2), Ordering::Release);
    SR_LIVE_UPSCALE_2K.store(if upscale_2k != 0 { 1 } else { 0 }, Ordering::Release);
    SR_LIVE_GEN.fetch_add(1, Ordering::AcqRel);
}

#[inline]
fn resolve_live_sr(pcfg: &crate::PlayerConfig) -> (SrMode, f32, f32, f32, u64) {
    let seq = SR_LIVE_GEN.load(Ordering::Acquire);
    if seq > 0 {
        let mode = match SR_LIVE_MODE.load(Ordering::Acquire) {
            0 => SrMode::Off,
            2 => SrMode::Tap14,
            _ => SrMode::Tap10,
        };
        let sharp = (SR_LIVE_SHARP_MILLI.load(Ordering::Acquire) as f32) / 1000.0;
        let color = SR_LIVE_COLOR.load(Ordering::Acquire) as f32;
        let split = (SR_LIVE_SPLIT_MILLI.load(Ordering::Acquire) as f32) / 1000.0;
        return (mode, sharp, color, split, seq);
    }
    let color = match pcfg.super_res.color_preset.as_str() {
        "vivid" => 1.0,
        "cinema" => 2.0,
        "eyecare" => 3.0,
        _ => 0.0,
    };
    (pcfg.super_res.mode, pcfg.super_res.sharpness, color, 0.0, 0)
}

#[inline]
fn current_smart_warp_milli() -> (u32, u32) {
    (
        SMART_WARP_X_MILLI.load(Ordering::Acquire),
        SMART_WARP_Y_MILLI.load(Ordering::Acquire),
    )
}

static NEXT_SESSION_ID: AtomicU64 = AtomicU64::new(1);
static NEXT_NATIVE_ID: AtomicU64 = AtomicU64::new(100_000);
static TOTAL_FRAMES_RENDERED: AtomicU64 = AtomicU64::new(0);
static TOTAL_DROPPED_FRAMES: AtomicU64 = AtomicU64::new(0);
static SESSIONS: OnceLock<Mutex<BTreeMap<u64, Arc<PlayerSession>>>> = OnceLock::new();
static LIVE_DIAG: OnceLock<Mutex<LivePlayerDiagnostics>> = OnceLock::new();
static MF_INIT: OnceLock<Result<(), String>> = OnceLock::new();

pub fn live_telemetry_snapshot() -> LivePlayerDiagnostics {
    let mut d = LIVE_DIAG
        .get_or_init(|| Mutex::new(LivePlayerDiagnostics::default()))
        .lock()
        .clone();
    d.dropped_frames = TOTAL_DROPPED_FRAMES.load(Ordering::Relaxed);
    d
}

fn update_live_diag(diag: LivePlayerDiagnostics) {
    *LIVE_DIAG
        .get_or_init(|| Mutex::new(LivePlayerDiagnostics::default()))
        .lock() = diag;
}

fn ensure_mf_started() -> Result<(), String> {
    MF_INIT
        .get_or_init(|| unsafe {
            let _ = CoInitializeEx(None, COINIT_MULTITHREADED);
            MFStartup(MF_VERSION, MFSTARTUP_FULL).map_err(|e| format!("MFStartup(FULL): {e}"))
        })
        .clone()
}

fn sessions() -> &'static Mutex<BTreeMap<u64, Arc<PlayerSession>>> {
    SESSIONS.get_or_init(|| Mutex::new(BTreeMap::new()))
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
struct ColorMeta {
    /// 0 = BT.601, 1 = BT.709, 2 = BT.2020
    matrix_id: u8,
    full_range: bool,
    /// 0 = SDR, 1 = HDR10 (ST.2084 PQ), 2 = HLG
    hdr_mode: u8,
}

impl ColorMeta {
    fn default_for(disp_h: u32, is_p010: bool) -> Self {
        Self {
            matrix_id: if is_p010 {
                2
            } else if disp_h > 576 {
                1
            } else {
                0
            },
            full_range: false,
            hdr_mode: 0,
        }
    }

    fn packed_meta(self) -> f32 {
        (self.matrix_id as f32) + if self.full_range { 10.0 } else { 0.0 }
    }

    fn packed_hdr(self) -> f32 {
        self.hdr_mode as f32
    }
}

pub fn prewarm() {
    static WARMED: OnceLock<()> = OnceLock::new();
    WARMED.get_or_init(|| {
        let _ = std::thread::Builder::new()
            .name("xo-player-prewarm".into())
            .spawn(|| {
                let _ = ensure_mf_started();
                let _ = compiled_sr_shaders();
                let _ = acquire_shared_gpu();
            });
    });
}

pub fn active_session_count() -> usize {
    sessions().lock().len()
}

pub fn total_frames_rendered() -> u64 {
    TOTAL_FRAMES_RENDERED.load(Ordering::Relaxed)
}

struct SharedControl {
    engine: Arc<XoPlayerEngine>,
    closed: AtomicBool,
    playing: AtomicBool,
    loop_on: AtomicBool,
    muted: AtomicBool,
    rate_bits: AtomicU64,
    vol_bits: AtomicU64,
    /// Pending seek target in microseconds; < 0 means no pending seek.
    seek_req_us: AtomicI64,

    // Published playback state: (nt_handle, native_id, out_w, out_h, frame_seq) are updated
    // atomically together under `published` so Go's Poll() NEVER sees a torn (handle, native_id) pair!
    state: AtomicU32,
    duration_us: AtomicI64,
    position_us: AtomicI64,
    interval_us: AtomicI64,
    frame_seq: AtomicU64,
    published: Mutex<(u64, u64, u32, u32, u64)>,
    /// Smooth wall-clock anchor `(pts_us, instant)` so `snapshot()` interpolates sub-ms
    /// `position_us` continuously between 24/30fps video frames for 144Hz butter-smooth danmaku!
    clock_anchor: Mutex<Option<(i64, Instant)>>,

    // On-demand CPU RGBA snapshot (ONLY populated when readback_session is requested by OCR/Screenshot,
    // NEVER stalling the 2K/4K GPU render pipeline during normal playback!)
    readback_req: AtomicBool,
    readback_seq: AtomicU64,
    last_rgba: Mutex<(u32, u32, Vec<u8>)>,
    // Active Rust byte sources (HLS/FLV/Range/Memory) so close_session unblocks live reads instantly
    sources: Mutex<Vec<Arc<dyn XoByteSource>>>,
    // Exact diagnostic error string when entering STATE_FAILED
    last_error: Mutex<String>,
    // Seek-in-flight snapshot guard so Go / splitAudio NEVER see a stale pre-seek
    // position_us while xo-decode is executing SetCurrentPosition + fast-skip!
    seek_in_flight: AtomicBool,
    seek_target_snapshot_us: AtomicI64,
    // P0 #4: Event-driven zero-polling wakeup for Go host (`XoPlayerSessionWait`)
    wait_lock: Mutex<()>,
    wait_cv: Condvar,
}

impl SharedControl {
    fn new(engine: Arc<XoPlayerEngine>) -> Arc<Self> {
        let cfg = engine.current_config();
        Arc::new(Self {
            engine,
            closed: AtomicBool::new(false),
            playing: AtomicBool::new(true),
            loop_on: AtomicBool::new(false),
            muted: AtomicBool::new(false),
            rate_bits: AtomicU64::new(cfg.tempo.clamp(0.25, 4.0).to_bits()),
            vol_bits: AtomicU64::new((cfg.volume as f64).clamp(0.0, 4.0).to_bits()),
            seek_req_us: AtomicI64::new(-1),
            state: AtomicU32::new(STATE_LOADING),
            duration_us: AtomicI64::new(0),
            position_us: AtomicI64::new(0),
            interval_us: AtomicI64::new(16_667),
            frame_seq: AtomicU64::new(0),
            published: Mutex::new((0, 0, 0, 0, 0)),
            clock_anchor: Mutex::new(None),
            readback_req: AtomicBool::new(false),
            readback_seq: AtomicU64::new(0),
            last_rgba: Mutex::new((0, 0, Vec::new())),
            sources: Mutex::new(Vec::new()),
            last_error: Mutex::new(String::new()),
            seek_in_flight: AtomicBool::new(false),
            seek_target_snapshot_us: AtomicI64::new(0),
            wait_lock: Mutex::new(()),
            wait_cv: Condvar::new(),
        })
    }

    fn notify_waiters(&self) {
        let _g = self.wait_lock.lock();
        self.wait_cv.notify_all();
    }

    fn publish_frame(&self, nt_handle: u64, native_id: u64, ow: u32, oh: u32) -> u64 {
        let mut p = self.published.lock();
        let next_seq = p.4 + 1;
        *p = (nt_handle, native_id, ow, oh, next_seq);
        self.frame_seq.store(next_seq, Ordering::Release);
        drop(p);
        self.notify_waiters();
        next_seq
    }

    fn set_failed(&self, msg: String) {
        eprintln!("[xo-player] {msg}");
        *self.last_error.lock() = msg;
        self.state.store(STATE_FAILED, Ordering::Release);
        self.notify_waiters();
    }

    fn rate(&self) -> f64 {
        f64::from_bits(self.rate_bits.load(Ordering::Relaxed)).clamp(0.25, 4.0)
    }

    fn volume(&self) -> f32 {
        if self.muted.load(Ordering::Relaxed) {
            return 0.0;
        }
        f64::from_bits(self.vol_bits.load(Ordering::Relaxed)).clamp(0.0, 4.0) as f32
    }

    fn set_clock_anchor(&self, pts_us: i64, now: Instant) {
        self.position_us.store(pts_us, Ordering::Relaxed);
        *self.clock_anchor.lock() = Some((pts_us, now));
    }

    fn snapshot(&self) -> XoFramePacket {
        let (nt_handle, native_id, width, height, frame_seq) = *self.published.lock();
        let state = self.state.load(Ordering::Acquire);
        let duration_us = self.duration_us.load(Ordering::Relaxed);
        let mut pos_us = if self.seek_in_flight.load(Ordering::Acquire) {
            self.seek_target_snapshot_us.load(Ordering::Acquire)
        } else {
            self.position_us.load(Ordering::Relaxed)
        };
        if !self.seek_in_flight.load(Ordering::Acquire)
            && state == STATE_READY
            && self.playing.load(Ordering::Relaxed)
        {
            if let Some((anchor_pts, anchor_at)) = *self.clock_anchor.lock() {
                let elapsed_us = (anchor_at.elapsed().as_micros() as i64).min(250_000);
                let extrap = anchor_pts + ((elapsed_us as f64) * self.rate()) as i64;
                if extrap >= pos_us || (anchor_pts - pos_us).abs() > 500_000 {
                    pos_us = if duration_us > 0 {
                        extrap.clamp(0, duration_us)
                    } else {
                        extrap.max(0)
                    };
                }
            }
        }
        XoFramePacket {
            state,
            width,
            height,
            duration_us,
            position_us: pos_us,
            interval_us: self.interval_us.load(Ordering::Relaxed),
            nt_handle: nt_handle as usize,
            native_id,
            frame_seq,
        }
    }
}

struct PlayerSession {
    ctrl: Arc<SharedControl>,
    #[allow(dead_code)]
    worker: Mutex<Option<JoinHandle<()>>>,
}

impl Drop for PlayerSession {
    fn drop(&mut self) {
        self.ctrl.closed.store(true, Ordering::SeqCst);
        for s in self.ctrl.sources.lock().iter() {
            s.close();
        }
        self.ctrl.notify_waiters();
        // Detach worker so teardown of MF/D3D11/WASAPI never blocks UI feed scrolling
        let _ = self.worker.lock().take();
    }
}

struct SharedRingSlot {
    tex: ID3D11Texture2D,
    rtv: ID3D11RenderTargetView,
    mutex: IDXGIKeyedMutex,
    nt_handle: HANDLE,
    native_id: u64,
    w: u32,
    h: u32,
}

impl Drop for SharedRingSlot {
    fn drop(&mut self) {
        if !self.nt_handle.is_invalid() {
            unsafe {
                let _ = CloseHandle(self.nt_handle);
            }
        }
    }
}

struct CompiledSrShaders {
    vs: Vec<u8>,
    ps_pass: Vec<u8>,
    ps_10tap: Vec<u8>,
    ps_14tap: Vec<u8>,
    ps_4k_rcas: Vec<u8>,
    ps_nv12: Vec<u8>,
}

/// Compiles all 6 HLSL `vs_5_0`/`ps_5_0` shaders ONCE per process and caches the DXBC
/// bytecode in RAM (eliminates 100-250ms of redundant `D3DCompile` CPU burn on every
/// video swipe and live room open!).
fn compiled_sr_shaders() -> Result<&'static CompiledSrShaders, String> {
    static CACHE: OnceLock<Result<CompiledSrShaders, String>> = OnceLock::new();
    let res = CACHE.get_or_init(|| {
        Ok(CompiledSrShaders {
            vs: compile_hlsl(HLSL_FULLSCREEN_VS, "VSMain", "vs_5_0")?,
            ps_pass: compile_hlsl(HLSL_PASSTHROUGH_PS, "PSMain", "ps_5_0")?,
            ps_10tap: compile_hlsl(HLSL_SR_10TAP_PS, "PSMain", "ps_5_0")?,
            ps_14tap: compile_hlsl(HLSL_SR_14TAP_PS, "PSMain", "ps_5_0")?,
            ps_4k_rcas: compile_hlsl(HLSL_SR_4K_RCAS_PS, "PSMain", "ps_5_0")?,
            ps_nv12: compile_hlsl(HLSL_NV12_TO_BGRA_PS, "PSMain", "ps_5_0")?,
        })
    });
    res.as_ref().map_err(|e| e.clone())
}

/// Process-wide shared multithreaded D3D11 hardware device & compiled GPU shader objects.
/// Eliminates per-session `D3D11CreateDevice` overhead (saves 30-70ms per video swipe)
/// and reduces multi-session 4K VRAM overhead, with automatic TDR/sleep-wake recovery!
struct SharedGpuContext {
    device: ID3D11Device,
    ctx: ID3D11DeviceContext,
    vs: ID3D11VertexShader,
    ps_pass: ID3D11PixelShader,
    ps_10tap: ID3D11PixelShader,
    ps_14tap: ID3D11PixelShader,
    ps_4k_rcas: ID3D11PixelShader,
    ps_nv12: ID3D11PixelShader,
    sampler: ID3D11SamplerState,
    cbuf: ID3D11Buffer,
    draw_lock: Mutex<()>,
}

unsafe impl Send for SharedGpuContext {}
unsafe impl Sync for SharedGpuContext {}

static SHARED_GPU: OnceLock<Mutex<Option<Arc<SharedGpuContext>>>> = OnceLock::new();

fn create_shared_gpu() -> Result<Arc<SharedGpuContext>, String> {
    let levels = [D3D_FEATURE_LEVEL_11_1, D3D_FEATURE_LEVEL_11_0];
    let mut device: Option<ID3D11Device> = None;
    let mut ctx: Option<ID3D11DeviceContext> = None;
    let flags = D3D11_CREATE_DEVICE_BGRA_SUPPORT | D3D11_CREATE_DEVICE_VIDEO_SUPPORT;
    let created = unsafe {
        D3D11CreateDevice(
            None,
            D3D_DRIVER_TYPE_HARDWARE,
            None,
            flags,
            Some(&levels),
            D3D11_SDK_VERSION,
            Some(&mut device),
            None,
            Some(&mut ctx),
        )
        .or_else(|_| {
            D3D11CreateDevice(
                None,
                D3D_DRIVER_TYPE_WARP,
                None,
                D3D11_CREATE_DEVICE_BGRA_SUPPORT,
                Some(&levels),
                D3D11_SDK_VERSION,
                Some(&mut device),
                None,
                Some(&mut ctx),
            )
        })
    };
    created.map_err(|e| format!("D3D11CreateDevice: {e}"))?;
    let device = device.ok_or_else(|| "null D3D11 device".to_string())?;
    let ctx = ctx.ok_or_else(|| "null D3D11 context".to_string())?;

    if let Ok(mt) = device.cast::<ID3D11Multithread>() {
        unsafe {
            let _ = mt.SetMultithreadProtected(true);
        }
    }

    let shaders = compiled_sr_shaders()?;
    let mut vs = None;
    let mut ps_pass = None;
    let mut ps_10tap = None;
    let mut ps_14tap = None;
    let mut ps_4k_rcas = None;
    let mut ps_nv12 = None;
    unsafe {
        device
            .CreateVertexShader(&shaders.vs, None, Some(&mut vs))
            .map_err(|e| format!("CreateVertexShader: {e}"))?;
        device
            .CreatePixelShader(&shaders.ps_pass, None, Some(&mut ps_pass))
            .map_err(|e| format!("CreatePixelShader pass: {e}"))?;
        device
            .CreatePixelShader(&shaders.ps_10tap, None, Some(&mut ps_10tap))
            .map_err(|e| format!("CreatePixelShader 10tap: {e}"))?;
        device
            .CreatePixelShader(&shaders.ps_14tap, None, Some(&mut ps_14tap))
            .map_err(|e| format!("CreatePixelShader 14tap: {e}"))?;
        device
            .CreatePixelShader(&shaders.ps_4k_rcas, None, Some(&mut ps_4k_rcas))
            .map_err(|e| format!("CreatePixelShader 4k_rcas: {e}"))?;
        device
            .CreatePixelShader(&shaders.ps_nv12, None, Some(&mut ps_nv12))
            .map_err(|e| format!("CreatePixelShader nv12: {e}"))?;
    }

    let samp_desc = D3D11_SAMPLER_DESC {
        Filter: D3D11_FILTER_MIN_MAG_MIP_LINEAR,
        AddressU: D3D11_TEXTURE_ADDRESS_CLAMP,
        AddressV: D3D11_TEXTURE_ADDRESS_CLAMP,
        AddressW: D3D11_TEXTURE_ADDRESS_CLAMP,
        ComparisonFunc: D3D11_COMPARISON_NEVER,
        MinLOD: 0.0,
        MaxLOD: f32::MAX,
        ..Default::default()
    };
    let mut sampler = None;
    unsafe {
        device
            .CreateSamplerState(&samp_desc, Some(&mut sampler))
            .map_err(|e| format!("CreateSamplerState: {e}"))?;
    }

    let cbuf_desc = D3D11_BUFFER_DESC {
        ByteWidth: std::mem::size_of::<SrCBuffer>() as u32,
        Usage: D3D11_USAGE_DEFAULT,
        BindFlags: D3D11_BIND_CONSTANT_BUFFER.0 as u32,
        ..Default::default()
    };
    let mut cbuf = None;
    unsafe {
        device
            .CreateBuffer(&cbuf_desc, None, Some(&mut cbuf))
            .map_err(|e| format!("CreateBuffer cbuf: {e}"))?;
    }

    Ok(Arc::new(SharedGpuContext {
        device,
        ctx,
        vs: vs.unwrap(),
        ps_pass: ps_pass.unwrap(),
        ps_10tap: ps_10tap.unwrap(),
        ps_14tap: ps_14tap.unwrap(),
        ps_4k_rcas: ps_4k_rcas.unwrap(),
        ps_nv12: ps_nv12.unwrap(),
        sampler: sampler.unwrap(),
        cbuf: cbuf.unwrap(),
        draw_lock: Mutex::new(()),
    }))
}

fn acquire_shared_gpu() -> Result<Arc<SharedGpuContext>, String> {
    let slot = SHARED_GPU.get_or_init(|| Mutex::new(None));
    let mut g = slot.lock();
    if let Some(ref gpu) = *g {
        if unsafe { gpu.device.GetDeviceRemovedReason().is_ok() } {
            return Ok(gpu.clone());
        }
        eprintln!("[xo-player] D3D11 device removed (TDR/sleep-wake), rebuilding shared GPU context...");
        *g = None;
    }
    let fresh = create_shared_gpu()?;
    *g = Some(fresh.clone());
    Ok(fresh)
}

fn invalidate_shared_gpu(dead: &Arc<SharedGpuContext>) {
    if let Some(slot) = SHARED_GPU.get() {
        let mut g = slot.lock();
        if let Some(ref cur) = *g {
            if Arc::ptr_eq(cur, dead) {
                *g = None;
            }
        }
    }
}

struct D3d11SrRenderer {
    gpu: Arc<SharedGpuContext>,
    device: ID3D11Device,
    ctx: ID3D11DeviceContext,
    vs: ID3D11VertexShader,
    ps_pass: ID3D11PixelShader,
    ps_10tap: ID3D11PixelShader,
    ps_14tap: ID3D11PixelShader,
    ps_4k_rcas: ID3D11PixelShader,
    ps_nv12: ID3D11PixelShader,
    sampler: ID3D11SamplerState,
    cbuf: ID3D11Buffer,
    color_meta: ColorMeta,
    src_tex: Option<ID3D11Texture2D>,
    src_srv: Option<ID3D11ShaderResourceView>,
    src_rtv: Option<ID3D11RenderTargetView>,
    src_w: u32,
    src_h: u32,
    /// 12-slot private GPU staging pool for lock-free dual-thread async decode (`#3`, pairs with `MAX_VIDEO_Q = 10` on 60fps live / `4` on VOD)
    staged_pool: [Option<(ID3D11Texture2D, ID3D11ShaderResourceView, ID3D11RenderTargetView, u32, u32)>; 12],
    next_staged: usize,
    // NV12 GPU conversion scratch textures (CPU upload + GPU NV12 copy target)
    nv12_y_tex: Option<ID3D11Texture2D>,
    nv12_y_srv: Option<ID3D11ShaderResourceView>,
    nv12_uv_tex: Option<ID3D11Texture2D>,
    nv12_uv_srv: Option<ID3D11ShaderResourceView>,
    nv12_cpu_w: u32,
    nv12_cpu_h: u32,
    nv12_gpu_tex: Option<ID3D11Texture2D>,
    nv12_gpu_y_srv: Option<ID3D11ShaderResourceView>,
    nv12_gpu_uv_srv: Option<ID3D11ShaderResourceView>,
    nv12_gpu_w: u32,
    nv12_gpu_h: u32,
    // 10-bit 4K HDR P010 GPU copy target
    p010_gpu_tex: Option<ID3D11Texture2D>,
    p010_gpu_y_srv: Option<ID3D11ShaderResourceView>,
    p010_gpu_uv_srv: Option<ID3D11ShaderResourceView>,
    p010_gpu_w: u32,
    p010_gpu_h: u32,
    // Cross-format GPU copy target (B8G8R8X8_UNORM / R8G8B8A8_UNORM -> ps_pass -> src_tex)
    compat_gpu_tex: Option<ID3D11Texture2D>,
    compat_gpu_srv: Option<ID3D11ShaderResourceView>,
    compat_gpu_fmt: DXGI_FORMAT,
    compat_gpu_w: u32,
    compat_gpu_h: u32,
    ring: [Option<SharedRingSlot>; RING_SLOTS],
    next_slot: usize,
    staging: Option<(ID3D11Texture2D, u32, u32)>,
    last_input_srv: Option<ID3D11ShaderResourceView>,
    last_src_w: u32,
    last_src_h: u32,
}

impl D3d11SrRenderer {
    fn new() -> Result<Self, String> {
        let gpu = acquire_shared_gpu()?;
        Ok(Self {
            device: gpu.device.clone(),
            ctx: gpu.ctx.clone(),
            vs: gpu.vs.clone(),
            ps_pass: gpu.ps_pass.clone(),
            ps_10tap: gpu.ps_10tap.clone(),
            ps_14tap: gpu.ps_14tap.clone(),
            ps_4k_rcas: gpu.ps_4k_rcas.clone(),
            ps_nv12: gpu.ps_nv12.clone(),
            sampler: gpu.sampler.clone(),
            cbuf: gpu.cbuf.clone(),
            gpu,
            color_meta: ColorMeta::default_for(1080, false),
            src_tex: None,
            src_srv: None,
            src_rtv: None,
            src_w: 0,
            src_h: 0,
            staged_pool: std::array::from_fn(|_| None),
            next_staged: 0,
            nv12_y_tex: None,
            nv12_y_srv: None,
            nv12_uv_tex: None,
            nv12_uv_srv: None,
            nv12_cpu_w: 0,
            nv12_cpu_h: 0,
            nv12_gpu_tex: None,
            nv12_gpu_y_srv: None,
            nv12_gpu_uv_srv: None,
            nv12_gpu_w: 0,
            nv12_gpu_h: 0,
            p010_gpu_tex: None,
            p010_gpu_y_srv: None,
            p010_gpu_uv_srv: None,
            p010_gpu_w: 0,
            p010_gpu_h: 0,
            compat_gpu_tex: None,
            compat_gpu_srv: None,
            compat_gpu_fmt: DXGI_FORMAT(0),
            compat_gpu_w: 0,
            compat_gpu_h: 0,
            ring: [None, None, None],
            next_slot: 0,
            staging: None,
            last_input_srv: None,
            last_src_w: 0,
            last_src_h: 0,
        })
    }

    fn try_recover_device_lost(&mut self) -> bool {
        if unsafe { self.device.GetDeviceRemovedReason().is_ok() } {
            return false;
        }
        invalidate_shared_gpu(&self.gpu);
        let Ok(fresh) = acquire_shared_gpu() else {
            return false;
        };
        self.device = fresh.device.clone();
        self.ctx = fresh.ctx.clone();
        self.vs = fresh.vs.clone();
        self.ps_pass = fresh.ps_pass.clone();
        self.ps_10tap = fresh.ps_10tap.clone();
        self.ps_14tap = fresh.ps_14tap.clone();
        self.ps_4k_rcas = fresh.ps_4k_rcas.clone();
        self.ps_nv12 = fresh.ps_nv12.clone();
        self.sampler = fresh.sampler.clone();
        self.cbuf = fresh.cbuf.clone();
        self.gpu = fresh;
        self.src_tex = None;
        self.src_srv = None;
        self.src_rtv = None;
        self.staged_pool = std::array::from_fn(|_| None);
        self.nv12_y_tex = None;
        self.nv12_y_srv = None;
        self.nv12_uv_tex = None;
        self.nv12_uv_srv = None;
        self.nv12_gpu_tex = None;
        self.nv12_gpu_y_srv = None;
        self.nv12_gpu_uv_srv = None;
        self.p010_gpu_tex = None;
        self.p010_gpu_y_srv = None;
        self.p010_gpu_uv_srv = None;
        self.compat_gpu_tex = None;
        self.compat_gpu_srv = None;
        self.ring = [None, None, None];
        self.staging = None;
        self.last_input_srv = None;
        self.last_src_w = 0;
        self.last_src_h = 0;
        true
    }

    fn ensure_source(&mut self, w: u32, h: u32) -> Result<(), String> {
        if self.src_tex.is_some() && self.src_w == w && self.src_h == h {
            return Ok(());
        }
        let desc = D3D11_TEXTURE2D_DESC {
            Width: w,
            Height: h,
            MipLevels: 1,
            ArraySize: 1,
            Format: DXGI_FORMAT_B8G8R8A8_UNORM,
            SampleDesc: DXGI_SAMPLE_DESC { Count: 1, Quality: 0 },
            Usage: D3D11_USAGE_DEFAULT,
            BindFlags: (D3D11_BIND_SHADER_RESOURCE | D3D11_BIND_RENDER_TARGET).0 as u32,
            ..Default::default()
        };
        let mut tex = None;
        let mut srv = None;
        let mut rtv = None;
        unsafe {
            self.device
                .CreateTexture2D(&desc, None, Some(&mut tex))
                .map_err(|e| format!("CreateTexture2D src: {e}"))?;
            let t = tex.as_ref().unwrap();
            self.device
                .CreateShaderResourceView(t, None, Some(&mut srv))
                .map_err(|e| format!("CreateSRV src: {e}"))?;
            self.device
                .CreateRenderTargetView(t, None, Some(&mut rtv))
                .map_err(|e| format!("CreateRTV src: {e}"))?;
        }
        self.src_tex = tex;
        self.src_srv = srv;
        self.src_rtv = rtv;
        self.src_w = w;
        self.src_h = h;
        Ok(())
    }

    fn ensure_nv12_cpu_planes(&mut self, w: u32, h: u32) -> Result<(), String> {
        let w = (w.max(2) + 1) & !1;
        let h = (h.max(2) + 1) & !1;
        if self.nv12_y_tex.is_some() && self.nv12_cpu_w == w && self.nv12_cpu_h == h {
            return Ok(());
        }
        let y_desc = D3D11_TEXTURE2D_DESC {
            Width: w,
            Height: h,
            MipLevels: 1,
            ArraySize: 1,
            Format: DXGI_FORMAT_R8_UNORM,
            SampleDesc: DXGI_SAMPLE_DESC { Count: 1, Quality: 0 },
            Usage: D3D11_USAGE_DEFAULT,
            BindFlags: D3D11_BIND_SHADER_RESOURCE.0 as u32,
            ..Default::default()
        };
        let uv_desc = D3D11_TEXTURE2D_DESC {
            Width: w / 2,
            Height: h / 2,
            MipLevels: 1,
            ArraySize: 1,
            Format: DXGI_FORMAT_R8G8_UNORM,
            SampleDesc: DXGI_SAMPLE_DESC { Count: 1, Quality: 0 },
            Usage: D3D11_USAGE_DEFAULT,
            BindFlags: D3D11_BIND_SHADER_RESOURCE.0 as u32,
            ..Default::default()
        };
        let mut y_tex = None;
        let mut y_srv = None;
        let mut uv_tex = None;
        let mut uv_srv = None;
        unsafe {
            self.device
                .CreateTexture2D(&y_desc, None, Some(&mut y_tex))
                .map_err(|e| format!("CreateTexture2D nv12 Y: {e}"))?;
            self.device
                .CreateShaderResourceView(y_tex.as_ref().unwrap(), None, Some(&mut y_srv))
                .map_err(|e| format!("CreateSRV nv12 Y: {e}"))?;
            self.device
                .CreateTexture2D(&uv_desc, None, Some(&mut uv_tex))
                .map_err(|e| format!("CreateTexture2D nv12 UV: {e}"))?;
            self.device
                .CreateShaderResourceView(uv_tex.as_ref().unwrap(), None, Some(&mut uv_srv))
                .map_err(|e| format!("CreateSRV nv12 UV: {e}"))?;
        }
        self.nv12_y_tex = y_tex;
        self.nv12_y_srv = y_srv;
        self.nv12_uv_tex = uv_tex;
        self.nv12_uv_srv = uv_srv;
        self.nv12_cpu_w = w;
        self.nv12_cpu_h = h;
        Ok(())
    }

    fn ensure_nv12_gpu_copy(&mut self, w: u32, h: u32) -> Result<(), String> {
        let w = (w.max(2) + 1) & !1;
        let h = (h.max(2) + 1) & !1;
        if self.nv12_gpu_tex.is_some() && self.nv12_gpu_w == w && self.nv12_gpu_h == h {
            return Ok(());
        }
        let desc = D3D11_TEXTURE2D_DESC {
            Width: w,
            Height: h,
            MipLevels: 1,
            ArraySize: 1,
            Format: DXGI_FORMAT_NV12,
            SampleDesc: DXGI_SAMPLE_DESC { Count: 1, Quality: 0 },
            Usage: D3D11_USAGE_DEFAULT,
            BindFlags: D3D11_BIND_SHADER_RESOURCE.0 as u32,
            ..Default::default()
        };
        let mut tex = None;
        let mut y_srv = None;
        let mut uv_srv = None;
        let y_srv_desc = D3D11_SHADER_RESOURCE_VIEW_DESC {
            Format: DXGI_FORMAT_R8_UNORM,
            ViewDimension: D3D11_SRV_DIMENSION_TEXTURE2D,
            Anonymous: D3D11_SHADER_RESOURCE_VIEW_DESC_0 {
                Texture2D: D3D11_TEX2D_SRV {
                    MostDetailedMip: 0,
                    MipLevels: 1,
                },
            },
        };
        let uv_srv_desc = D3D11_SHADER_RESOURCE_VIEW_DESC {
            Format: DXGI_FORMAT_R8G8_UNORM,
            ViewDimension: D3D11_SRV_DIMENSION_TEXTURE2D,
            Anonymous: D3D11_SHADER_RESOURCE_VIEW_DESC_0 {
                Texture2D: D3D11_TEX2D_SRV {
                    MostDetailedMip: 0,
                    MipLevels: 1,
                },
            },
        };
        unsafe {
            self.device
                .CreateTexture2D(&desc, None, Some(&mut tex))
                .map_err(|e| format!("CreateTexture2D nv12 gpu: {e}"))?;
            let t = tex.as_ref().unwrap();
            self.device
                .CreateShaderResourceView(t, Some(&y_srv_desc), Some(&mut y_srv))
                .map_err(|e| format!("CreateSRV nv12 gpu Y: {e}"))?;
            self.device
                .CreateShaderResourceView(t, Some(&uv_srv_desc), Some(&mut uv_srv))
                .map_err(|e| format!("CreateSRV nv12 gpu UV: {e}"))?;
        }
        self.nv12_gpu_tex = tex;
        self.nv12_gpu_y_srv = y_srv;
        self.nv12_gpu_uv_srv = uv_srv;
        self.nv12_gpu_w = w;
        self.nv12_gpu_h = h;
        Ok(())
    }

    fn ensure_p010_gpu_copy(&mut self, w: u32, h: u32) -> Result<(), String> {
        let w = (w.max(2) + 1) & !1;
        let h = (h.max(2) + 1) & !1;
        if self.p010_gpu_tex.is_some() && self.p010_gpu_w == w && self.p010_gpu_h == h {
            return Ok(());
        }
        let desc = D3D11_TEXTURE2D_DESC {
            Width: w,
            Height: h,
            MipLevels: 1,
            ArraySize: 1,
            Format: DXGI_FORMAT_P010,
            SampleDesc: DXGI_SAMPLE_DESC { Count: 1, Quality: 0 },
            Usage: D3D11_USAGE_DEFAULT,
            BindFlags: D3D11_BIND_SHADER_RESOURCE.0 as u32,
            ..Default::default()
        };
        let mut tex = None;
        let mut y_srv = None;
        let mut uv_srv = None;
        let y_srv_desc = D3D11_SHADER_RESOURCE_VIEW_DESC {
            Format: DXGI_FORMAT_R16_UNORM,
            ViewDimension: D3D11_SRV_DIMENSION_TEXTURE2D,
            Anonymous: D3D11_SHADER_RESOURCE_VIEW_DESC_0 {
                Texture2D: D3D11_TEX2D_SRV {
                    MostDetailedMip: 0,
                    MipLevels: 1,
                },
            },
        };
        let uv_srv_desc = D3D11_SHADER_RESOURCE_VIEW_DESC {
            Format: DXGI_FORMAT_R16G16_UNORM,
            ViewDimension: D3D11_SRV_DIMENSION_TEXTURE2D,
            Anonymous: D3D11_SHADER_RESOURCE_VIEW_DESC_0 {
                Texture2D: D3D11_TEX2D_SRV {
                    MostDetailedMip: 0,
                    MipLevels: 1,
                },
            },
        };
        unsafe {
            self.device
                .CreateTexture2D(&desc, None, Some(&mut tex))
                .map_err(|e| format!("CreateTexture2D p010 gpu: {e}"))?;
            let t = tex.as_ref().unwrap();
            self.device
                .CreateShaderResourceView(t, Some(&y_srv_desc), Some(&mut y_srv))
                .map_err(|e| format!("CreateSRV p010 gpu Y: {e}"))?;
            self.device
                .CreateShaderResourceView(t, Some(&uv_srv_desc), Some(&mut uv_srv))
                .map_err(|e| format!("CreateSRV p010 gpu UV: {e}"))?;
        }
        self.p010_gpu_tex = tex;
        self.p010_gpu_y_srv = y_srv;
        self.p010_gpu_uv_srv = uv_srv;
        self.p010_gpu_w = w;
        self.p010_gpu_h = h;
        Ok(())
    }

    fn ensure_compat_gpu_copy(&mut self, fmt: DXGI_FORMAT, w: u32, h: u32) -> Result<(), String> {
        if self.compat_gpu_tex.is_some()
            && self.compat_gpu_fmt == fmt
            && self.compat_gpu_w == w
            && self.compat_gpu_h == h
        {
            return Ok(());
        }
        let desc = D3D11_TEXTURE2D_DESC {
            Width: w,
            Height: h,
            MipLevels: 1,
            ArraySize: 1,
            Format: fmt,
            SampleDesc: DXGI_SAMPLE_DESC { Count: 1, Quality: 0 },
            Usage: D3D11_USAGE_DEFAULT,
            BindFlags: D3D11_BIND_SHADER_RESOURCE.0 as u32,
            ..Default::default()
        };
        let mut tex = None;
        let mut srv = None;
        unsafe {
            self.device
                .CreateTexture2D(&desc, None, Some(&mut tex))
                .map_err(|e| format!("CreateTexture2D compat({fmt:?}): {e}"))?;
            let t = tex.as_ref().unwrap();
            self.device
                .CreateShaderResourceView(t, None, Some(&mut srv))
                .map_err(|e| format!("CreateSRV compat({fmt:?}): {e}"))?;
        }
        self.compat_gpu_tex = tex;
        self.compat_gpu_srv = srv;
        self.compat_gpu_fmt = fmt;
        self.compat_gpu_w = w;
        self.compat_gpu_h = h;
        Ok(())
    }

    fn convert_nv12_srvs_to_src_bgra(
        &mut self,
        y_srv: &ID3D11ShaderResourceView,
        uv_srv: &ID3D11ShaderResourceView,
        disp_w: u32,
        disp_h: u32,
        tex_w: u32,
        tex_h: u32,
    ) -> Result<(), String> {
        self.ensure_source(disp_w, disp_h)?;
        let cb = SrCBuffer {
            texel_w: (disp_w as f32) / (tex_w.max(1) as f32),
            texel_h: (disp_h as f32) / (tex_h.max(1) as f32),
            sharpness: self.color_meta.packed_meta(),
            color_mode: self.color_meta.packed_hdr(),
            warp_x: 1.0,
            warp_y: 1.0,
            split_x: 0.0,
            _pad1: 0.0,
        };
        let _draw_guard = self.gpu.draw_lock.lock();
        unsafe {
            self.ctx.UpdateSubresource(
                &self.cbuf,
                0,
                None,
                (&cb as *const SrCBuffer) as *const c_void,
                0,
                0,
            );
            let vp = D3D11_VIEWPORT {
                TopLeftX: 0.0,
                TopLeftY: 0.0,
                Width: disp_w as f32,
                Height: disp_h as f32,
                MinDepth: 0.0,
                MaxDepth: 1.0,
            };
            let rtvs = [self.src_rtv.clone()];
            let srvs = [Some(y_srv.clone()), Some(uv_srv.clone())];
            let samps = [Some(self.sampler.clone())];
            let cbufs = [Some(self.cbuf.clone())];
            self.ctx.OMSetRenderTargets(Some(&rtvs), None);
            self.ctx.RSSetViewports(Some(&[vp]));
            self.ctx.IASetPrimitiveTopology(D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
            self.ctx.VSSetShader(&self.vs, None);
            self.ctx.PSSetShader(&self.ps_nv12, None);
            self.ctx.PSSetShaderResources(0, Some(&srvs));
            self.ctx.PSSetSamplers(0, Some(&samps));
            self.ctx.PSSetConstantBuffers(0, Some(&cbufs));
            self.ctx.Draw(3, 0);
            let null_srvs: [Option<ID3D11ShaderResourceView>; 2] = [None, None];
            let null_rtv: [Option<ID3D11RenderTargetView>; 1] = [None];
            self.ctx.PSSetShaderResources(0, Some(&null_srvs));
            self.ctx.OMSetRenderTargets(Some(&null_rtv), None);
        }
        Ok(())
    }

    fn ensure_ring_slot(&mut self, idx: usize, out_w: u32, out_h: u32) -> Result<(), String> {
        if let Some(slot) = &self.ring[idx] {
            if slot.w == out_w && slot.h == out_h {
                return Ok(());
            }
        }
        let desc = D3D11_TEXTURE2D_DESC {
            Width: out_w,
            Height: out_h,
            MipLevels: 1,
            ArraySize: 1,
            Format: DXGI_FORMAT_B8G8R8A8_UNORM,
            SampleDesc: DXGI_SAMPLE_DESC { Count: 1, Quality: 0 },
            Usage: D3D11_USAGE_DEFAULT,
            BindFlags: (D3D11_BIND_SHADER_RESOURCE | D3D11_BIND_RENDER_TARGET).0 as u32,
            MiscFlags: (D3D11_RESOURCE_MISC_SHARED_NTHANDLE
                | D3D11_RESOURCE_MISC_SHARED_KEYEDMUTEX)
                .0 as u32,
            ..Default::default()
        };
        let mut tex = None;
        let mut rtv = None;
        unsafe {
            self.device
                .CreateTexture2D(&desc, None, Some(&mut tex))
                .map_err(|e| format!("CreateTexture2D ring: {e}"))?;
            let t = tex.as_ref().unwrap();
            self.device
                .CreateRenderTargetView(t, None, Some(&mut rtv))
                .map_err(|e| format!("CreateRTV ring: {e}"))?;
        }
        let t = tex.unwrap();
        let mutex: IDXGIKeyedMutex = t
            .cast()
            .map_err(|e| format!("cast IDXGIKeyedMutex: {e}"))?;
        let res1: IDXGIResource1 = t
            .cast()
            .map_err(|e| format!("cast IDXGIResource1: {e}"))?;
        let nt_handle = unsafe {
            res1.CreateSharedHandle(
                None,
                (DXGI_SHARED_RESOURCE_READ | DXGI_SHARED_RESOURCE_WRITE).0,
                None,
            )
            .map_err(|e| format!("CreateSharedHandle: {e}"))?
        };
        let native_id = NEXT_NATIVE_ID.fetch_add(1, Ordering::Relaxed);
        self.ring[idx] = Some(SharedRingSlot {
            tex: t,
            rtv: rtv.unwrap(),
            mutex,
            nt_handle,
            native_id,
            w: out_w,
            h: out_h,
        });
        Ok(())
    }

    /// Stages one decoded GPU frame (NV12, 10-bit 4K HDR P010, BGRA, BGRX, or RGBA) IMMEDIATELY
    /// into our private `self.src_tex` while `IMFSample` is still alive, so the DXVA DPB slice
    /// can be safely returned to the decoder with ZERO risk of out-of-order overwrite or
    /// mismatched-format silent-black `CopySubresourceRegion`!
    fn stage_gpu_tex(
        &mut self,
        gpu_tex: &ID3D11Texture2D,
        subresource: u32,
        src_w: u32,
        src_h: u32,
    ) -> Result<(u32, u32), String> {
        // Verify gpu_tex lives on our own D3D11 device; CopySubresourceRegion across different
        // devices silently no-ops and leaves a pure black texture.
        if let Ok(d) = unsafe { gpu_tex.GetDevice() } {
            if d.as_raw() != self.device.as_raw() {
                return Err("gpu_tex belongs to a different D3D11 device".into());
            }
        }
        let mut desc = D3D11_TEXTURE2D_DESC::default();
        unsafe { gpu_tex.GetDesc(&mut desc) };
        match desc.Format {
            DXGI_FORMAT_NV12 => {
                let tw = desc.Width;
                let th = desc.Height;
                self.ensure_nv12_gpu_copy(tw, th)?;
                if let Some(dst_nv12) = &self.nv12_gpu_tex {
                    unsafe {
                        self.ctx.CopySubresourceRegion(
                            dst_nv12,
                            0,
                            0,
                            0,
                            0,
                            gpu_tex,
                            subresource,
                            None,
                        );
                    }
                }
                let y_srv = self.nv12_gpu_y_srv.clone().ok_or("missing nv12 gpu Y srv")?;
                let uv_srv = self.nv12_gpu_uv_srv.clone().ok_or("missing nv12 gpu UV srv")?;
                self.convert_nv12_srvs_to_src_bgra(&y_srv, &uv_srv, src_w, src_h, tw, th)?;
            }
            DXGI_FORMAT_P010 => {
                let tw = desc.Width;
                let th = desc.Height;
                self.ensure_p010_gpu_copy(tw, th)?;
                if let Some(dst_p010) = &self.p010_gpu_tex {
                    unsafe {
                        self.ctx.CopySubresourceRegion(
                            dst_p010,
                            0,
                            0,
                            0,
                            0,
                            gpu_tex,
                            subresource,
                            None,
                        );
                    }
                }
                let y_srv = self.p010_gpu_y_srv.clone().ok_or("missing p010 gpu Y srv")?;
                let uv_srv = self.p010_gpu_uv_srv.clone().ok_or("missing p010 gpu UV srv")?;
                self.convert_nv12_srvs_to_src_bgra(&y_srv, &uv_srv, src_w, src_h, tw, th)?;
            }
            DXGI_FORMAT_B8G8R8A8_UNORM => {
                self.ensure_source(src_w, src_h)?;
                if let Some(dst_tex) = &self.src_tex {
                    let src_box = D3D11_BOX {
                        left: 0,
                        top: 0,
                        front: 0,
                        right: src_w.min(desc.Width),
                        bottom: src_h.min(desc.Height),
                        back: 1,
                    };
                    unsafe {
                        self.ctx.CopySubresourceRegion(
                            dst_tex,
                            0,
                            0,
                            0,
                            0,
                            gpu_tex,
                            subresource,
                            Some(&src_box),
                        );
                    }
                }
            }
            DXGI_FORMAT_B8G8R8X8_UNORM | DXGI_FORMAT_R8G8B8A8_UNORM => {
                let cw = src_w.min(desc.Width);
                let ch = src_h.min(desc.Height);
                self.ensure_compat_gpu_copy(desc.Format, cw, ch)?;
                self.ensure_source(src_w, src_h)?;
                let src_box = D3D11_BOX {
                    left: 0,
                    top: 0,
                    front: 0,
                    right: cw,
                    bottom: ch,
                    back: 1,
                };
                let _draw_guard = self.gpu.draw_lock.lock();
                unsafe {
                    if let Some(ctex) = &self.compat_gpu_tex {
                        self.ctx.CopySubresourceRegion(
                            ctex,
                            0,
                            0,
                            0,
                            0,
                            gpu_tex,
                            subresource,
                            Some(&src_box),
                        );
                    }
                    let cb = SrCBuffer {
                        texel_w: 1.0 / (cw.max(1) as f32),
                        texel_h: 1.0 / (ch.max(1) as f32),
                        sharpness: 0.0,
                        color_mode: 0.0,
                        warp_x: 1.0,
                        warp_y: 1.0,
                        split_x: 0.0,
                        _pad1: 0.0,
                    };
                    self.ctx.UpdateSubresource(
                        &self.cbuf,
                        0,
                        None,
                        (&cb as *const SrCBuffer) as *const c_void,
                        0,
                        0,
                    );
                    let vp = D3D11_VIEWPORT {
                        TopLeftX: 0.0,
                        TopLeftY: 0.0,
                        Width: src_w as f32,
                        Height: src_h as f32,
                        MinDepth: 0.0,
                        MaxDepth: 1.0,
                    };
                    let rtvs = [self.src_rtv.clone()];
                    let srvs = [self.compat_gpu_srv.clone()];
                    let samps = [Some(self.sampler.clone())];
                    let cbufs = [Some(self.cbuf.clone())];
                    self.ctx.OMSetRenderTargets(Some(&rtvs), None);
                    self.ctx.RSSetViewports(Some(&[vp]));
                    self.ctx
                        .IASetPrimitiveTopology(D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
                    self.ctx.VSSetShader(&self.vs, None);
                    self.ctx.PSSetShader(&self.ps_pass, None);
                    self.ctx.PSSetShaderResources(0, Some(&srvs));
                    self.ctx.PSSetSamplers(0, Some(&samps));
                    self.ctx.PSSetConstantBuffers(0, Some(&cbufs));
                    self.ctx.Draw(3, 0);
                    let null_srv: [Option<ID3D11ShaderResourceView>; 1] = [None];
                    let null_rtv: [Option<ID3D11RenderTargetView>; 1] = [None];
                    self.ctx.PSSetShaderResources(0, Some(&null_srv));
                    self.ctx.OMSetRenderTargets(Some(&null_rtv), None);
                }
            }
            other => {
                return Err(format!("unsupported GPU DXGI_FORMAT({:?})", other));
            }
        }
        // Submit the copy immediately before IMFSample drops so GPU executes copy before DXVA reuses slice!
        unsafe { self.ctx.Flush() };
        Ok((src_w, src_h))
    }

    /// Stages a decoded GPU texture into the next slot of our 6-slot private
    /// `staged_pool` while `IMFSample` is still alive, returning the cloned `(tex, srv, w, h)`
    /// for zero-copy handoff to the async present/SR thread (`#3`).
    fn stage_gpu_tex_to_pool(
        &mut self,
        gpu_tex: &ID3D11Texture2D,
        subresource: u32,
        src_w: u32,
        src_h: u32,
    ) -> Result<(ID3D11Texture2D, ID3D11ShaderResourceView, u32, u32), String> {
        let idx = self.next_staged;
        self.next_staged = (self.next_staged + 1) % self.staged_pool.len();
        let saved = (
            self.src_tex.take(),
            self.src_srv.take(),
            self.src_rtv.take(),
            self.src_w,
            self.src_h,
        );
        if let Some((t, s, r, w, h)) = self.staged_pool[idx].take() {
            self.src_tex = Some(t);
            self.src_srv = Some(s);
            self.src_rtv = Some(r);
            self.src_w = w;
            self.src_h = h;
        } else {
            self.src_w = 0;
            self.src_h = 0;
        }
        let stage_res = self.stage_gpu_tex(gpu_tex, subresource, src_w, src_h);
        let out = match (&self.src_tex, &self.src_srv) {
            (Some(t), Some(s)) => Ok((t.clone(), s.clone(), self.src_w, self.src_h)),
            _ => Err("staged pool slot missing".into()),
        };
        if let (Some(t), Some(s), Some(r)) = (
            self.src_tex.take(),
            self.src_srv.take(),
            self.src_rtv.take(),
        ) {
            self.staged_pool[idx] = Some((t, s, r, self.src_w, self.src_h));
        }
        self.src_tex = saved.0;
        self.src_srv = saved.1;
        self.src_rtv = saved.2;
        self.src_w = saved.3;
        self.src_h = saved.4;
        stage_res?;
        out
    }

    fn render_staged_srv(
        &mut self,
        srv: &ID3D11ShaderResourceView,
        src_w: u32,
        src_h: u32,
        sr_mode: SrMode,
        sharpness: f32,
        color_mode: f32,
        capture_rgba: Option<&mut (u32, u32, Vec<u8>)>,
    ) -> Result<(HANDLE, u64, u32, u32), String> {
        let (handle, native_id, out_w, out_h, slot_idx) =
            self.run_sr_pass_with_srv(Some(srv.clone()), src_w, src_h, sr_mode, sharpness, color_mode)?;
        if let Some(cap) = capture_rgba {
            let mut rgba = Vec::new();
            if let Ok((rw, rh)) = self.copy_slot_to_rgba(slot_idx, &mut rgba) {
                cap.0 = rw;
                cap.1 = rh;
                cap.2 = rgba;
            }
        }
        Ok((handle, native_id, out_w, out_h))
    }

    fn render_staged_src(
        &mut self,
        src_w: u32,
        src_h: u32,
        sr_mode: SrMode,
        sharpness: f32,
        color_mode: f32,
        capture_rgba: Option<&mut (u32, u32, Vec<u8>)>,
    ) -> Result<(HANDLE, u64, u32, u32), String> {
        let (handle, native_id, out_w, out_h, slot_idx) =
            self.run_sr_pass(src_w, src_h, sr_mode, sharpness, color_mode)?;
        if let Some(cap) = capture_rgba {
            let mut rgba = Vec::new();
            if let Ok((rw, rh)) = self.copy_slot_to_rgba(slot_idx, &mut rgba) {
                cap.0 = rw;
                cap.1 = rh;
                cap.2 = rgba;
            }
        }
        Ok((handle, native_id, out_w, out_h))
    }

    #[allow(dead_code)]
    fn render_gpu_tex(
        &mut self,
        gpu_tex: &ID3D11Texture2D,
        subresource: u32,
        src_w: u32,
        src_h: u32,
        sr_mode: SrMode,
        sharpness: f32,
        color_mode: f32,
        capture_rgba: Option<&mut (u32, u32, Vec<u8>)>,
    ) -> Result<(HANDLE, u64, u32, u32), String> {
        self.stage_gpu_tex(gpu_tex, subresource, src_w, src_h)?;
        self.render_staged_src(src_w, src_h, sr_mode, sharpness, color_mode, capture_rgba)
    }

    fn render_nv12_cpu(
        &mut self,
        y_plane: &[u8],
        uv_plane: &[u8],
        coded_w: u32,
        coded_h: u32,
        disp_w: u32,
        disp_h: u32,
        stride: u32,
        sr_mode: SrMode,
        sharpness: f32,
        color_mode: f32,
        capture_rgba: Option<&mut (u32, u32, Vec<u8>)>,
    ) -> Result<(HANDLE, u64, u32, u32), String> {
        let tex_w = (coded_w.max(disp_w).max(2) + 1) & !1;
        let tex_h = (coded_h.max(disp_h).max(2) + 1) & !1;
        self.ensure_nv12_cpu_planes(tex_w, tex_h)?;
        let y_box = D3D11_BOX {
            left: 0,
            top: 0,
            front: 0,
            right: disp_w.min(tex_w),
            bottom: disp_h.min(tex_h),
            back: 1,
        };
        let uv_box = D3D11_BOX {
            left: 0,
            top: 0,
            front: 0,
            right: ((disp_w + 1) / 2).min(tex_w / 2),
            bottom: ((disp_h + 1) / 2).min(tex_h / 2),
            back: 1,
        };
        unsafe {
            if let Some(yt) = &self.nv12_y_tex {
                self.ctx.UpdateSubresource(
                    yt,
                    0,
                    Some(&y_box),
                    y_plane.as_ptr() as *const c_void,
                    stride,
                    0,
                );
            }
            if let Some(uvt) = &self.nv12_uv_tex {
                self.ctx.UpdateSubresource(
                    uvt,
                    0,
                    Some(&uv_box),
                    uv_plane.as_ptr() as *const c_void,
                    stride,
                    0,
                );
            }
        }
        let y_srv = self.nv12_y_srv.clone().ok_or("missing nv12 cpu Y srv")?;
        let uv_srv = self.nv12_uv_srv.clone().ok_or("missing nv12 cpu UV srv")?;
        self.convert_nv12_srvs_to_src_bgra(&y_srv, &uv_srv, disp_w, disp_h, tex_w, tex_h)?;
        let (handle, native_id, out_w, out_h, slot_idx) =
            self.run_sr_pass(disp_w, disp_h, sr_mode, sharpness, color_mode)?;
        if let Some(cap) = capture_rgba {
            let mut rgba = Vec::new();
            if let Ok((rw, rh)) = self.copy_slot_to_rgba(slot_idx, &mut rgba) {
                cap.0 = rw;
                cap.1 = rh;
                cap.2 = rgba;
            }
        }
        Ok((handle, native_id, out_w, out_h))
    }

    fn render_bgra(
        &mut self,
        bgra: &[u8],
        src_w: u32,
        src_h: u32,
        stride: u32,
        sr_mode: SrMode,
        sharpness: f32,
        color_mode: f32,
        capture_rgba: Option<&mut (u32, u32, Vec<u8>)>,
    ) -> Result<(HANDLE, u64, u32, u32), String> {
        self.ensure_source(src_w, src_h)?;

        // Upload decoded frame into GPU source texture
        if let Some(src_tex) = &self.src_tex {
            unsafe {
                self.ctx.UpdateSubresource(
                    src_tex,
                    0,
                    None,
                    bgra.as_ptr() as *const c_void,
                    stride,
                    0,
                );
            }
        }

        let (handle, native_id, out_w, out_h, _) =
            self.run_sr_pass(src_w, src_h, sr_mode, sharpness, color_mode)?;

        // Optional lightweight RGBA copy (BGRA -> RGBA) kept for snapshot/OCR readback
        if let Some(cap) = capture_rgba {
            let need = (src_w as usize) * (src_h as usize) * 4;
            if cap.2.len() != need {
                cap.2.resize(need, 0);
            }
            cap.0 = src_w;
            cap.1 = src_h;
            let row_bytes = (src_w as usize) * 4;
            for y in 0..(src_h as usize) {
                let s_off = y * (stride as usize);
                let d_off = y * row_bytes;
                if s_off + row_bytes <= bgra.len() {
                    let srow = &bgra[s_off..s_off + row_bytes];
                    let drow = &mut cap.2[d_off..d_off + row_bytes];
                    for x in (0..row_bytes).step_by(4) {
                        drow[x] = srow[x + 2];
                        drow[x + 1] = srow[x + 1];
                        drow[x + 2] = srow[x];
                        drow[x + 3] = 255;
                    }
                }
            }
        }

        Ok((handle, native_id, out_w, out_h))
    }

    fn run_sr_pass(
        &mut self,
        src_w: u32,
        src_h: u32,
        sr_mode: SrMode,
        sharpness: f32,
        color_mode: f32,
    ) -> Result<(HANDLE, u64, u32, u32, usize), String> {
        let srv = self.src_srv.clone();
        self.run_sr_pass_with_srv(srv, src_w, src_h, sr_mode, sharpness, color_mode)
    }

    fn run_sr_pass_with_srv(
        &mut self,
        input_srv: Option<ID3D11ShaderResourceView>,
        src_w: u32,
        src_h: u32,
        sr_mode: SrMode,
        sharpness: f32,
        color_mode: f32,
    ) -> Result<(HANDLE, u64, u32, u32, usize), String> {
        let (out_w, out_h) = compute_sr_output_size(src_w, src_h, sr_mode);
        let mut slot_idx = self.next_slot;
        self.next_slot = (self.next_slot + 1) % RING_SLOTS;
        if let Err(err) = self.ensure_ring_slot(slot_idx, out_w, out_h) {
            // VRAM OOM resilience on 4K feed scrolling: fall back to any already-allocated slot!
            if let Some(existing) = self
                .ring
                .iter()
                .position(|s| s.as_ref().is_some_and(|sl| sl.w == out_w && sl.h == out_h))
            {
                slot_idx = existing;
            } else {
                return Err(err);
            }
        }

        // Save last input SRV so paused frames can re-run SR/warp instantaneously (<0.3ms)
        self.last_input_srv = input_srv.clone();
        self.last_src_w = src_w;
        self.last_src_h = src_h;

        // Update shader constant buffer & run GPU SR / fast native-4K 5-Tap RCAS pass
        let (wx_m, wy_m) = current_smart_warp_milli();
        let split_x = (SR_LIVE_SPLIT_MILLI.load(Ordering::Acquire) as f32) / 1000.0;
        let cb = SrCBuffer {
            texel_w: 1.0 / (src_w.max(1) as f32),
            texel_h: 1.0 / (src_h.max(1) as f32),
            sharpness: sharpness.clamp(0.0, 1.0),
            color_mode,
            warp_x: (wx_m as f32) / 1000.0,
            warp_y: (wy_m as f32) / 1000.0,
            split_x,
            _pad1: 0.0,
        };
        let slot = self.ring[slot_idx].as_ref().unwrap();
        let native_high_res = out_w == src_w && out_h == src_h && src_w.max(src_h) >= 2560;
        // Flagship `SrMode::Tap14` ALWAYS runs full 14-Tap Dual-Axis Lanczos3 + Anti-Ringing!
        // `SrMode::Tap10` uses fast 5-Tap RCAS on native 2K/4K and 10-Tap directional upscale below 2K.
        let ps = match sr_mode {
            SrMode::Off => &self.ps_pass,
            SrMode::Tap14 => &self.ps_14tap,
            SrMode::Tap10 if native_high_res => &self.ps_4k_rcas,
            SrMode::Tap10 => &self.ps_10tap,
        };

        let _draw_guard = self.gpu.draw_lock.lock();
        unsafe {
            self.ctx.UpdateSubresource(
                &self.cbuf,
                0,
                None,
                (&cb as *const SrCBuffer) as *const c_void,
                0,
                0,
            );
            slot.mutex
                .AcquireSync(0, 100)
                .map_err(|e| format!("AcquireSync: {e}"))?;

            let vp = D3D11_VIEWPORT {
                TopLeftX: 0.0,
                TopLeftY: 0.0,
                Width: out_w as f32,
                Height: out_h as f32,
                MinDepth: 0.0,
                MaxDepth: 1.0,
            };
            let rtvs = [Some(slot.rtv.clone())];
            let srvs = [input_srv];
            let samps = [Some(self.sampler.clone())];
            let cbufs = [Some(self.cbuf.clone())];

            self.ctx.OMSetRenderTargets(Some(&rtvs), None);
            self.ctx.RSSetViewports(Some(&[vp]));
            self.ctx.IASetPrimitiveTopology(D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
            self.ctx.VSSetShader(&self.vs, None);
            self.ctx.PSSetShader(ps, None);
            self.ctx.PSSetShaderResources(0, Some(&srvs));
            self.ctx.PSSetSamplers(0, Some(&samps));
            self.ctx.PSSetConstantBuffers(0, Some(&cbufs));
            self.ctx.Draw(3, 0);

            // Unbind SRV/RTV cleanly
            let null_srv: [Option<ID3D11ShaderResourceView>; 1] = [None];
            let null_rtv: [Option<ID3D11RenderTargetView>; 1] = [None];
            self.ctx.PSSetShaderResources(0, Some(&null_srv));
            self.ctx.OMSetRenderTargets(Some(&null_rtv), None);
            self.ctx.Flush();

            let _ = slot.mutex.ReleaseSync(0);
        }

        Ok((slot.nt_handle, slot.native_id, out_w, out_h, slot_idx))
    }

    #[allow(dead_code)]
    fn ensure_staging(&mut self, w: u32, h: u32) -> Result<&ID3D11Texture2D, String> {
        let rebuild = match &self.staging {
            Some((_, sw, sh)) => *sw != w || *sh != h,
            None => true,
        };
        if rebuild {
            let desc = D3D11_TEXTURE2D_DESC {
                Width: w,
                Height: h,
                MipLevels: 1,
                ArraySize: 1,
                Format: DXGI_FORMAT_B8G8R8A8_UNORM,
                SampleDesc: DXGI_SAMPLE_DESC { Count: 1, Quality: 0 },
                Usage: D3D11_USAGE_STAGING,
                CPUAccessFlags: D3D11_CPU_ACCESS_READ.0 as u32,
                ..Default::default()
            };
            let mut st = None;
            unsafe {
                self.device
                    .CreateTexture2D(&desc, None, Some(&mut st))
                    .map_err(|e| format!("CreateTexture2D staging: {e}"))?;
            }
            self.staging = Some((st.unwrap(), w, h));
        }
        Ok(&self.staging.as_ref().unwrap().0)
    }

    #[allow(dead_code)]
    fn copy_slot_to_rgba(&mut self, idx: usize, dst: &mut Vec<u8>) -> Result<(u32, u32), String> {
        let (tex, mutex, w, h) = match &self.ring[idx] {
            Some(s) => (s.tex.clone(), s.mutex.clone(), s.w, s.h),
            None => return Err("ring slot empty".into()),
        };
        let st = self.ensure_staging(w, h)?.clone();
        unsafe {
            mutex.AcquireSync(0, 100).map_err(|e| format!("AcquireSync: {e}"))?;
            self.ctx.CopyResource(&st, &tex);
            let _ = mutex.ReleaseSync(0);
            let mut mapped = D3D11_MAPPED_SUBRESOURCE::default();
            self.ctx
                .Map(&st, 0, D3D11_MAP_READ, 0, Some(&mut mapped))
                .map_err(|e| format!("Map staging: {e}"))?;
            let row_bytes = (w as usize) * 4;
            dst.resize(row_bytes * (h as usize), 0);
            let src = std::slice::from_raw_parts(
                mapped.pData as *const u8,
                (mapped.RowPitch as usize) * (h as usize),
            );
            for y in 0..(h as usize) {
                let srow = &src[y * (mapped.RowPitch as usize)..y * (mapped.RowPitch as usize) + row_bytes];
                let drow = &mut dst[y * row_bytes..(y + 1) * row_bytes];
                for x in (0..row_bytes).step_by(4) {
                    drow[x] = srow[x + 2];
                    drow[x + 1] = srow[x + 1];
                    drow[x + 2] = srow[x];
                    drow[x + 3] = 255;
                }
            }
            self.ctx.Unmap(&st, 0);
        }
        Ok((w, h))
    }
}

fn compute_sr_output_size(w: u32, h: u32, mode: SrMode) -> (u32, u32) {
    if mode == SrMode::Off || w == 0 || h == 0 {
        return (w, h);
    }
    let long_edge = w.max(h);
    let target_mode = SR_LIVE_TARGET.load(Ordering::Acquire); // 0=auto 4K, 1=2K, 2=4K max
    let upscale_2k = SR_LIVE_UPSCALE_2K.load(Ordering::Acquire) != 0;
    let max_edge: f64 = match target_mode {
        1 => 2560.0, // 2K 点对点
        _ => 3840.0, // 智能 4K / 全拉 4K
    };
    let max_mult: f64 = match target_mode {
        2 => 4.0, // 全拉 4K: allow up to 4x for low-res clips
        _ => 2.0,
    };
    if !upscale_2k && long_edge >= 2500 {
        return (w, h);
    }
    if (long_edge as f64) >= max_edge {
        return (w, h);
    }
    let scale = (max_edge / (long_edge as f64)).min(max_mult);
    if scale <= 1.05 {
        return (w, h);
    }
    let ow = (((w as f64) * scale).round() as u32).max(w) & !1;
    let oh = (((h as f64) * scale).round() as u32).max(h) & !1;
    (ow.max(2), oh.max(2))
}

fn compile_hlsl(src: &str, entry: &str, target: &str) -> Result<Vec<u8>, String> {
    let entry_c = std::ffi::CString::new(entry).unwrap();
    let target_c = std::ffi::CString::new(target).unwrap();
    let mut blob = None;
    let mut err_blob = None;
    let hr = unsafe {
        D3DCompile(
            src.as_ptr() as *const c_void,
            src.len(),
            None,
            None,
            None,
            windows::core::PCSTR(entry_c.as_ptr() as *const u8),
            windows::core::PCSTR(target_c.as_ptr() as *const u8),
            0,
            0,
            &mut blob,
            Some(&mut err_blob),
        )
    };
    if let Err(e) = hr {
        let msg = err_blob
            .map(|b| unsafe {
                let s = std::slice::from_raw_parts(b.GetBufferPointer() as *const u8, b.GetBufferSize());
                String::from_utf8_lossy(s).into_owned()
            })
            .unwrap_or_default();
        return Err(format!("D3DCompile({entry}/{target}): {e} {msg}"));
    }
    let b = blob.ok_or_else(|| "empty shader blob".to_string())?;
    let bytes = unsafe {
        std::slice::from_raw_parts(b.GetBufferPointer() as *const u8, b.GetBufferSize()).to_vec()
    };
    Ok(bytes)
}

/// Shared-mode WASAPI real-time audio sink driven by `AudioDspChain` (10-band EQ + WSOLA tempo + limiter).
struct WasapiAudioSink {
    client: IAudioClient,
    render: IAudioRenderClient,
    sample_rate: u32,
    channels: usize,
    buffer_frames: u32,
    started: bool,
    device_lost: bool,
    dsp: AudioDspChain,
    pending_pcm: Vec<f32>,
}

impl WasapiAudioSink {
    fn try_open() -> Option<Self> {
        let enumerator: IMMDeviceEnumerator =
            unsafe { CoCreateInstance(&MMDeviceEnumerator, None, CLSCTX_ALL).ok()? };
        let device = unsafe { enumerator.GetDefaultAudioEndpoint(eRender, eMultimedia).ok()? };
        let client: IAudioClient = unsafe { device.Activate(CLSCTX_ALL, None).ok()? };
        let fmt_ptr = unsafe { client.GetMixFormat().ok()? };
        let (sr, ch) = unsafe {
            let f = *fmt_ptr;
            (f.nSamplesPerSec, (f.nChannels as usize).clamp(1, 8))
        };
        // 200ms shared-mode buffer (100ns units = 2_000_000) prevents audio underruns on live jitter
        let init_ok = unsafe {
            client
                .Initialize(AUDCLNT_SHAREMODE_SHARED, 0, 2_000_000, 0, fmt_ptr, None)
                .is_ok()
        };
        unsafe { CoTaskMemFree(Some(fmt_ptr as *const _)) };
        if !init_ok {
            return None;
        }
        let buffer_frames = unsafe { client.GetBufferSize().ok()? };
        let render: IAudioRenderClient = unsafe { client.GetService().ok()? };
        Some(Self {
            client,
            render,
            sample_rate: sr,
            channels: ch,
            buffer_frames,
            started: false,
            device_lost: false,
            dsp: AudioDspChain::new(sr, 2),
            pending_pcm: Vec::new(),
        })
    }

    fn is_device_lost_err(err: &windows::core::Error) -> bool {
        let code = err.code();
        code == AUDCLNT_E_DEVICE_INVALIDATED || code == AUDCLNT_E_SERVICE_NOT_RUNNING
    }

    fn set_playing(&mut self, playing: bool) {
        if playing && !self.started {
            if unsafe { self.client.Start().is_ok() } {
                self.started = true;
            }
        } else if !playing && self.started {
            let _ = unsafe { self.client.Stop() };
            self.started = false;
        }
    }

    fn flush(&mut self) {
        if self.started {
            let _ = unsafe { self.client.Stop() };
            self.started = false;
        }
        let _ = unsafe { self.client.Reset() };
        self.pending_pcm.clear();
        self.dsp.tempo.reset();
        self.dsp.eq.reset();
    }

    fn queued_duration_us(&self) -> i64 {
        let pad = unsafe { self.client.GetCurrentPadding().unwrap_or(0) } as i64;
        let pending_frames = (self.pending_pcm.len() / 2) as i64;
        ((pad + pending_frames) * 1_000_000) / (self.sample_rate.max(1) as i64)
    }

    /// Converts arbitrary-channel/rate decoded float PCM to stereo at WASAPI mix rate,
    /// runs 10-band EQ + WSOLA tempo, and writes available frames into WASAPI.
    fn push_decoded_f32(
        &mut self,
        interleaved: &[f32],
        src_sr: u32,
        src_ch: usize,
        eq_cfg: &crate::dsp::EqConfig,
        loudness_norm: bool,
        rate: f64,
        volume: f32,
    ) -> usize {
        let ch = src_ch.max(1);
        let in_frames = interleaved.len() / ch;
        if in_frames == 0 {
            return 0;
        }
        // Step 1: downmix/upmix source channels -> stereo
        let mut stereo = Vec::with_capacity(in_frames * 2);
        for f in 0..in_frames {
            let base = f * ch;
            match ch {
                1 => {
                    let v = interleaved[base];
                    stereo.push(v);
                    stereo.push(v);
                }
                2 => {
                    stereo.push(interleaved[base]);
                    stereo.push(interleaved[base + 1]);
                }
                _ => {
                    // 5.1/7.1 downmix: FL + 0.707*FC + 0.5*SL, FR + 0.707*FC + 0.5*SR
                    let fl = interleaved[base];
                    let fr = interleaved[base + 1];
                    let fc = if ch >= 3 { interleaved[base + 2] * 0.707 } else { 0.0 };
                    let sl = if ch >= 5 { interleaved[base + 4] * 0.5 } else { 0.0 };
                    let sr_ch = if ch >= 6 { interleaved[base + 5] * 0.5 } else { 0.0 };
                    stereo.push((fl + fc + sl).clamp(-1.0, 1.0));
                    stereo.push((fr + fc + sr_ch).clamp(-1.0, 1.0));
                }
            }
        }
        // Step 2: linear resample when source sample rate differs from WASAPI mix rate (e.g. 44.1kHz -> 48kHz)
        let resampled: Vec<f32> = if src_sr > 0 && src_sr != self.sample_rate {
            let ratio = (src_sr as f64) / (self.sample_rate as f64);
            let out_frames = ((in_frames as f64) / ratio).round().max(1.0) as usize;
            let mut out = Vec::with_capacity(out_frames * 2);
            for i in 0..out_frames {
                let pos = (i as f64) * ratio;
                let idx = (pos as usize).min(in_frames - 1);
                let next = (idx + 1).min(in_frames - 1);
                let frac = (pos - idx as f64) as f32;
                let l = stereo[idx * 2] * (1.0 - frac) + stereo[next * 2] * frac;
                let r = stereo[idx * 2 + 1] * (1.0 - frac) + stereo[next * 2 + 1] * frac;
                out.push(l);
                out.push(r);
            }
            out
        } else {
            stereo
        };
        if self.dsp.eq.config() != eq_cfg {
            self.dsp.eq.set_config(eq_cfg.clone());
        }
        self.dsp.loudness.enabled = loudness_norm;
        self.dsp.tempo.set_tempo(rate);
        self.dsp.volume = volume;
        let processed = self.dsp.process(&resampled);
        self.pending_pcm.extend_from_slice(&processed);
        self.drain_to_device()
    }

    fn drain_to_device(&mut self) -> usize {
        if self.device_lost {
            return 0;
        }
        let pad = match unsafe { self.client.GetCurrentPadding() } {
            Ok(p) => p,
            Err(e) => {
                if Self::is_device_lost_err(&e) {
                    self.device_lost = true;
                }
                return 0;
            }
        };
        let avail = self.buffer_frames.saturating_sub(pad) as usize;
        let have_frames = self.pending_pcm.len() / 2;
        let to_write = avail.min(have_frames);
        if to_write == 0 {
            return 0;
        }
        let ptr = match unsafe { self.render.GetBuffer(to_write as u32) } {
            Ok(p) => p,
            Err(e) => {
                if Self::is_device_lost_err(&e) {
                    self.device_lost = true;
                }
                return 0;
            }
        };
        let out_slice = unsafe {
            std::slice::from_raw_parts_mut(ptr as *mut f32, to_write * self.channels)
        };
        for f in 0..to_write {
            let l = self.pending_pcm[f * 2];
            let r = self.pending_pcm[f * 2 + 1];
            let base = f * self.channels;
            out_slice[base] = l;
            if self.channels >= 2 {
                out_slice[base + 1] = r;
            }
            for extra_ch in 2..self.channels {
                out_slice[base + extra_ch] = 0.0;
            }
        }
        if let Err(e) = unsafe { self.render.ReleaseBuffer(to_write as u32, 0) } {
            if Self::is_device_lost_err(&e) {
                self.device_lost = true;
            }
        }
        self.pending_pcm.drain(0..to_write * 2);
        to_write
    }
}

enum SessionInput {
    SingleUrl(String),
    DualUrl { video: String, audio: String },
    Memory(Vec<u8>),
}

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum VideoPixelFormat {
    Bgra,
    Nv12,
    P010,
}

struct OpenedReader {
    reader: IMFSourceReader,
    has_video: bool,
    pix_fmt: VideoPixelFormat,
    color_meta: ColorMeta,
    coded_w: u32,
    coded_h: u32,
    width: u32,
    height: u32,
    default_stride: i32,
    duration_us: i64,
    interval_us: i64,
    has_audio: bool,
    audio_sr: u32,
    audio_ch: usize,
    is_live: bool,
}

#[derive(Clone, Copy)]
enum ReaderDecodeMode {
    /// Stage A: DXVA hardware decode on shared D3D11 device + Advanced Video Processing (zero-copy GPU).
    DxgiHardware,
    /// Stage B: Hardware transforms + standard MF video processing (no D3D_MANAGER conflict).
    HwVideoProc,
    /// Stage C: Pure MF software video processing fallback (universal codec compatibility).
    SwVideoProc,
}

fn create_mf_reader_with_mode(
    src_obj: &ResolvedInput,
    device: Option<&ID3D11Device>,
    mode: ReaderDecodeMode,
) -> Result<IMFSourceReader, String> {
    let mut attrs = None;
    unsafe {
        MFCreateAttributes(&mut attrs, 4).map_err(|e| format!("MFCreateAttributes: {e}"))?;
        let a = attrs.as_ref().unwrap();
        match mode {
            ReaderDecodeMode::DxgiHardware => {
                if let Some(dev) = device {
                    let mut reset_token = 0u32;
                    let mut mgr = None;
                    MFCreateDXGIDeviceManager(&mut reset_token, &mut mgr)
                        .map_err(|e| format!("MFCreateDXGIDeviceManager: {e}"))?;
                    if let Some(m) = mgr.as_ref() {
                        m.ResetDevice(dev, reset_token)
                            .map_err(|e| format!("DXGIDeviceManager::ResetDevice: {e}"))?;
                        let _ = a.SetUnknown(&MF_SOURCE_READER_D3D_MANAGER, m);
                    }
                    // CRITICAL: MF_SOURCE_READER_D3D_MANAGER MUST be paired with
                    // MF_SOURCE_READER_ENABLE_ADVANCED_VIDEO_PROCESSING (NOT ENABLE_VIDEO_PROCESSING,
                    // which causes E_INVALIDARG 0x80070057!).
                    let _ = a.SetUINT32(&MF_SOURCE_READER_ENABLE_ADVANCED_VIDEO_PROCESSING, 1);
                    let _ = a.SetUINT32(&MF_READWRITE_ENABLE_HARDWARE_TRANSFORMS, 1);
                } else {
                    let _ = a.SetUINT32(&MF_SOURCE_READER_ENABLE_VIDEO_PROCESSING, 1);
                    let _ = a.SetUINT32(&MF_READWRITE_ENABLE_HARDWARE_TRANSFORMS, 1);
                }
            }
            ReaderDecodeMode::HwVideoProc => {
                let _ = a.SetUINT32(&MF_SOURCE_READER_ENABLE_VIDEO_PROCESSING, 1);
                let _ = a.SetUINT32(&MF_READWRITE_ENABLE_HARDWARE_TRANSFORMS, 1);
            }
            ReaderDecodeMode::SwVideoProc => {
                let _ = a.SetUINT32(&MF_SOURCE_READER_ENABLE_VIDEO_PROCESSING, 1);
            }
        }
    }

    match src_obj {
        ResolvedInput::ByteSource(src) => {
            let bs = XoComByteStream::create(src.clone())
                .map_err(|e| format!("XoComByteStream::create: {e}"))?;
            unsafe {
                MFCreateSourceReaderFromByteStream(&bs, attrs.as_ref())
                    .map_err(|e| format!("MFCreateSourceReaderFromByteStream: {e}"))
            }
        }
        ResolvedInput::DirectUrl(url) => unsafe {
            MFCreateSourceReaderFromURL(&HSTRING::from(url.as_str()), attrs.as_ref())
                .map_err(|e| format!("MFCreateSourceReaderFromURL: {e}"))
        },
    }
}

enum ResolvedInput {
    ByteSource(Arc<dyn XoByteSource>),
    DirectUrl(String),
}

enum EitherSource<'a> {
    Url(&'a str),
    PreResolved {
        url: &'a str,
        resolved: Result<Option<Arc<dyn XoByteSource>>, String>,
    },
    Memory(Vec<u8>),
}

fn read_video_type_info(
    reader: &IMFSourceReader,
    pix_fmt: VideoPixelFormat,
) -> Option<(u32, u32, u32, u32, i32, i64, ColorMeta)> {
    let cur_vtype =
        unsafe { reader.GetCurrentMediaType(MF_SOURCE_READER_FIRST_VIDEO_STREAM.0 as u32).ok()? };
    let size_packed = unsafe { cur_vtype.GetUINT64(&MF_MT_FRAME_SIZE).unwrap_or(0) };
    let coded_w = (size_packed >> 32) as u32;
    let coded_h = (size_packed & 0xFFFF_FFFF) as u32;
    if coded_w == 0 || coded_h == 0 {
        return None;
    }
    let mut disp_w = coded_w;
    let mut disp_h = coded_h;
    #[repr(C)]
    #[derive(Default)]
    struct MfArea {
        off_x: [u16; 2],
        off_y: [u16; 2],
        cx: i32,
        cy: i32,
    }
    let mut area = MfArea::default();
    let area_bytes = unsafe {
        std::slice::from_raw_parts_mut(
            (&mut area as *mut MfArea) as *mut u8,
            std::mem::size_of::<MfArea>(),
        )
    };
    let mut blob_len = 0u32;
    if unsafe {
        cur_vtype
            .GetBlob(&MF_MT_MINIMUM_DISPLAY_APERTURE, area_bytes, Some(&mut blob_len))
            .is_ok()
    } && area.cx > 0
        && area.cy > 0
        && (area.cx as u32) <= coded_w
        && (area.cy as u32) <= coded_h
    {
        disp_w = area.cx as u32;
        disp_h = area.cy as u32;
    }
    let fallback_stride = match pix_fmt {
        VideoPixelFormat::Nv12 => coded_w as i32,
        VideoPixelFormat::P010 => (coded_w * 2) as i32,
        VideoPixelFormat::Bgra => (coded_w * 4) as i32,
    };
    let default_stride = unsafe {
        cur_vtype
            .GetUINT32(&MF_MT_DEFAULT_STRIDE)
            .map(|v| v as i32)
            .unwrap_or(fallback_stride)
    };
    let mut interval_us = 16_667i64;
    let fps_packed = unsafe { cur_vtype.GetUINT64(&MF_MT_FRAME_RATE).unwrap_or(0) };
    let fps_num = (fps_packed >> 32) as i64;
    let fps_den = (fps_packed & 0xFFFF_FFFF) as i64;
    if fps_num > 0 && fps_den > 0 {
        interval_us = ((1_000_000 * fps_den) / fps_num).clamp(4_000, 100_000);
    }
    let mut color_meta = ColorMeta::default_for(disp_h, pix_fmt == VideoPixelFormat::P010);
    if let Ok(mat) = unsafe { cur_vtype.GetUINT32(&MF_MT_YUV_MATRIX) } {
        color_meta.matrix_id = match mat {
            1 => 1, // MFVideoTransferMatrix_BT709
            2 => 0, // MFVideoTransferMatrix_BT601
            4 | 5 => 2, // MFVideoTransferMatrix_BT2020_10 / BT2020_12
            _ => color_meta.matrix_id,
        };
    }
    if let Ok(nr) = unsafe { cur_vtype.GetUINT32(&MF_MT_VIDEO_NOMINAL_RANGE) } {
        color_meta.full_range = nr == 1; // MFNominalRange_0_255
    }
    if let Ok(tf) = unsafe { cur_vtype.GetUINT32(&MF_MT_TRANSFER_FUNCTION) } {
        color_meta.hdr_mode = match tf {
            15 => 1, // MFVideoTransFunc_2084 (HDR10 PQ)
            16 => 2, // MFVideoTransFunc_HLG
            _ => 0,
        };
    }
    Some((coded_w, coded_h, disp_w, disp_h, default_stride, interval_us, color_meta))
}

fn try_configure_reader_once(
    resolved: &ResolvedInput,
    is_live: bool,
    device: Option<&ID3D11Device>,
    mode: ReaderDecodeMode,
    want_video: bool,
    want_audio: bool,
) -> Result<OpenedReader, String> {
    let reader = create_mf_reader_with_mode(resolved, device, mode)?;

    // Configure decoded video format: NV12 first (native DXVA output for H.264/HEVC/AV1,
    // converted on GPU by our HLSL shader!), then RGB32 / ARGB32 fallback.
    let mut has_video = false;
    let mut pix_fmt = VideoPixelFormat::Bgra;
    let mut color_meta = ColorMeta::default_for(1080, false);
    let mut coded_w = 0u32;
    let mut coded_h = 0u32;
    let mut width = 0u32;
    let mut height = 0u32;
    let mut default_stride = 0i32;
    let mut interval_us = 16_667i64;
    let mut video_err = String::new();

    if want_video {
        let candidates = [
            (&MFVideoFormat_NV12, VideoPixelFormat::Nv12, "NV12"),
            (&MFVideoFormat_P010, VideoPixelFormat::P010, "P010"),
            (&MFVideoFormat_RGB32, VideoPixelFormat::Bgra, "RGB32"),
            (&MFVideoFormat_ARGB32, VideoPixelFormat::Bgra, "ARGB32"),
        ];
        let mut negotiated = false;
        for (subtype, pf, label) in candidates {
            if let Ok(vtype) = unsafe { MFCreateMediaType() } {
                let _ = unsafe { vtype.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video) };
                let _ = unsafe { vtype.SetGUID(&MF_MT_SUBTYPE, subtype) };
                match unsafe {
                    reader.SetCurrentMediaType(
                        MF_SOURCE_READER_FIRST_VIDEO_STREAM.0 as u32,
                        None,
                        &vtype,
                    )
                } {
                    Ok(()) => {
                        pix_fmt = pf;
                        negotiated = true;
                        break;
                    }
                    Err(e) => {
                        if !video_err.is_empty() {
                            video_err.push_str("; ");
                        }
                        video_err.push_str(&format!("{label}:{e}"));
                    }
                }
            }
        }
        if negotiated {
            if let Some((cw, ch, dw, dh, stride, iv, cm)) = read_video_type_info(&reader, pix_fmt) {
                has_video = true;
                coded_w = cw;
                coded_h = ch;
                width = dw;
                height = dh;
                default_stride = stride;
                interval_us = iv;
                color_meta = cm;
            }
        }
    } else {
        unsafe {
            let _ = reader.SetStreamSelection(MF_SOURCE_READER_FIRST_VIDEO_STREAM.0 as u32, false);
        }
    }

    // Configure decoded audio format: request IEEE Float32 WITHOUT forcing sample rate/channels
    // so 44.1kHz / 48kHz / mono / 5.1 sources negotiate reliably, then resample in WasapiAudioSink.
    let mut has_audio = false;
    let mut audio_sr = 48_000u32;
    let mut audio_ch = 2usize;

    if want_audio {
        unsafe {
            if let Ok(atype) = MFCreateMediaType() {
                let _ = atype.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Audio);
                let _ = atype.SetGUID(&MF_MT_SUBTYPE, &MFAudioFormat_Float);
                if reader
                    .SetCurrentMediaType(MF_SOURCE_READER_FIRST_AUDIO_STREAM.0 as u32, None, &atype)
                    .is_ok()
                {
                    has_audio = true;
                    if let Ok(cur_a) =
                        reader.GetCurrentMediaType(MF_SOURCE_READER_FIRST_AUDIO_STREAM.0 as u32)
                    {
                        audio_sr = cur_a
                            .GetUINT32(&MF_MT_AUDIO_SAMPLES_PER_SECOND)
                            .unwrap_or(48_000)
                            .clamp(8_000, 192_000);
                        audio_ch = cur_a
                            .GetUINT32(&MF_MT_AUDIO_NUM_CHANNELS)
                            .unwrap_or(2)
                            .clamp(1, 8) as usize;
                    }
                }
            }
        }
    } else {
        unsafe {
            let _ = reader.SetStreamSelection(MF_SOURCE_READER_FIRST_AUDIO_STREAM.0 as u32, false);
        }
    }

    if !has_video && !has_audio {
        return Err(format!(
            "no decodable track (video=[{video_err}])"
        ));
    }

    // Read media duration (100ns -> microseconds); live streams report 0
    let duration_us = if is_live {
        0
    } else {
        unsafe {
            reader
                .GetPresentationAttribute(MF_SOURCE_READER_MEDIASOURCE.0 as u32, &MF_PD_DURATION)
                .ok()
                .and_then(|pv| i64::try_from(&pv).ok())
                .map(|hns| hns / 10)
                .unwrap_or(0)
        }
    };

    Ok(OpenedReader {
        reader,
        has_video,
        pix_fmt,
        color_meta,
        coded_w,
        coded_h,
        width,
        height,
        default_stride,
        duration_us,
        interval_us,
        has_audio,
        audio_sr,
        audio_ch,
        is_live,
    })
}

fn configure_source_reader(
    src: EitherSource<'_>,
    device: Option<&ID3D11Device>,
    want_video: bool,
    want_audio: bool,
    ctrl: &Arc<SharedControl>,
) -> Result<OpenedReader, String> {
    let mut resolve_note = String::new();
    let (resolved, is_live) = match src {
        EitherSource::Memory(bytes) => {
            let s: Arc<dyn XoByteSource> = Arc::new(MemoryByteSource::new(bytes));
            ctrl.sources.lock().push(s.clone());
            (ResolvedInput::ByteSource(s), false)
        }
        EitherSource::Url(url) => match resolve_stream_source(url) {
            Ok(Some(s)) => {
                let live = !s.is_seekable();
                resolve_note = format!(
                    "bs(mime={},len={:?},seek={})",
                    s.content_type(),
                    s.len(),
                    s.is_seekable()
                );
                ctrl.sources.lock().push(s.clone());
                (ResolvedInput::ByteSource(s), live)
            }
            Ok(None) => {
                resolve_note = "direct-url".into();
                (ResolvedInput::DirectUrl(url.to_string()), false)
            }
            Err(e) => {
                resolve_note = format!("resolve-err({e})");
                (ResolvedInput::DirectUrl(url.to_string()), false)
            }
        },
        EitherSource::PreResolved { url, resolved } => match resolved {
            Ok(Some(s)) => {
                let live = !s.is_seekable();
                resolve_note = format!(
                    "bs(mime={},len={:?},seek={})",
                    s.content_type(),
                    s.len(),
                    s.is_seekable()
                );
                ctrl.sources.lock().push(s.clone());
                (ResolvedInput::ByteSource(s), live)
            }
            Ok(None) => {
                resolve_note = "direct-url".into();
                (ResolvedInput::DirectUrl(url.to_string()), false)
            }
            Err(e) => {
                resolve_note = format!("resolve-err({e})");
                (ResolvedInput::DirectUrl(url.to_string()), false)
            }
        },
    };

    let modes: &[ReaderDecodeMode] = if want_video && device.is_some() {
        &[
            ReaderDecodeMode::DxgiHardware,
            ReaderDecodeMode::HwVideoProc,
            ReaderDecodeMode::SwVideoProc,
        ]
    } else {
        &[ReaderDecodeMode::HwVideoProc, ReaderDecodeMode::SwVideoProc]
    };

    let mut stage_errs = Vec::new();
    for &mode in modes {
        let tag = match mode {
            ReaderDecodeMode::DxgiHardware => "dxgi",
            ReaderDecodeMode::HwVideoProc => "hw",
            ReaderDecodeMode::SwVideoProc => "sw",
        };
        match try_configure_reader_once(&resolved, is_live, device, mode, want_video, want_audio) {
            Ok(opened) => {
                if want_video && !opened.has_video && !matches!(mode, ReaderDecodeMode::SwVideoProc) {
                    stage_errs.push(format!("{tag}:no-video"));
                    continue;
                }
                return Ok(opened);
            }
            Err(e) => {
                stage_errs.push(format!("{tag}:{e}"));
            }
        }
    }
    Err(format!("[{resolve_note}] {}", stage_errs.join(" | ")))
}

enum DecodedVideoFrame {
    StagedSrv {
        srv: ID3D11ShaderResourceView,
        #[allow(dead_code)]
        tex: ID3D11Texture2D,
        w: u32,
        h: u32,
    },
    StagedGpu {
        w: u32,
        h: u32,
    },
    Gpu {
        #[allow(dead_code)]
        sample: IMFSample,
        tex: ID3D11Texture2D,
        subresource: u32,
        w: u32,
        h: u32,
    },
    CpuBgra {
        bgra: Vec<u8>,
        stride: u32,
        w: u32,
        h: u32,
    },
    CpuNv12 {
        y: Vec<u8>,
        uv: Vec<u8>,
        coded_w: u32,
        coded_h: u32,
        w: u32,
        h: u32,
        stride: u32,
    },
}

fn extract_video_frame(
    sample: IMFSample,
    pix_fmt: VideoPixelFormat,
    coded_w: u32,
    coded_h: u32,
    disp_w: u32,
    disp_h: u32,
    default_stride: i32,
) -> Option<DecodedVideoFrame> {
    // Fast path 1: Zero-copy D3D11 GPU texture via IMFDXGIBuffer (keep IMFSample alive!)
    if let Ok(buf) = unsafe { sample.GetBufferByIndex(0) } {
        if let Ok(dxgi_buf) = buf.cast::<IMFDXGIBuffer>() {
            let mut tex_opt: Option<ID3D11Texture2D> = None;
            let got = unsafe {
                dxgi_buf.GetResource(
                    &ID3D11Texture2D::IID,
                    (&mut tex_opt as *mut Option<ID3D11Texture2D>) as *mut *mut c_void,
                )
            };
            if got.is_ok() {
                if let Some(tex) = tex_opt {
                    let sub = unsafe { dxgi_buf.GetSubresourceIndex().unwrap_or(0) };
                    return Some(DecodedVideoFrame::Gpu {
                        sample,
                        tex,
                        subresource: sub,
                        w: disp_w,
                        h: disp_h,
                    });
                }
            }
        }
    }
    extract_cpu_video_frame(
        &sample,
        pix_fmt,
        coded_w,
        coded_h,
        disp_w,
        disp_h,
        default_stride,
    )
}

fn extract_cpu_video_frame(
    sample: &IMFSample,
    pix_fmt: VideoPixelFormat,
    coded_w: u32,
    coded_h: u32,
    disp_w: u32,
    disp_h: u32,
    default_stride: i32,
) -> Option<DecodedVideoFrame> {
    // Fast path 2: IMF2DBuffer::Lock2D
    if let Ok(buf) = unsafe { sample.GetBufferByIndex(0) } {
        if let Ok(buf2d) = buf.cast::<IMF2DBuffer>() {
            let mut scan0 = std::ptr::null_mut();
            let mut pitch = 0i32;
            if unsafe { buf2d.Lock2D(&mut scan0, &mut pitch).is_ok() } && !scan0.is_null() && pitch != 0 {
                if pix_fmt == VideoPixelFormat::Nv12 {
                    let abs_pitch = pitch.unsigned_abs() as usize;
                    let y_rows = coded_h.max(disp_h) as usize;
                    let uv_rows = (y_rows + 1) / 2;
                    let y_len = abs_pitch * y_rows;
                    let uv_len = abs_pitch * uv_rows;
                    let mut y = vec![0u8; y_len];
                    let mut uv = vec![0u8; uv_len];
                    for row in 0..y_rows {
                        let src_ptr = unsafe { scan0.offset((row as isize) * (pitch as isize)) };
                        let srow = unsafe { std::slice::from_raw_parts(src_ptr, abs_pitch) };
                        y[row * abs_pitch..(row + 1) * abs_pitch].copy_from_slice(srow);
                    }
                    let uv_base = unsafe { scan0.offset((y_rows as isize) * (pitch as isize)) };
                    for row in 0..uv_rows {
                        let src_ptr = unsafe { uv_base.offset((row as isize) * (pitch as isize)) };
                        let srow = unsafe { std::slice::from_raw_parts(src_ptr, abs_pitch) };
                        uv[row * abs_pitch..(row + 1) * abs_pitch].copy_from_slice(srow);
                    }
                    let _ = unsafe { buf2d.Unlock2D() };
                    return Some(DecodedVideoFrame::CpuNv12 {
                        y,
                        uv,
                        coded_w,
                        coded_h,
                        w: disp_w,
                        h: disp_h,
                        stride: abs_pitch as u32,
                    });
                } else if pix_fmt == VideoPixelFormat::P010 {
                    // Downshift 16-bit LE MSB-aligned P010 (10-bit HDR) -> 8-bit NV12 planes
                    let abs_pitch = pitch.unsigned_abs() as usize;
                    let stride8 = (abs_pitch / 2).max(coded_w.max(disp_w) as usize);
                    let y_rows = coded_h.max(disp_h) as usize;
                    let uv_rows = (y_rows + 1) / 2;
                    let mut y = vec![0u8; stride8 * y_rows];
                    let mut uv = vec![0u8; stride8 * uv_rows];
                    let cols = (abs_pitch / 2).min(stride8);
                    for row in 0..y_rows {
                        let src_ptr = unsafe { scan0.offset((row as isize) * (pitch as isize)) };
                        let srow = unsafe { std::slice::from_raw_parts(src_ptr, abs_pitch) };
                        let drow = &mut y[row * stride8..row * stride8 + cols];
                        for x in 0..cols {
                            drow[x] = srow[x * 2 + 1]; // high byte of LE u16 = top 8 bits of 10-bit Y
                        }
                    }
                    let uv_base = unsafe { scan0.offset((y_rows as isize) * (pitch as isize)) };
                    for row in 0..uv_rows {
                        let src_ptr = unsafe { uv_base.offset((row as isize) * (pitch as isize)) };
                        let srow = unsafe { std::slice::from_raw_parts(src_ptr, abs_pitch) };
                        let drow = &mut uv[row * stride8..row * stride8 + cols];
                        for x in 0..cols {
                            drow[x] = srow[x * 2 + 1];
                        }
                    }
                    let _ = unsafe { buf2d.Unlock2D() };
                    return Some(DecodedVideoFrame::CpuNv12 {
                        y,
                        uv,
                        coded_w,
                        coded_h,
                        w: disp_w,
                        h: disp_h,
                        stride: stride8 as u32,
                    });
                } else {
                    let row_bytes = (disp_w as usize) * 4;
                    let mut out = vec![0u8; row_bytes * (disp_h as usize)];
                    let abs_pitch = pitch.unsigned_abs() as usize;
                    let copy_w = row_bytes.min(abs_pitch);
                    for row in 0..(disp_h as usize) {
                        let src_ptr = unsafe { scan0.offset((row as isize) * (pitch as isize)) };
                        let srow = unsafe { std::slice::from_raw_parts(src_ptr, copy_w) };
                        let d_off = row * row_bytes;
                        out[d_off..d_off + copy_w].copy_from_slice(srow);
                    }
                    let _ = unsafe { buf2d.Unlock2D() };
                    return Some(DecodedVideoFrame::CpuBgra {
                        bgra: out,
                        stride: row_bytes as u32,
                        w: disp_w,
                        h: disp_h,
                    });
                }
            }
        }
    }

    // Fallback path 3: Contiguous CPU buffer
    let buf = unsafe { sample.ConvertToContiguousBuffer().ok()? };
    let mut ptr = std::ptr::null_mut();
    let mut cur_len = 0u32;
    if unsafe { buf.Lock(&mut ptr, None, Some(&mut cur_len)).is_err() } || ptr.is_null() {
        return None;
    }
    let raw = unsafe { std::slice::from_raw_parts(ptr as *const u8, cur_len as usize) };
    if pix_fmt == VideoPixelFormat::Nv12 {
        let stride = if default_stride > 0 {
            default_stride as usize
        } else {
            coded_w.max(disp_w) as usize
        };
        let y_rows = coded_h.max(disp_h) as usize;
        let uv_rows = (y_rows + 1) / 2;
        let y_end = stride * y_rows;
        let uv_end = y_end + stride * uv_rows;
        if raw.len() < uv_end {
            let _ = unsafe { buf.Unlock() };
            return None;
        }
        let y = raw[..y_end].to_vec();
        let uv = raw[y_end..uv_end].to_vec();
        let _ = unsafe { buf.Unlock() };
        return Some(DecodedVideoFrame::CpuNv12 {
            y,
            uv,
            coded_w,
            coded_h,
            w: disp_w,
            h: disp_h,
            stride: stride as u32,
        });
    }
    if pix_fmt == VideoPixelFormat::P010 {
        let stride16 = if default_stride > 0 {
            default_stride as usize
        } else {
            (coded_w.max(disp_w) as usize) * 2
        };
        let y_rows = coded_h.max(disp_h) as usize;
        let uv_rows = (y_rows + 1) / 2;
        let y_end = stride16 * y_rows;
        let uv_end = y_end + stride16 * uv_rows;
        if raw.len() < uv_end {
            let _ = unsafe { buf.Unlock() };
            return None;
        }
        let stride8 = stride16 / 2;
        let mut y = vec![0u8; stride8 * y_rows];
        let mut uv = vec![0u8; stride8 * uv_rows];
        for row in 0..y_rows {
            let srow = &raw[row * stride16..(row + 1) * stride16];
            let drow = &mut y[row * stride8..(row + 1) * stride8];
            for x in 0..stride8 {
                drow[x] = srow[x * 2 + 1];
            }
        }
        for row in 0..uv_rows {
            let srow = &raw[y_end + row * stride16..y_end + (row + 1) * stride16];
            let drow = &mut uv[row * stride8..(row + 1) * stride8];
            for x in 0..stride8 {
                drow[x] = srow[x * 2 + 1];
            }
        }
        let _ = unsafe { buf.Unlock() };
        return Some(DecodedVideoFrame::CpuNv12 {
            y,
            uv,
            coded_w,
            coded_h,
            w: disp_w,
            h: disp_h,
            stride: stride8 as u32,
        });
    }

    let row_bytes = (disp_w as usize) * 4;
    let abs_stride = if default_stride != 0 {
        default_stride.unsigned_abs() as usize
    } else {
        (raw.len() / (disp_h.max(1) as usize)).max(row_bytes)
    };
    let out = if default_stride < 0 {
        let mut flipped = vec![0u8; row_bytes * (disp_h as usize)];
        let rows_total = coded_h.max(disp_h) as usize;
        for row in 0..(disp_h as usize) {
            let sy = (rows_total - 1).saturating_sub(row);
            let s_off = sy * abs_stride;
            let d_off = row * row_bytes;
            if s_off + row_bytes <= raw.len() {
                flipped[d_off..d_off + row_bytes].copy_from_slice(&raw[s_off..s_off + row_bytes]);
            }
        }
        let _ = unsafe { buf.Unlock() };
        return Some(DecodedVideoFrame::CpuBgra {
            bgra: flipped,
            stride: row_bytes as u32,
            w: disp_w,
            h: disp_h,
        });
    } else {
        raw.to_vec()
    };
    let _ = unsafe { buf.Unlock() };
    Some(DecodedVideoFrame::CpuBgra {
        bgra: out,
        stride: abs_stride.max(row_bytes) as u32,
        w: disp_w,
        h: disp_h,
    })
}

unsafe impl Send for DecodedVideoFrame {}

struct SendOpenedReader(OpenedReader);
unsafe impl Send for SendOpenedReader {}

struct DecodedAudioChunk {
    pts_us: i64,
    samples: Vec<f32>,
    sr: u32,
    ch: usize,
}

struct DecodedVideoItem {
    pts_us: i64,
    frame: DecodedVideoFrame,
    decode_label: String,
    src_w: u32,
    src_h: u32,
}

struct AsyncDecodeState {
    video_q: VecDeque<DecodedVideoItem>,
    audio_q: VecDeque<DecodedAudioChunk>,
    video_eos: bool,
    audio_eos: bool,
    first_frame_err: Option<String>,
    seek_gen: u64,
    seek_target_us: i64,
}

struct AsyncDecodePipe {
    state: Mutex<AsyncDecodeState>,
    data_cv: Condvar,
    space_cv: Condvar,
}

impl AsyncDecodePipe {
    fn new(has_video: bool, has_audio: bool) -> Arc<Self> {
        Arc::new(Self {
            state: Mutex::new(AsyncDecodeState {
                video_q: VecDeque::with_capacity(5),
                audio_q: VecDeque::with_capacity(24),
                video_eos: !has_video,
                audio_eos: !has_audio,
                first_frame_err: None,
                seek_gen: 0,
                seek_target_us: 0,
            }),
            data_cv: Condvar::new(),
            space_cv: Condvar::new(),
        })
    }

    fn request_seek(&self, seek_us: i64, has_video: bool, has_audio: bool) {
        let mut s = self.state.lock();
        s.seek_gen = s.seek_gen.wrapping_add(1);
        s.seek_target_us = seek_us;
        s.video_q.clear();
        s.audio_q.clear();
        s.video_eos = !has_video;
        s.audio_eos = !has_audio;
        drop(s);
        self.space_cv.notify_all();
    }

    fn wake_all(&self) {
        self.space_cv.notify_all();
        self.data_cv.notify_all();
    }
}

fn describe_decode_label(pix_fmt: VideoPixelFormat, cm: ColorMeta, is_gpu: bool) -> String {
    let prefix = if is_gpu { "DXVA" } else { "CPU" };
    let fmt = match pix_fmt {
        VideoPixelFormat::P010 => "P010",
        VideoPixelFormat::Nv12 => "NV12",
        VideoPixelFormat::Bgra => "BGRA",
    };
    let hdr = match cm.hdr_mode {
        1 => " HDR10",
        2 => " HLG",
        _ => "",
    };
    format!("{prefix} {fmt}{hdr}")
}

fn run_async_decode_thread(
    primary_send: SendOpenedReader,
    dual_audio_send: Option<SendOpenedReader>,
    ctrl: Arc<SharedControl>,
    pipe: Arc<AsyncDecodePipe>,
) {
    let _ = unsafe { CoInitializeEx(None, COINIT_MULTITHREADED) };
    let primary = primary_send.0;
    let dual_audio = dual_audio_send.map(|s| s.0);

    let mut stager = match D3d11SrRenderer::new() {
        Ok(r) => r,
        Err(e) => {
            pipe.state.lock().first_frame_err = Some(format!("D3D11 stager init: {e}"));
            pipe.data_cv.notify_all();
            return;
        }
    };
    stager.color_meta = primary.color_meta;

    let has_video = primary.has_video;
    let pix_fmt = primary.pix_fmt;
    let mut coded_w = primary.coded_w;
    let mut coded_h = primary.coded_h;
    let mut src_w = primary.width;
    let mut src_h = primary.height;
    let mut default_stride = primary.default_stride;
    let is_live = primary.is_live;
    let has_audio = dual_audio
        .as_ref()
        .map(|a| a.has_audio)
        .unwrap_or(primary.has_audio);
    let mut audio_src_sr = dual_audio
        .as_ref()
        .map(|a| a.audio_sr)
        .unwrap_or(primary.audio_sr);
    let mut audio_src_ch = dual_audio
        .as_ref()
        .map(|a| a.audio_ch)
        .unwrap_or(primary.audio_ch);

    let video_reader = &primary.reader;
    let audio_reader = dual_audio
        .as_ref()
        .map(|a| &a.reader)
        .unwrap_or(&primary.reader);

    let mut applied_seek_gen = 0u64;
    let mut video_eos = !has_video;
    let mut audio_eos = !has_audio;
    let mut decoded_video_count = 0u64;
    // Frame-accurate seek fast-skip target (microseconds): after SetCurrentPosition lands
    // on an earlier IDR keyframe, skip GPU staging/uploading pre-target frames so -5s/+5s
    // lands dead-on the requested second even on 10s-GOP Douyin MP4s!
    let mut video_preroll_until_us: i64 = -1;
    let mut video_preroll_skipped: u32 = 0;
    let mut audio_preroll_until_us: i64 = -1;
    let mut audio_preroll_skipped: u32 = 0;

    // Live 60fps streams need >= 10 frames (~166ms) cushion to absorb 200-400ms
    // fMP4/FLV fragment bursts cleanly without periodic freeze-and-play stalls!
    let max_video_q: usize = if is_live { 10 } else { 4 };
    let max_audio_q: usize = if is_live { 32 } else { 20 };

    while !ctrl.closed.load(Ordering::Relaxed) {
        let (want_seek, need_audio, need_video) = {
            let mut s = pipe.state.lock();
            if s.seek_gen != applied_seek_gen {
                (Some((s.seek_gen, s.seek_target_us)), false, false)
            } else {
                let na = has_audio && !audio_eos && s.audio_q.len() < max_audio_q;
                let nv = has_video && !video_eos && s.video_q.len() < max_video_q;
                if !na && !nv {
                    pipe.space_cv.wait_for(&mut s, Duration::from_millis(10));
                    continue;
                }
                (None, na, nv)
            }
        };

        if let Some((seek_gen, seek_us)) = want_seek {
            if !is_live {
                let pos_100ns = seek_us.saturating_mul(10);
                let pv = PROPVARIANT::from(pos_100ns);
                unsafe {
                    let _ = video_reader.Flush(MF_SOURCE_READER_ALL_STREAMS.0 as u32);
                    if let Err(e) = video_reader.SetCurrentPosition(&windows::core::GUID::zeroed(), &pv) {
                        eprintln!("[xo-player] SetCurrentPosition(video, {seek_us}us) failed: {e}, retrying");
                        let pv_retry = PROPVARIANT::from(pos_100ns);
                        let _ = video_reader.SetCurrentPosition(&windows::core::GUID::zeroed(), &pv_retry);
                    }
                    if dual_audio.is_some() {
                        let pv2 = PROPVARIANT::from(pos_100ns);
                        let _ = audio_reader.Flush(MF_SOURCE_READER_ALL_STREAMS.0 as u32);
                        if let Err(e) = audio_reader.SetCurrentPosition(&windows::core::GUID::zeroed(), &pv2) {
                            eprintln!("[xo-player] SetCurrentPosition(audio, {seek_us}us) failed: {e}");
                        }
                    }
                }
                video_preroll_until_us = if seek_us > 120_000 { seek_us - 80_000 } else { -1 };
                video_preroll_skipped = 0;
                audio_preroll_until_us = if seek_us > 120_000 { seek_us - 80_000 } else { -1 };
                audio_preroll_skipped = 0;
            }
            applied_seek_gen = seek_gen;
            video_eos = !has_video;
            audio_eos = !has_audio;
            continue;
        }

        // Decode audio chunk ahead (keeps WASAPI fed even during 4K B-frame bursts!)
        if need_audio && !ctrl.closed.load(Ordering::Relaxed) {
            let mut flags = 0u32;
            let mut ts_100ns = 0i64;
            let mut sample = None;
            let hr = unsafe {
                audio_reader.ReadSample(
                    MF_SOURCE_READER_FIRST_AUDIO_STREAM.0 as u32,
                    0,
                    None,
                    Some(&mut flags),
                    Some(&mut ts_100ns),
                    Some(&mut sample),
                )
            };
            if hr.is_err() || (flags & (MF_SOURCE_READERF_ENDOFSTREAM.0 as u32)) != 0 {
                audio_eos = true;
                pipe.state.lock().audio_eos = true;
                pipe.data_cv.notify_all();
            } else {
                if (flags & (MF_SOURCE_READERF_CURRENTMEDIATYPECHANGED.0 as u32)) != 0 {
                    if let Ok(cur_a) = unsafe {
                        audio_reader.GetCurrentMediaType(MF_SOURCE_READER_FIRST_AUDIO_STREAM.0 as u32)
                    } {
                        audio_src_sr = unsafe {
                            cur_a
                                .GetUINT32(&MF_MT_AUDIO_SAMPLES_PER_SECOND)
                                .unwrap_or(audio_src_sr)
                                .clamp(8_000, 192_000)
                        };
                        audio_src_ch = unsafe {
                            cur_a
                                .GetUINT32(&MF_MT_AUDIO_NUM_CHANNELS)
                                .unwrap_or(audio_src_ch as u32)
                                .clamp(1, 8) as usize
                        };
                    }
                }
                if let Some(s) = sample {
                    let apts_us = ts_100ns / 10;
                    if audio_preroll_until_us > 0
                        && apts_us < audio_preroll_until_us
                        && audio_preroll_skipped < 600
                    {
                        audio_preroll_skipped += 1;
                    } else {
                        audio_preroll_until_us = -1;
                        if let Ok(buf) = unsafe { s.ConvertToContiguousBuffer() } {
                            let mut ptr = std::ptr::null_mut();
                            let mut cur_len = 0u32;
                            if unsafe { buf.Lock(&mut ptr, None, Some(&mut cur_len)).is_ok() } {
                                let count = (cur_len as usize) / 4;
                                let floats =
                                    unsafe { std::slice::from_raw_parts(ptr as *const f32, count) }
                                        .to_vec();
                                let _ = unsafe { buf.Unlock() };
                                let mut st = pipe.state.lock();
                                if st.seek_gen == applied_seek_gen {
                                    st.audio_q.push_back(DecodedAudioChunk {
                                        pts_us: apts_us,
                                        samples: floats,
                                        sr: audio_src_sr,
                                        ch: audio_src_ch,
                                    });
                                    drop(st);
                                    pipe.data_cv.notify_all();
                                }
                            }
                        }
                    }
                }
            }
        }

        // Decode & GPU-stage next video frame into triple-buffered `staged_pool` ahead of presentation!
        if need_video && !ctrl.closed.load(Ordering::Relaxed) {
            let mut flags = 0u32;
            let mut ts_100ns = 0i64;
            let mut sample = None;
            let hr = unsafe {
                video_reader.ReadSample(
                    MF_SOURCE_READER_FIRST_VIDEO_STREAM.0 as u32,
                    0,
                    None,
                    Some(&mut flags),
                    Some(&mut ts_100ns),
                    Some(&mut sample),
                )
            };
            if let Err(e) = hr {
                let mut st = pipe.state.lock();
                if decoded_video_count == 0 {
                    st.first_frame_err = Some(format!("ReadSample(video frame0): {e}"));
                }
                video_eos = true;
                st.video_eos = true;
                drop(st);
                pipe.data_cv.notify_all();
            } else if (flags & (MF_SOURCE_READERF_ENDOFSTREAM.0 as u32)) != 0 {
                video_eos = true;
                pipe.state.lock().video_eos = true;
                pipe.data_cv.notify_all();
            } else {
                if (flags & (MF_SOURCE_READERF_CURRENTMEDIATYPECHANGED.0 as u32)) != 0 {
                    if let Some((cw, ch, dw, dh, stride, iv, cm)) =
                        read_video_type_info(video_reader, pix_fmt)
                    {
                        coded_w = cw;
                        coded_h = ch;
                        src_w = dw;
                        src_h = dh;
                        default_stride = stride;
                        stager.color_meta = cm;
                        ctrl.interval_us.store(iv, Ordering::Relaxed);
                    }
                }
                if let Some(s) = sample {
                    let vpts_us = ts_100ns / 10;
                    // Fast-skip pre-target GOP frames on DXVA without GPU staging/rendering
                    // so -5s / +5s seeks land frame-accurately on long-GOP MP4s!
                    if video_preroll_until_us > 0
                        && vpts_us < video_preroll_until_us
                        && video_preroll_skipped < 360
                    {
                        video_preroll_skipped += 1;
                        continue;
                    }
                    video_preroll_until_us = -1;
                    if let Some(frame) = extract_video_frame(
                        s,
                        pix_fmt,
                        coded_w,
                        coded_h,
                        src_w,
                        src_h,
                        default_stride,
                    ) {
                        let (ready_frame, is_gpu) = match frame {
                            DecodedVideoFrame::Gpu {
                                sample: keep_alive,
                                tex,
                                subresource,
                                w,
                                h,
                            } => match stager.stage_gpu_tex_to_pool(&tex, subresource, w, h) {
                                Ok((st_tex, st_srv, sw, sh)) => (
                                    DecodedVideoFrame::StagedSrv {
                                        srv: st_srv,
                                        tex: st_tex,
                                        w: sw,
                                        h: sh,
                                    },
                                    true,
                                ),
                                Err(e) => {
                                    eprintln!("[xo-player] async GPU stage fallback to CPU: {e}");
                                    match extract_cpu_video_frame(
                                        &keep_alive,
                                        pix_fmt,
                                        coded_w,
                                        coded_h,
                                        src_w,
                                        src_h,
                                        default_stride,
                                    ) {
                                        Some(cpu_f) => (cpu_f, false),
                                        None => continue,
                                    }
                                }
                            },
                            other => (other, false),
                        };
                        decoded_video_count += 1;
                        let label = describe_decode_label(pix_fmt, stager.color_meta, is_gpu);
                        let mut st = pipe.state.lock();
                        if st.seek_gen == applied_seek_gen {
                            st.video_q.push_back(DecodedVideoItem {
                                pts_us: vpts_us,
                                frame: ready_frame,
                                decode_label: label,
                                src_w,
                                src_h,
                            });
                            drop(st);
                            pipe.data_cv.notify_all();
                        }
                    }
                }
            }
        }
    }
}

fn run_playback_loop(input: SessionInput, ctrl: Arc<SharedControl>) {
    let _ = unsafe { CoInitializeEx(None, COINIT_MULTITHREADED) };
    if let Err(e) = ensure_mf_started() {
        ctrl.set_failed(e);
        return;
    }

    struct SourceCleanupGuard {
        ctrl: Arc<SharedControl>,
    }
    impl Drop for SourceCleanupGuard {
        fn drop(&mut self) {
            for s in self.ctrl.sources.lock().drain(..) {
                s.close();
            }
        }
    }
    let _src_guard = SourceCleanupGuard { ctrl: ctrl.clone() };

    // Parallelize network stream probing/opening WITH D3D11 + WASAPI hardware init!
    let pre_resolve_single = match &input {
        SessionInput::SingleUrl(url) => {
            let u = url.clone();
            Some(std::thread::spawn(move || resolve_stream_source(&u)))
        }
        _ => None,
    };
    let pre_resolve_dual = match &input {
        SessionInput::DualUrl { video, audio } => {
            let vu = video.clone();
            let au = audio.clone();
            let vh = std::thread::spawn(move || resolve_stream_source(&vu));
            let ah = if !au.trim().is_empty() {
                Some(std::thread::spawn(move || resolve_stream_source(&au)))
            } else {
                None
            };
            Some((vh, ah))
        }
        _ => None,
    };

    let mut renderer = match D3d11SrRenderer::new() {
        Ok(r) => r,
        Err(e) => {
            ctrl.set_failed(format!("D3D11 init: {e}"));
            return;
        }
    };

    let mut audio = WasapiAudioSink::try_open();

    // Open single muxed reader OR synchronized Dual-Track DASH (video_reader + audio_reader)
    let (primary, dual_audio): (OpenedReader, Option<OpenedReader>) = match input {
        SessionInput::SingleUrl(url) => {
            let src_arg = match pre_resolve_single.and_then(|h| h.join().ok()) {
                Some(res) => EitherSource::PreResolved {
                    url: &url,
                    resolved: res,
                },
                None => EitherSource::Url(&url),
            };
            match configure_source_reader(src_arg, Some(&renderer.device), true, true, &ctrl) {
                Ok(r) => (r, None),
                Err(e) => {
                    ctrl.set_failed(format!("open failed: {e}"));
                    return;
                }
            }
        }
        SessionInput::Memory(bytes) => match configure_source_reader(
            EitherSource::Memory(bytes),
            Some(&renderer.device),
            true,
            true,
            &ctrl,
        ) {
            Ok(r) => (r, None),
            Err(e) => {
                ctrl.set_failed(format!("open mem failed: {e}"));
                return;
            }
        },
        SessionInput::DualUrl { video, audio: aurl } => {
            let (v_res, a_res) = match pre_resolve_dual {
                Some((vh, ah)) => (vh.join().ok(), ah.and_then(|h| h.join().ok())),
                None => (None, None),
            };
            let v_arg = match v_res {
                Some(res) => EitherSource::PreResolved {
                    url: &video,
                    resolved: res,
                },
                None => EitherSource::Url(&video),
            };
            let v_opened = match configure_source_reader(
                v_arg,
                Some(&renderer.device),
                true,
                false,
                &ctrl,
            ) {
                Ok(r) => r,
                Err(e) => {
                    ctrl.set_failed(format!("open dual video failed: {e}"));
                    return;
                }
            };
            let a_opened = if !aurl.trim().is_empty() {
                let a_arg = match a_res {
                    Some(res) => EitherSource::PreResolved {
                        url: &aurl,
                        resolved: res,
                    },
                    None => EitherSource::Url(&aurl),
                };
                configure_source_reader(a_arg, None, false, true, &ctrl).ok()
            } else {
                None
            };
            (v_opened, a_opened)
        }
    };

    let has_video = primary.has_video;
    let is_live = primary.is_live;
    let duration_us = primary
        .duration_us
        .max(dual_audio.as_ref().map(|a| a.duration_us).unwrap_or(0));
    let interval_us = primary.interval_us;
    let has_audio = dual_audio
        .as_ref()
        .map(|a| a.has_audio)
        .unwrap_or(primary.has_audio);

    ctrl.duration_us.store(duration_us, Ordering::Relaxed);
    ctrl.interval_us.store(interval_us, Ordering::Relaxed);

    // P0 #3: Launch dedicated async decode-ahead thread (triple-buffered GPU pre-staging + 20-chunk audio queue!)
    let decode_pipe = AsyncDecodePipe::new(has_video, has_audio);
    let decode_pipe_bg = decode_pipe.clone();
    let ctrl_dec = ctrl.clone();
    let send_primary = SendOpenedReader(primary);
    let send_dual = dual_audio.map(SendOpenedReader);
    let decode_worker = std::thread::Builder::new()
        .name("xo-decode".into())
        .spawn(move || {
            run_async_decode_thread(
                send_primary,
                send_dual,
                ctrl_dec,
                decode_pipe_bg,
            );
        })
        .ok();

    struct DecodeCleanupGuard {
        pipe: Arc<AsyncDecodePipe>,
        worker: Option<JoinHandle<()>>,
    }
    impl Drop for DecodeCleanupGuard {
        fn drop(&mut self) {
            self.pipe.wake_all();
            let _ = self.worker.take();
        }
    }
    let _dec_guard = DecodeCleanupGuard {
        pipe: decode_pipe.clone(),
        worker: decode_worker,
    };

    // Master A/V Sync clock anchored to monotonic wall time + audio playback progress
    let mut clock_anchor_wall = Instant::now();
    let mut clock_anchor_pts_us: i64 = 0;
    let mut clock_initialized = false;
    let mut last_audio_pts_us: i64 = 0;
    let mut last_presented_pts_us: i64 = -1;
    let mut consecutive_render_errs: u32 = 0;
    let mut consecutive_skips: u32 = 0;
    let mut live_catchup_rate: f64 = 1.0;
    let mut prev_rate: f64 = ctrl.rate();

    // Live diagnostic telemetry rolling window (#11)
    let mut diag_last_flush = Instant::now();
    let mut diag_fps_frames = 0u32;
    let mut diag_fps_val = 0.0f32;
    let mut diag_gpu_us = 0u32;
    let mut diag_av_sync_ms = 0.0f32;
    let mut diag_decode_mode = String::new();
    let mut diag_sr_pipeline = String::new();
    let mut diag_resolution = String::new();

    let mut cached_video: Option<DecodedVideoItem> = None;
    let mut seek_frame_pending = false;
    let mut seek_target_us: i64 = -1;
    let mut seek_was_backward = false;
    let mut post_seek_stale_drops: u32 = 0;
    let mut last_rendered_warp = current_smart_warp_milli();
    let mut last_rendered_sr_gen = SR_LIVE_GEN.load(Ordering::Acquire);

    while !ctrl.closed.load(Ordering::Relaxed) {
        // 1. Handle Seek request immediately (< 20ms async queue flush & jump across both tracks!)
        let seek_us = ctrl.seek_req_us.swap(-1, Ordering::AcqRel);
        if seek_us >= 0 && !is_live {
            let prev_pts = last_presented_pts_us.max(ctrl.position_us.load(Ordering::Relaxed));
            seek_was_backward = prev_pts >= 0 && seek_us + 500_000 < prev_pts;
            seek_target_us = seek_us;
            seek_frame_pending = has_video;
            post_seek_stale_drops = 0;
            decode_pipe.request_seek(seek_us, has_video, has_audio);
            if let Some(a) = audio.as_mut() {
                a.flush();
            }
            cached_video = None;
            clock_anchor_pts_us = seek_us;
            clock_anchor_wall = Instant::now();
            clock_initialized = true;
            last_audio_pts_us = seek_us;
            last_presented_pts_us = -1;
            consecutive_skips = 0;
            ctrl.set_clock_anchor(seek_us, clock_anchor_wall);
            if ctrl.state.load(Ordering::Relaxed) == STATE_ENDED {
                ctrl.state.store(STATE_READY, Ordering::Release);
            }
            ctrl.notify_waiters();
        }

        let playing = ctrl.playing.load(Ordering::Relaxed);
        // Automatic WASAPI audio hot-plug recovery (headphones/Bluetooth switch!)
        if let Some(a) = audio.as_ref() {
            if a.device_lost {
                eprintln!("[xo-player] audio device changed/lost, reopening WASAPI endpoint...");
                audio = WasapiAudioSink::try_open();
            }
        }
        if let Some(a) = audio.as_mut() {
            a.set_playing(playing && clock_initialized);
        }

        let first_frame_ready = !seek_frame_pending
            && (ctrl.frame_seq.load(Ordering::Relaxed) > 0 || (!has_video && clock_initialized));
        if !playing && first_frame_ready {
            // Live-update GPU Super-Resolution, Sharpness, Color Preset, Split-Compare,
            // and Smart Panorama Warp instantaneously (<0.3ms) even while paused!
            let cur_warp = current_smart_warp_milli();
            let cur_sr_gen = SR_LIVE_GEN.load(Ordering::Acquire);
            if (cur_warp != last_rendered_warp || cur_sr_gen != last_rendered_sr_gen)
                && renderer.last_input_srv.is_some()
                && renderer.last_src_w > 0
                && renderer.last_src_h > 0
            {
                let pcfg = ctrl.engine.current_config();
                let (sr_mode, sharpness, color_mode, _, gen_now) = resolve_live_sr(&pcfg);
                let srv = renderer.last_input_srv.clone();
                if let Ok((nt_handle, native_id, ow, oh, _)) = renderer.run_sr_pass_with_srv(
                    srv,
                    renderer.last_src_w,
                    renderer.last_src_h,
                    sr_mode,
                    sharpness,
                    color_mode,
                ) {
                    last_rendered_warp = cur_warp;
                    last_rendered_sr_gen = gen_now;
                    ctrl.publish_frame(nt_handle.0 as u64, native_id, ow, oh);
                    ctrl.notify_waiters();
                }
            }
            // Serve on-demand OCR/Screenshot readback cleanly even while paused!
            if ctrl.readback_req.swap(false, Ordering::AcqRel) {
                let last_idx = (renderer.next_slot + RING_SLOTS - 1) % RING_SLOTS;
                let mut rgba = Vec::new();
                if let Ok((rw, rh)) = renderer.copy_slot_to_rgba(last_idx, &mut rgba) {
                    let mut g = ctrl.last_rgba.lock();
                    *g = (rw, rh, rgba);
                    ctrl.readback_seq.fetch_add(1, Ordering::Release);
                }
            }
            // Re-anchor clock while paused so resuming continues smoothly without jumping
            clock_anchor_pts_us = ctrl.position_us.load(Ordering::Relaxed);
            clock_anchor_wall = Instant::now();
            ctrl.set_clock_anchor(clock_anchor_pts_us, clock_anchor_wall);
            std::thread::sleep(Duration::from_millis(8));
            continue;
        }

        let user_rate = ctrl.rate();
        let live_buf_bytes = if is_live {
            ctrl.sources
                .lock()
                .first()
                .and_then(|s| s.live_buffered_bytes())
                .unwrap_or(0)
        } else {
            0
        };
        // P1 #5: Live low-latency adaptive WSOLA catchup with wide hysteresis quiet zone
        // (128 KB .. 4.5 MB stays strictly 1.000x bypassing WSOLA so 60fps live playback
        // never thrashes the clock or micro-stutters between 400ms CDN fragment bursts!).
        let rate = if is_live && (user_rate - 1.0).abs() < 0.01 {
            let target = if live_buf_bytes > 4_500_000 {
                1.04
            } else if live_buf_bytes > 0 && live_buf_bytes < 64_000 {
                0.97
            } else if live_buf_bytes >= 128_000 && live_buf_bytes <= 3_500_000 {
                1.00
            } else {
                live_catchup_rate
            };
            live_catchup_rate += (target - live_catchup_rate) * 0.04;
            let clamped = live_catchup_rate.clamp(0.96, 1.06);
            if (clamped - 1.0).abs() < 0.006 {
                1.0
            } else {
                (clamped * 100.0).round() / 100.0
            }
        } else {
            live_catchup_rate = 1.0;
            user_rate
        };
        let volume = ctrl.volume();
        let pcfg = ctrl.engine.current_config();

        // Re-anchor presentation clock cleanly whenever playback speed changes meaningfully
        // (e.g. long-press Right Arrow 1.0x <-> 2.5x boost or quantized live catchup step).
        if (rate - prev_rate).abs() > 0.005 {
            if clock_initialized {
                let cur_pts = if !has_audio && last_presented_pts_us >= 0 {
                    last_presented_pts_us
                } else {
                    clock_anchor_pts_us
                        + ((clock_anchor_wall.elapsed().as_micros() as f64) * prev_rate) as i64
                };
                clock_anchor_pts_us = cur_pts;
                clock_anchor_wall = Instant::now();
                consecutive_skips = 0;
                if !ctrl.seek_in_flight.load(Ordering::Acquire) {
                    ctrl.set_clock_anchor(cur_pts, clock_anchor_wall);
                }
            }
            prev_rate = rate;
        }

        // 2. Pop pre-decoded audio PCM from async queue into WASAPI (zero blocking I/O!)
        let mut audio_eos_now = !has_audio;
        if has_audio {
            if let Some(a) = audio.as_mut() {
                a.drain_to_device();
                let target_audio_us = if is_live { 120_000 } else { 70_000 };
                let max_pulls = if is_live { 6 } else { 4 };
                let mut pulls = 0;
                while a.queued_duration_us() < target_audio_us
                    && pulls < max_pulls
                    && !ctrl.closed.load(Ordering::Relaxed)
                {
                    let popped = {
                        let mut st = decode_pipe.state.lock();
                        let item = st.audio_q.pop_front();
                        audio_eos_now = st.audio_eos && st.audio_q.is_empty();
                        item
                    };
                    let Some(chunk) = popped else {
                        break;
                    };
                    decode_pipe.space_cv.notify_one();
                    pulls += 1;
                    a.push_decoded_f32(
                        &chunk.samples,
                        chunk.sr,
                        chunk.ch,
                        &pcfg.eq,
                        pcfg.loudness_norm,
                        rate,
                        volume,
                    );
                    last_audio_pts_us = chunk.pts_us;
                    // Real-time WASAPI queue duration represents `queued_us * rate` of media PTS
                    // time after WSOLA time-stretching; scaling by `rate` eliminates ±100ms A/V
                    // clock snaps when toggling long-press 2.5x boost on and off!
                    let queued_media_us = ((a.queued_duration_us() as f64) * rate) as i64;
                    let heard_us = (chunk.pts_us - queued_media_us).max(0);
                    if !clock_initialized {
                        clock_anchor_pts_us = heard_us;
                        clock_anchor_wall = Instant::now();
                        clock_initialized = true;
                        ctrl.set_clock_anchor(clock_anchor_pts_us, clock_anchor_wall);
                    } else {
                        let wall_est = clock_anchor_pts_us
                            + ((clock_anchor_wall.elapsed().as_micros() as f64) * rate) as i64;
                        let drift = heard_us - wall_est;
                        if is_live {
                            // Live streams have 20-50ms AAC burst jitter: use a 75ms deadband
                            // with gentle 25% proportional nudge (hard-snap only on >400ms jump)
                            // so audio jitter NEVER jerks or freezes 60fps live video pacing!
                            if drift.abs() > 400_000 {
                                clock_anchor_pts_us = heard_us;
                                clock_anchor_wall = Instant::now();
                                ctrl.set_clock_anchor(clock_anchor_pts_us, clock_anchor_wall);
                            } else if drift.abs() > 75_000 {
                                clock_anchor_pts_us = wall_est + drift / 4;
                                clock_anchor_wall = Instant::now();
                                ctrl.set_clock_anchor(clock_anchor_pts_us, clock_anchor_wall);
                            }
                        } else if drift.abs() > 25_000 {
                            clock_anchor_pts_us = heard_us;
                            clock_anchor_wall = Instant::now();
                            ctrl.set_clock_anchor(clock_anchor_pts_us, clock_anchor_wall);
                        }
                    }
                    if !has_video {
                        ctrl.set_clock_anchor(heard_us, Instant::now());
                        ctrl.state.store(STATE_READY, Ordering::Release);
                        ctrl.notify_waiters();
                    }
                }
            } else {
                let mut st = decode_pipe.state.lock();
                st.audio_q.clear();
                audio_eos_now = st.audio_eos;
                drop(st);
                decode_pipe.space_cv.notify_one();
            }
        }

        // Pure-audio EOS / pacing branch
        if !has_video {
            if audio_eos_now {
                if !is_live && ctrl.loop_on.load(Ordering::Relaxed) {
                    ctrl.seek_req_us.store(0, Ordering::Release);
                } else {
                    ctrl.state.store(STATE_ENDED, Ordering::Release);
                    ctrl.notify_waiters();
                    std::thread::sleep(Duration::from_millis(16));
                }
            } else {
                std::thread::sleep(Duration::from_millis(4));
            }
            continue;
        }

        // 3. Pop pre-staged GPU video frame from async decode queue (ZERO decode stall on present thread!)
        let mut video_eos_now = false;
        let mut vq_depth = 0u32;
        if cached_video.is_none() {
            let mut st = decode_pipe.state.lock();
            if let Some(err) = st.first_frame_err.take() {
                drop(st);
                ctrl.set_failed(err);
                return;
            }
            while let Some(item) = st.video_q.pop_front() {
                // Guard against stale pre-seek DXVA reorder leftovers right after a backward seek
                if seek_frame_pending
                    && seek_was_backward
                    && post_seek_stale_drops < 6
                    && seek_target_us >= 0
                    && item.pts_us > seek_target_us + 2_000_000
                {
                    post_seek_stale_drops += 1;
                    continue;
                }
                // Only drop genuine short B-frame micro-reorder steps (<= 350ms).
                // Never drop larger backward discontinuities (> 350ms) such as post-seek keyframes!
                let back_us = if last_presented_pts_us >= 0 {
                    last_presented_pts_us - item.pts_us
                } else {
                    0
                };
                let is_stale_backwards = !is_live && back_us > 0 && back_us <= 350_000;
                if !is_stale_backwards {
                    cached_video = Some(item);
                    break;
                }
            }
            vq_depth = st.video_q.len() as u32;
            video_eos_now = st.video_eos && st.video_q.is_empty();
            if cached_video.is_none() && !video_eos_now {
                decode_pipe.data_cv.wait_for(&mut st, Duration::from_millis(4));
            }
            drop(st);
            if cached_video.is_some() {
                decode_pipe.space_cv.notify_one();
            }
        } else {
            vq_depth = decode_pipe.state.lock().video_q.len() as u32;
        }

        // 4. Present video frame when its PTS reaches master clock (via D3D11 10/14-Tap 4K HLSL shader!)
        if let Some(item) = cached_video.take() {
            let vpts_us = item.pts_us;
            if !clock_initialized {
                clock_anchor_pts_us = vpts_us;
                clock_anchor_wall = Instant::now();
                clock_initialized = true;
                ctrl.set_clock_anchor(clock_anchor_pts_us, clock_anchor_wall);
                if let Some(a) = audio.as_mut() {
                    a.set_playing(playing);
                }
            }

            let now_pts_us = clock_anchor_pts_us
                + ((clock_anchor_wall.elapsed().as_micros() as f64) * rate) as i64;
            let mut delta_us = vpts_us - now_pts_us;
            diag_av_sync_ms = (delta_us as f32) / 1000.0;

            if is_live && (!has_audio || delta_us.abs() > 2_000_000) {
                // On live streams with audio, Audio is the sole smooth master clock:
                // NEVER let minor 150ms video/audio mux skew overwrite clock_anchor_pts_us
                // (which caused an infinite ping-pong freeze loop with audio clock sync!).
                // Only re-anchor on genuine >2s stream discontinuity or video-only streams.
                if !has_audio && delta_us.abs() > 400_000 || delta_us.abs() > 2_000_000 {
                    clock_anchor_pts_us = vpts_us;
                    clock_anchor_wall = Instant::now();
                    ctrl.set_clock_anchor(clock_anchor_pts_us, clock_anchor_wall);
                    if delta_us.abs() > 2_000_000 {
                        last_presented_pts_us = -1;
                    }
                    delta_us = 0;
                }
            } else if !is_live
                && (delta_us > 1_200_000
                    || (seek_frame_pending && (delta_us > 500_000 || !has_audio)))
            {
                // Never freeze the picture for multiple seconds when video is ahead of
                // the audio/wall clock after a seek (or across an MP4 edit-list gap)!
                clock_anchor_pts_us = vpts_us;
                clock_anchor_wall = Instant::now();
                ctrl.set_clock_anchor(clock_anchor_pts_us, clock_anchor_wall);
                delta_us = 0;
            }

            let is_opening_frame = ctrl.frame_seq.load(Ordering::Relaxed) == 0 || seek_frame_pending;
            if !is_opening_frame && delta_us > 1_500 {
                cached_video = Some(item);
                let real_wait_us = ((delta_us as f64) / rate) as i64;
                if real_wait_us > 4_000 {
                    let sleep_ms = ((real_wait_us - 2_000) / 1000).clamp(1, 5) as u64;
                    std::thread::sleep(Duration::from_millis(sleep_ms));
                } else {
                    std::thread::yield_now();
                }
                continue;
            }

            let late_thresh = if is_live { -350_000 } else { -100_000 };
            let max_skips = if is_live {
                1
            } else if delta_us < -500_000 {
                12
            } else {
                2
            };
            let skip_late = delta_us < late_thresh
                && !is_opening_frame
                && consecutive_skips < max_skips;
            if !skip_late {
                consecutive_skips = 0;
                let (sr_mode, sharpness, color_mode, _, sr_gen_now) = resolve_live_sr(&pcfg);
                let want_readback = ctrl.readback_req.swap(false, Ordering::AcqRel);
                let mut cap_guard = if want_readback {
                    Some(ctrl.last_rgba.lock())
                } else {
                    None
                };
                let gpu_t0 = Instant::now();
                let (out_w_est, out_h_est) =
                    compute_sr_output_size(item.src_w, item.src_h, sr_mode);
                let native_hi =
                    out_w_est == item.src_w && out_h_est == item.src_h && item.src_w.max(item.src_h) >= 2560;
                diag_sr_pipeline = match sr_mode {
                    SrMode::Off => "原生直出".into(),
                    SrMode::Tap14 => "14-Tap 旗舰 4K".into(),
                    SrMode::Tap10 if native_hi => "5-Tap 4K RCAS".into(),
                    SrMode::Tap10 => "10-Tap 极速 4K".into(),
                };
                diag_decode_mode = item.decode_label;

                let res = match item.frame {
                    DecodedVideoFrame::StagedSrv { srv, w, h, .. } => renderer.render_staged_srv(
                        &srv,
                        w,
                        h,
                        sr_mode,
                        sharpness,
                        color_mode,
                        cap_guard.as_deref_mut(),
                    ),
                    DecodedVideoFrame::StagedGpu { w, h } => renderer.render_staged_src(
                        w,
                        h,
                        sr_mode,
                        sharpness,
                        color_mode,
                        cap_guard.as_deref_mut(),
                    ),
                    DecodedVideoFrame::Gpu {
                        sample: _keep_alive,
                        tex,
                        subresource,
                        w,
                        h,
                    } => renderer.render_gpu_tex(
                        &tex,
                        subresource,
                        w,
                        h,
                        sr_mode,
                        sharpness,
                        color_mode,
                        cap_guard.as_deref_mut(),
                    ),
                    DecodedVideoFrame::CpuBgra {
                        bgra,
                        stride,
                        w,
                        h,
                    } => renderer.render_bgra(
                        &bgra,
                        w,
                        h,
                        stride,
                        sr_mode,
                        sharpness,
                        color_mode,
                        cap_guard.as_deref_mut(),
                    ),
                    DecodedVideoFrame::CpuNv12 {
                        y,
                        uv,
                        coded_w: cw,
                        coded_h: ch,
                        w,
                        h,
                        stride,
                    } => renderer.render_nv12_cpu(
                        &y,
                        &uv,
                        cw,
                        ch,
                        w,
                        h,
                        stride,
                        sr_mode,
                        sharpness,
                        color_mode,
                        cap_guard.as_deref_mut(),
                    ),
                };
                diag_gpu_us = gpu_t0.elapsed().as_micros() as u32;
                drop(cap_guard);
                if want_readback {
                    ctrl.readback_seq.fetch_add(1, Ordering::Release);
                }

                // If a new seek arrived while GPU was rendering this frame, discard it
                // immediately so we NEVER publish a stale pre-seek frame or position!
                if ctrl.seek_req_us.load(Ordering::Acquire) >= 0 {
                    continue;
                }

                match res {
                    Ok((nt_handle, native_id, ow, oh)) => {
                        consecutive_render_errs = 0;
                        seek_frame_pending = false;
                        ctrl.seek_in_flight.store(false, Ordering::Release);
                        ctrl.state.store(STATE_READY, Ordering::Release);
                        ctrl.publish_frame(nt_handle.0 as u64, native_id, ow, oh);
                        last_rendered_warp = current_smart_warp_milli();
                        last_rendered_sr_gen = sr_gen_now;
                        TOTAL_FRAMES_RENDERED.fetch_add(1, Ordering::Relaxed);
                        last_presented_pts_us = vpts_us;
                        diag_fps_frames += 1;
                        diag_resolution = format!("{}x{} → {}x{}", item.src_w, item.src_h, ow, oh);
                    }
                    Err(e) => {
                        consecutive_render_errs = consecutive_render_errs.saturating_add(1);
                        eprintln!("[xo-player] render error ({consecutive_render_errs}): {e}");
                        if renderer.try_recover_device_lost() {
                            eprintln!("[xo-player] recovered D3D11 shared GPU after TDR/sleep-wake");
                            consecutive_render_errs = 0;
                        } else if ctrl.frame_seq.load(Ordering::Relaxed) == 0 && consecutive_render_errs >= 10 {
                            ctrl.set_failed(format!("render failed: {e}"));
                            return;
                        }
                    }
                }
            } else {
                consecutive_skips += 1;
                TOTAL_DROPPED_FRAMES.fetch_add(1, Ordering::Relaxed);
                last_presented_pts_us = vpts_us;
            }
            if ctrl.seek_req_us.load(Ordering::Acquire) < 0 {
                let reported_pos = vpts_us.max(last_audio_pts_us.min(vpts_us));
                ctrl.set_clock_anchor(reported_pos, Instant::now());
            }

            // Refresh live OSD diagnostics every ~250ms (zero hot-path lock overhead)
            let dt_diag = diag_last_flush.elapsed();
            if dt_diag >= Duration::from_millis(250) {
                let secs = dt_diag.as_secs_f32().max(0.001);
                let inst_fps = (diag_fps_frames as f32) / secs;
                diag_fps_val = if diag_fps_val <= 0.1 {
                    inst_fps
                } else {
                    diag_fps_val * 0.6 + inst_fps * 0.4
                };
                diag_fps_frames = 0;
                diag_last_flush = Instant::now();
                let loud_db = audio
                    .as_ref()
                    .map(|a| a.dsp.loudness.current_gain_db())
                    .unwrap_or(0.0);
                update_live_diag(LivePlayerDiagnostics {
                    render_fps: (diag_fps_val * 10.0).round() / 10.0,
                    dropped_frames: TOTAL_DROPPED_FRAMES.load(Ordering::Relaxed),
                    decode_mode: diag_decode_mode.clone(),
                    sr_pipeline: diag_sr_pipeline.clone(),
                    resolution: diag_resolution.clone(),
                    gpu_render_us: diag_gpu_us,
                    av_sync_ms: (diag_av_sync_ms * 10.0).round() / 10.0,
                    live_buffer_kb: (live_buf_bytes / 1024) as u32,
                    live_catchup_rate: (rate as f32 * 100.0).round() / 100.0,
                    video_queue_depth: vq_depth,
                    loudness_gain_db: (loud_db * 10.0).round() / 10.0,
                    async_decode_active: true,
                    event_wake_active: true,
                });
            }
        } else if video_eos_now {
            if !is_live && ctrl.loop_on.load(Ordering::Relaxed) {
                ctrl.seek_req_us.store(0, Ordering::Release);
            } else {
                ctrl.state.store(STATE_ENDED, Ordering::Release);
                ctrl.notify_waiters();
                std::thread::sleep(Duration::from_millis(16));
            }
        }
    }

    if let Some(a) = audio.as_mut() {
        a.flush();
    }
}

fn spawn_session(engine: Arc<XoPlayerEngine>, input: SessionInput) -> u64 {
    let id = NEXT_SESSION_ID.fetch_add(1, Ordering::Relaxed);
    let ctrl = SharedControl::new(engine);
    let ctrl_bg = ctrl.clone();
    let handle = std::thread::Builder::new()
        .name(format!("xo-player-{id}"))
        .spawn(move || run_playback_loop(input, ctrl_bg))
        .ok();
    let Some(worker) = handle else {
        return 0;
    };
    let sess = Arc::new(PlayerSession {
        ctrl,
        worker: Mutex::new(Some(worker)),
    });
    sessions().lock().insert(id, sess);
    id
}

pub fn open_session(engine: Arc<XoPlayerEngine>, url: &str) -> u64 {
    let trimmed = url.trim();
    if trimmed.is_empty() {
        return 0;
    }
    // Support unified single-URI dual-track DASH form: xo-dual://?v=<video_url>&a=<audio_url>
    if trimmed.starts_with("xo-dual://") {
        if let Ok(parsed) = url::Url::parse(trimmed) {
            let mut v = String::new();
            let mut a = String::new();
            for (k, val) in parsed.query_pairs() {
                if k == "v" {
                    v = val.into_owned();
                } else if k == "a" {
                    a = val.into_owned();
                }
            }
            if !v.is_empty() {
                return open_dual_session(engine, &v, &a);
            }
        }
    }
    spawn_session(engine, SessionInput::SingleUrl(trimmed.to_string()))
}

pub fn open_dual_session(engine: Arc<XoPlayerEngine>, video_url: &str, audio_url: &str) -> u64 {
    let v = video_url.trim();
    if v.is_empty() {
        return 0;
    }
    spawn_session(
        engine,
        SessionInput::DualUrl {
            video: v.to_string(),
            audio: audio_url.trim().to_string(),
        },
    )
}

pub fn open_memory_session(engine: Arc<XoPlayerEngine>, data: Vec<u8>) -> u64 {
    if data.is_empty() {
        return 0;
    }
    spawn_session(engine, SessionInput::Memory(data))
}

pub fn close_session(id: u64) {
    if let Some(sess) = sessions().lock().remove(&id) {
        sess.ctrl.closed.store(true, Ordering::SeqCst);
        // Immediately wake any blocking live HLS/FLV byte stream reads & event waiters
        for s in sess.ctrl.sources.lock().iter() {
            s.close();
        }
        sess.ctrl.notify_waiters();
        let _ = sess.worker.lock().take();
    }
}

pub fn play_session(id: u64) {
    if let Some(sess) = sessions().lock().get(&id).cloned() {
        sess.ctrl.playing.store(true, Ordering::Release);
    }
}

pub fn pause_session(id: u64) {
    if let Some(sess) = sessions().lock().get(&id).cloned() {
        sess.ctrl.playing.store(false, Ordering::Release);
    }
}

pub fn seek_session(id: u64, pos_us: i64) {
    if let Some(sess) = sessions().lock().get(&id).cloned() {
        let clamped = pos_us.max(0);
        sess.ctrl.seek_target_snapshot_us.store(clamped, Ordering::Release);
        sess.ctrl.seek_in_flight.store(true, Ordering::Release);
        sess.ctrl.seek_req_us.store(clamped, Ordering::Release);
        sess.ctrl.set_clock_anchor(clamped, Instant::now());
        sess.ctrl.notify_waiters();
    }
}

pub fn set_session_rate(id: u64, rate: f64) {
    if let Some(sess) = sessions().lock().get(&id).cloned() {
        if rate.is_finite() && rate > 0.0 {
            let new_rate = rate.clamp(0.25, 4.0);
            let old_rate = sess.ctrl.rate();
            if !sess.ctrl.seek_in_flight.load(Ordering::Acquire) {
                let mut g = sess.ctrl.clock_anchor.lock();
                if let Some((anchor_pts, anchor_at)) = *g {
                    let elapsed_us = (anchor_at.elapsed().as_micros() as i64).min(250_000);
                    let cur_pts = anchor_pts + ((elapsed_us as f64) * old_rate) as i64;
                    let now = Instant::now();
                    *g = Some((cur_pts, now));
                    sess.ctrl.position_us.store(cur_pts, Ordering::Relaxed);
                }
            }
            sess.ctrl
                .rate_bits
                .store(new_rate.to_bits(), Ordering::Relaxed);
        }
    }
}

pub fn set_session_volume(id: u64, vol: f64) {
    if let Some(sess) = sessions().lock().get(&id).cloned() {
        if vol.is_finite() && vol >= 0.0 {
            sess.ctrl
                .vol_bits
                .store(vol.clamp(0.0, 4.0).to_bits(), Ordering::Relaxed);
        }
    }
}

pub fn set_session_muted(id: u64, muted: bool) {
    if let Some(sess) = sessions().lock().get(&id).cloned() {
        sess.ctrl.muted.store(muted, Ordering::Relaxed);
    }
}

pub fn set_session_loop(id: u64, loop_on: bool) {
    if let Some(sess) = sessions().lock().get(&id).cloned() {
        sess.ctrl.loop_on.store(loop_on, Ordering::Relaxed);
    }
}

pub fn poll_session(id: u64) -> Option<XoFramePacket> {
    let sess = sessions().lock().get(&id).cloned()?;
    Some(sess.ctrl.snapshot())
}

/// P0 #4: Event-driven zero-polling wait — blocks silently on `wait_cv` (0% idle CPU)
/// until `frame_seq != last_seq` or `state != last_state` or session closes or `timeout_ms` elapses.
pub fn wait_session(
    id: u64,
    last_seq: u64,
    last_state: u32,
    timeout_ms: u32,
) -> Option<XoFramePacket> {
    let sess = sessions().lock().get(&id).cloned()?;
    let timeout = Duration::from_millis(timeout_ms.clamp(1, 500) as u64);
    let mut g = sess.ctrl.wait_lock.lock();
    let pkt = sess.ctrl.snapshot();
    if pkt.frame_seq != last_seq
        || pkt.state != last_state
        || sess.ctrl.closed.load(Ordering::Acquire)
    {
        return Some(pkt);
    }
    sess.ctrl.wait_cv.wait_for(&mut g, timeout);
    drop(g);
    Some(sess.ctrl.snapshot())
}

pub fn readback_session(id: u64, dst: &mut [u8]) -> Option<(u32, u32, usize)> {
    let sess = sessions().lock().get(&id).cloned()?;
    // Request a fresh on-demand CPU snapshot from the GPU render thread and wait up to 80ms.
    let before = sess.ctrl.readback_seq.load(Ordering::Acquire);
    sess.ctrl.readback_req.store(true, Ordering::Release);
    for _ in 0..40 {
        if sess.ctrl.readback_seq.load(Ordering::Acquire) != before
            || sess.ctrl.closed.load(Ordering::Relaxed)
        {
            break;
        }
        std::thread::sleep(Duration::from_millis(2));
    }
    let guard = sess.ctrl.last_rgba.lock();
    let (w, h, ref bytes) = *guard;
    if w == 0 || h == 0 || bytes.is_empty() || dst.len() < bytes.len() {
        return None;
    }
    dst[..bytes.len()].copy_from_slice(bytes);
    Some((w, h, bytes.len()))
}

pub fn session_error(id: u64) -> String {
    let Some(sess) = sessions().lock().get(&id).cloned() else {
        return String::new();
    };
    sess.ctrl.last_error.lock().clone()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn gpu_stage_bgrx_rgba_and_p010_produce_non_black_pixels() {
        use windows::Win32::Graphics::Direct3D11::D3D11_SUBRESOURCE_DATA;

        let mut r = D3d11SrRenderer::new().expect("D3D11SrRenderer::new failed");
        let w = 64u32;
        let h = 64u32;

        // 1. DXGI_FORMAT_B8G8R8X8_UNORM (MFVideoFormat_RGB32 GPU output!) — previously silent-black!
        let mut bgrx = vec![0u8; (w * h * 4) as usize];
        for px in bgrx.chunks_exact_mut(4) {
            px[0] = 220; // B
            px[1] = 180; // G
            px[2] = 60;  // R
            px[3] = 0;   // X (unused alpha)
        }
        let bgrx_desc = D3D11_TEXTURE2D_DESC {
            Width: w,
            Height: h,
            MipLevels: 1,
            ArraySize: 1,
            Format: DXGI_FORMAT_B8G8R8X8_UNORM,
            SampleDesc: DXGI_SAMPLE_DESC { Count: 1, Quality: 0 },
            Usage: D3D11_USAGE_DEFAULT,
            BindFlags: D3D11_BIND_SHADER_RESOURCE.0 as u32,
            ..Default::default()
        };
        let bgrx_init = D3D11_SUBRESOURCE_DATA {
            pSysMem: bgrx.as_ptr() as *const c_void,
            SysMemPitch: w * 4,
            SysMemSlicePitch: 0,
        };
        let mut bgrx_tex = None;
        unsafe {
            r.device
                .CreateTexture2D(&bgrx_desc, Some(&bgrx_init), Some(&mut bgrx_tex))
                .expect("CreateTexture2D BGRX");
        }
        let bgrx_tex = bgrx_tex.unwrap();
        r.stage_gpu_tex(&bgrx_tex, 0, w, h)
            .expect("stage_gpu_tex BGRX failed");
        let mut cap = (0u32, 0u32, Vec::new());
        r.render_staged_src(w, h, SrMode::Off, 0.0, 0.0, Some(&mut cap))
            .expect("render_staged_src BGRX failed");
        assert_eq!((cap.0, cap.1), (w, h));
        // Center pixel RGBA: R≈60, G≈180, B≈220, A=255
        let mid = ((h / 2 * w + w / 2) * 4) as usize;
        assert!(
            cap.2[mid + 1] > 150 && cap.2[mid + 2] > 190,
            "BGRX GPU stage produced black/wrong pixel: {:?}",
            &cap.2[mid..mid + 4]
        );

        // 2. DXGI_FORMAT_P010 (10-bit 4K HDR HEVC GPU output!) — previously silent-black!
        let y_bytes = (w * h * 2) as usize;
        let uv_bytes = (w * (h / 2) * 2) as usize;
        let mut p010 = vec![0u8; y_bytes + uv_bytes];
        for px in p010[..y_bytes].chunks_exact_mut(2) {
            let v: u16 = 0xB800; // bright 10-bit luma (~72%)
            px.copy_from_slice(&v.to_le_bytes());
        }
        for px in p010[y_bytes..].chunks_exact_mut(2) {
            let v: u16 = 0x8000; // neutral chroma
            px.copy_from_slice(&v.to_le_bytes());
        }
        let p010_desc = D3D11_TEXTURE2D_DESC {
            Width: w,
            Height: h,
            MipLevels: 1,
            ArraySize: 1,
            Format: DXGI_FORMAT_P010,
            SampleDesc: DXGI_SAMPLE_DESC { Count: 1, Quality: 0 },
            Usage: D3D11_USAGE_DEFAULT,
            BindFlags: D3D11_BIND_SHADER_RESOURCE.0 as u32,
            ..Default::default()
        };
        let p010_init = D3D11_SUBRESOURCE_DATA {
            pSysMem: p010.as_ptr() as *const c_void,
            SysMemPitch: w * 2,
            SysMemSlicePitch: 0,
        };
        let mut p010_tex = None;
        let p010_created = unsafe {
            r.device
                .CreateTexture2D(&p010_desc, Some(&p010_init), Some(&mut p010_tex))
        };
        if p010_created.is_ok() {
            let p010_tex = p010_tex.unwrap();
            r.stage_gpu_tex(&p010_tex, 0, w, h)
                .expect("stage_gpu_tex P010 failed");
            let mut cap2 = (0u32, 0u32, Vec::new());
            r.render_staged_src(w, h, SrMode::Off, 0.0, 0.0, Some(&mut cap2))
                .expect("render_staged_src P010 failed");
            assert!(
                cap2.2[mid] > 140 && cap2.2[mid + 1] > 140 && cap2.2[mid + 2] > 140,
                "P010 GPU stage produced black/wrong pixel: {:?}",
                &cap2.2[mid..mid + 4]
            );

            // 3. HDR10 ST.2084 PQ (BT.2020 -> BT.709 ACES filmic tone map) on P010!
            r.color_meta = ColorMeta {
                matrix_id: 2,
                full_range: false,
                hdr_mode: 1,
            };
            r.stage_gpu_tex(&p010_tex, 0, w, h)
                .expect("stage_gpu_tex HDR10 P010 failed");
            let mut cap_hdr = (0u32, 0u32, Vec::new());
            r.render_staged_src(w, h, SrMode::Off, 0.0, 0.0, Some(&mut cap_hdr))
                .expect("render_staged_src HDR10 P010 failed");
            assert!(
                cap_hdr.2[mid] > 120 && cap_hdr.2[mid + 1] > 120 && cap_hdr.2[mid + 2] > 120,
                "HDR10 ACES tone-mapped P010 produced unexpected pixel: {:?}",
                &cap_hdr.2[mid..mid + 4]
            );
        }

        // 4. Shared D3D11 GPU context reuse across sessions (zero per-session D3D11CreateDevice!)
        let r2 = D3d11SrRenderer::new().expect("second D3d11SrRenderer::new failed");
        assert!(
            Arc::ptr_eq(&r.gpu, &r2.gpu),
            "expected shared global D3D11 GPU context across sessions"
        );
    }

    #[test]
    fn d3d11_sr_renderer_compiles_all_shaders_and_renders_to_shared_nt_handle() {
        let mut r = D3d11SrRenderer::new().expect("D3D11SrRenderer::new failed");
        let w = 160u32;
        let h = 90u32;
        let mut bgra = vec![0u8; (w * h * 4) as usize];
        for y in 0..h {
            for x in 0..w {
                let off = ((y * w + x) * 4) as usize;
                bgra[off] = (x & 0xFF) as u8;
                bgra[off + 1] = (y & 0xFF) as u8;
                bgra[off + 2] = 200;
                bgra[off + 3] = 255;
            }
        }
        let mut cap = (0u32, 0u32, Vec::new());
        let (handle, native_id, ow, oh) = r
            .render_bgra(&bgra, w, h, w * 4, SrMode::Tap14, 0.65, 1.0, Some(&mut cap))
            .expect("14-Tap render_bgra failed");
        assert!(!handle.is_invalid(), "expected valid NT shared HANDLE");
        assert!(native_id >= 100_000);
        assert_eq!(ow, 320, "expected 2x upscaled width");
        assert_eq!(oh, 180, "expected 2x upscaled height");
        assert_eq!(cap.0, w);
        assert_eq!(cap.1, h);
        assert_eq!(cap.2.len(), bgra.len());

        // Also test 10-Tap pass + readback from shared GPU texture!
        let (handle2, _, ow2, oh2) = r
            .render_bgra(&bgra, w, h, w * 4, SrMode::Tap10, 0.55, 0.0, None)
            .expect("10-Tap render_bgra failed");
        assert!(!handle2.is_invalid());
        assert_eq!((ow2, oh2), (320, 180));

        let mut readback = Vec::new();
        let (rw, rh) = r
            .copy_slot_to_rgba(1, &mut readback)
            .expect("copy_slot_to_rgba failed");
        assert_eq!((rw, rh), (320, 180));
        assert!(
            readback.iter().any(|&b| b > 100),
            "expected non-black upscaled pixels from D3D11 10-Tap HLSL shader"
        );
    }

    #[test]
    fn real_mp4_dxva_dpb_frames_stay_strictly_monotonic_without_backwards_jump() {
        let _ = ensure_mf_started();
        let manifest_dir = std::path::PathBuf::from(env!("CARGO_MANIFEST_DIR"));
        let p = manifest_dir.join("../../../cmd/drama-preview/clips/1.mp4");
        if !p.exists() {
            return;
        }
        let engine = XoPlayerEngine::new();
        let sid = open_session(engine, p.to_str().unwrap());
        assert_ne!(sid, 0);
        set_session_muted(sid, true);
        let mut last_seq = 0u64;
        let mut last_pos = -1i64;
        let mut distinct_frames = 0usize;
        for _ in 0..250 {
            if let Some(pkt) = poll_session(sid) {
                assert_ne!(pkt.state, STATE_FAILED, "unexpected failure");
                if pkt.frame_seq > last_seq {
                    assert!(
                        pkt.position_us >= last_pos,
                        "frame_seq={} jumped backwards: {} < {}",
                        pkt.frame_seq,
                        pkt.position_us,
                        last_pos
                    );
                    assert_ne!(pkt.nt_handle, 0);
                    assert_ne!(pkt.native_id, 0);
                    last_seq = pkt.frame_seq;
                    last_pos = pkt.position_us;
                    distinct_frames += 1;
                    if distinct_frames >= 12 {
                        break;
                    }
                }
            }
            std::thread::sleep(Duration::from_millis(12));
        }
        close_session(sid);
        assert!(
            distinct_frames >= 12,
            "expected >=12 monotonic frames from 1.mp4, got {distinct_frames}"
        );
    }

    #[test]
    fn real_mp4_file_memory_and_loopback_http_decode_to_shared_nt_frames() {
        use std::io::{Read, Write};
        use std::net::TcpListener;

        let manifest_dir = std::path::PathBuf::from(env!("CARGO_MANIFEST_DIR"));
        let sample_mp4 = manifest_dir.join("../../../cmd/drama-preview/clips/1.mp4");
        if !sample_mp4.exists() {
            return;
        }
        let mp4_bytes = std::fs::read(&sample_mp4).expect("read sample 1.mp4");
        assert!(mp4_bytes.len() > 10_000);

        let engine = XoPlayerEngine::new();

        // 1. Direct local file playback
        let sid_file = open_session(engine.clone(), sample_mp4.to_str().unwrap());
        assert_ne!(sid_file, 0);
        set_session_muted(sid_file, true);
        let mut ready_file = false;
        for _ in 0..200 {
            if let Some(pkt) = poll_session(sid_file) {
                if pkt.state == STATE_FAILED {
                    panic!("local file playback entered STATE_FAILED");
                }
                if pkt.state == STATE_READY && pkt.frame_seq > 0 && pkt.nt_handle != 0 && pkt.width > 0 {
                    ready_file = true;
                    break;
                }
            }
            std::thread::sleep(Duration::from_millis(15));
        }
        close_session(sid_file);
        assert!(ready_file, "local file 1.mp4 did not decode a frame within 3s");

        // 2. In-memory byte stream playback (`OpenData` / `XoComByteStream`)
        let sid_mem = open_memory_session(engine.clone(), mp4_bytes.clone());
        assert_ne!(sid_mem, 0);
        set_session_muted(sid_mem, true);
        let mut ready_mem = false;
        for _ in 0..200 {
            if let Some(pkt) = poll_session(sid_mem) {
                if pkt.state == STATE_FAILED {
                    panic!("memory playback entered STATE_FAILED");
                }
                if pkt.state == STATE_READY && pkt.frame_seq > 0 && pkt.nt_handle != 0 && pkt.width > 0 {
                    ready_mem = true;
                    break;
                }
            }
            std::thread::sleep(Duration::from_millis(15));
        }
        close_session(sid_mem);
        assert!(ready_mem, "memory 1.mp4 did not decode a frame within 3s");

        // 3. Loopback HTTP Range server playback (`HttpRangeByteSource` + `XoComByteStream`, matching Go proxy!)
        let listener = TcpListener::bind("127.0.0.1:0").expect("bind loopback");
        let addr = listener.local_addr().unwrap();
        let stop_srv = Arc::new(AtomicBool::new(false));
        let stop_bg = stop_srv.clone();
        let data_bg = Arc::new(mp4_bytes);
        let _ = listener.set_nonblocking(true);
        let srv_thread = std::thread::spawn(move || {
            while !stop_bg.load(Ordering::Relaxed) {
                if let Ok((mut stream, _)) = listener.accept() {
                    let data = data_bg.clone();
                    std::thread::spawn(move || {
                        let _ = stream.set_read_timeout(Some(Duration::from_secs(2)));
                        let mut req_buf = [0u8; 4096];
                        let Ok(n) = stream.read(&mut req_buf) else { return };
                        let req = String::from_utf8_lossy(&req_buf[..n]);
                        let total = data.len();
                        let mut range_hdr: Option<(usize, usize)> = None;
                        for line in req.lines() {
                            if let Some(r) = line.to_ascii_lowercase().strip_prefix("range: bytes=") {
                                if let Some((s, e)) = r.trim().split_once('-') {
                                    let start = s.parse::<usize>().unwrap_or(0);
                                    let end = if e.is_empty() {
                                        total - 1
                                    } else {
                                        e.parse::<usize>().unwrap_or(total - 1).min(total - 1)
                                    };
                                    if start <= end && start < total {
                                        range_hdr = Some((start, end));
                                    }
                                }
                            }
                        }
                        if let Some((s, e)) = range_hdr {
                            let slice = &data[s..=e];
                            let hdr = format!(
                                "HTTP/1.1 206 Partial Content\r\nContent-Type: video/mp4\r\nAccept-Ranges: bytes\r\nContent-Range: bytes {s}-{e}/{total}\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                                slice.len()
                            );
                            let _ = stream.write_all(hdr.as_bytes());
                            let _ = stream.write_all(slice);
                        } else {
                            let hdr = format!(
                                "HTTP/1.1 200 OK\r\nContent-Type: video/mp4\r\nAccept-Ranges: bytes\r\nContent-Length: {total}\r\nConnection: close\r\n\r\n"
                            );
                            let _ = stream.write_all(hdr.as_bytes());
                            let _ = stream.write_all(&data);
                        }
                    });
                } else {
                    std::thread::sleep(Duration::from_millis(5));
                }
            }
        });

        let http_url = format!("http://127.0.0.1:{}/video.mp4", addr.port());
        let sid_http = open_session(engine.clone(), &http_url);
        assert_ne!(sid_http, 0);
        set_session_muted(sid_http, true);
        let mut ready_http = false;
        for _ in 0..250 {
            if let Some(pkt) = poll_session(sid_http) {
                if pkt.state == STATE_FAILED {
                    stop_srv.store(true, Ordering::Relaxed);
                    panic!("loopback HTTP playback entered STATE_FAILED");
                }
                if pkt.state == STATE_READY && pkt.frame_seq > 0 && pkt.nt_handle != 0 && pkt.width > 0 {
                    ready_http = true;
                    break;
                }
            }
            std::thread::sleep(Duration::from_millis(15));
        }
        close_session(sid_http);
        stop_srv.store(true, Ordering::Relaxed);
        let _ = srv_thread.join();
        assert!(ready_http, "loopback HTTP 1.mp4 did not decode a frame within 3.75s");

        // 4. Test real HEVC 720p MP4 (Douyin 1080p ByteVC1/HEVC path!)
        let hevc_mp4 = manifest_dir.join("../../../cmd/hevcdiag/testdata/std_hevc_720p.mp4");
        if hevc_mp4.exists() {
            let sid_hevc = open_session(engine.clone(), hevc_mp4.to_str().unwrap());
            assert_ne!(sid_hevc, 0);
            set_session_muted(sid_hevc, true);
            let mut ready_hevc = false;
            for _ in 0..200 {
                if let Some(pkt) = poll_session(sid_hevc) {
                    if pkt.state == STATE_FAILED {
                        panic!("HEVC std_hevc_720p.mp4 entered STATE_FAILED");
                    }
                    if pkt.state == STATE_READY && pkt.frame_seq > 0 && pkt.nt_handle != 0 {
                        ready_hevc = true;
                        break;
                    }
                }
                std::thread::sleep(Duration::from_millis(15));
            }
            close_session(sid_hevc);
            assert!(ready_hevc, "HEVC std_hevc_720p.mp4 did not decode a frame within 3s");
        }
    }

    #[test]
    fn live_hls_m3u8_without_endlist_decodes_frames_without_not_seekable_error() {
        use std::io::{Read, Write};
        use std::net::TcpListener;

        let manifest_dir = std::path::PathBuf::from(env!("CARGO_MANIFEST_DIR"));
        let sample_mp4 = manifest_dir.join("../../../cmd/drama-preview/clips/1.mp4");
        if !sample_mp4.exists() {
            return;
        }
        let seg_bytes = Arc::new(std::fs::read(&sample_mp4).expect("read 1.mp4"));
        let listener = TcpListener::bind("127.0.0.1:0").expect("bind live HLS loopback");
        let addr = listener.local_addr().unwrap();
        let stop = Arc::new(AtomicBool::new(false));
        let stop_bg = stop.clone();
        let _ = listener.set_nonblocking(true);

        // Serve a TRUE live HLS playlist (NO #EXT-X-ENDLIST!) with .mp4 segment
        let srv = std::thread::spawn(move || {
            while !stop_bg.load(Ordering::Relaxed) {
                if let Ok((mut stream, _)) = listener.accept() {
                    let seg = seg_bytes.clone();
                    std::thread::spawn(move || {
                        let _ = stream.set_read_timeout(Some(Duration::from_secs(2)));
                        let mut buf = [0u8; 2048];
                        let Ok(n) = stream.read(&mut buf) else { return };
                        let req = String::from_utf8_lossy(&buf[..n]);
                        let first = req.lines().next().unwrap_or("");
                        if first.contains("/live.m3u8") {
                            let body = "#EXTM3U\n#EXT-X-VERSION:6\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:1\n#EXTINF:2.0,\nseg1.mp4\n";
                            let hdr = format!(
                                "HTTP/1.1 200 OK\r\nContent-Type: application/vnd.apple.mpegurl\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                                body.len()
                            );
                            let _ = stream.write_all(hdr.as_bytes());
                            let _ = stream.write_all(body.as_bytes());
                        } else if first.contains("/seg1.mp4") {
                            let hdr = format!(
                                "HTTP/1.1 200 OK\r\nContent-Type: video/mp4\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                                seg.len()
                            );
                            let _ = stream.write_all(hdr.as_bytes());
                            let _ = stream.write_all(&seg);
                        } else {
                            let _ = stream.write_all(b"HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n");
                        }
                    });
                } else {
                    std::thread::sleep(Duration::from_millis(5));
                }
            }
        });

        let engine = XoPlayerEngine::new();
        let url = format!("http://127.0.0.1:{}/live.m3u8", addr.port());
        let sid = open_session(engine, &url);
        assert_ne!(sid, 0);
        set_session_muted(sid, true);
        let mut ready = false;
        let mut last_err = String::new();
        for _ in 0..300 {
            if let Some(pkt) = poll_session(sid) {
                if pkt.state == STATE_FAILED {
                    last_err = session_error(sid);
                    break;
                }
                if pkt.state == STATE_READY && pkt.frame_seq > 0 && pkt.nt_handle != 0 && pkt.width > 0 {
                    assert_eq!(pkt.duration_us, 0, "live HLS session must report duration_us == 0");
                    ready = true;
                    break;
                }
            }
            std::thread::sleep(Duration::from_millis(15));
        }
        close_session(sid);
        stop.store(true, Ordering::Relaxed);
        let _ = srv.join();
        assert!(ready, "live HLS .m3u8 failed to decode frames (err={last_err})");
    }

    #[test]
    fn backward_seek_keeps_advancing_video_frames_without_freezing() {
        let manifest_dir = std::path::PathBuf::from(env!("CARGO_MANIFEST_DIR"));
        let sample_mp4 = manifest_dir.join("../../../cmd/drama-preview/clips/1.mp4");
        if !sample_mp4.exists() {
            return;
        }
        let engine = XoPlayerEngine::new();
        let sid = open_session(engine, sample_mp4.to_str().unwrap());
        assert_ne!(sid, 0);
        set_session_muted(sid, true);

        // 1. Play forward until we have rendered frames and reached >= 1.2s (or 50% of duration)
        let mut played_far = false;
        let mut before_seq = 0u64;
        let mut before_pos = 0i64;
        let mut dur = 0i64;
        for _ in 0..250 {
            if let Some(pkt) = poll_session(sid) {
                before_seq = pkt.frame_seq;
                before_pos = pkt.position_us;
                dur = pkt.duration_us;
                if pkt.state == STATE_FAILED {
                    let err = session_error(sid);
                    close_session(sid);
                    panic!("playback failed before seek: {err}");
                }
                let goal = if dur > 0 { (dur / 2).min(1_000_000) } else { 800_000 };
                if pkt.state == STATE_READY && pkt.frame_seq >= 10 && pkt.position_us >= goal {
                    played_far = true;
                    break;
                }
            }
            std::thread::sleep(Duration::from_millis(15));
        }
        eprintln!("[seek-test] pre-seek: played_far={played_far} seq={before_seq} pos={before_pos} dur={dur}");
        assert!(played_far, "video did not advance before seek (seq={before_seq}, pos={before_pos}, dur={dur})");

        // 2. Seek forward to 10s, then repeatedly seek BACKWARDS (-5s, -3s) like Left Arrow!
        seek_session(sid, 10_000_000);
        std::thread::sleep(Duration::from_millis(350));
        let at_10s = poll_session(sid).unwrap();
        seek_session(sid, 5_000_000);
        std::thread::sleep(Duration::from_millis(150));
        let after_start = poll_session(sid).unwrap();
        // Verify event-driven wait_session wakes promptly on the next rendered frame
        let t_wait = Instant::now();
        let waited = wait_session(sid, after_start.frame_seq, after_start.state, 300).unwrap();
        let wait_ms = t_wait.elapsed().as_millis();
        std::thread::sleep(Duration::from_millis(650));
        let after_end = poll_session(sid).unwrap();

        // 3. Pause and seek backwards again — picture MUST still render a fresh frame while paused!
        pause_session(sid);
        std::thread::sleep(Duration::from_millis(50));
        let paused_before = poll_session(sid).unwrap();
        seek_session(sid, 1_500_000);
        std::thread::sleep(Duration::from_millis(250));
        let paused_after = poll_session(sid).unwrap();

        eprintln!(
            "[seek-test] at_10s=(seq={}, pos={}) back_5s_start=(seq={}, pos={}) wait=({}ms, seq={}) back_5s_end=(seq={}, pos={}) paused_seek=({} -> {})",
            at_10s.frame_seq, at_10s.position_us, after_start.frame_seq, after_start.position_us,
            wait_ms, waited.frame_seq, after_end.frame_seq, after_end.position_us,
            paused_before.frame_seq, paused_after.frame_seq
        );
        close_session(sid);

        let delta_frames = after_end.frame_seq.saturating_sub(after_start.frame_seq);
        assert!(
            delta_frames >= 6,
            "video picture froze after backward seek! delta_frames={delta_frames}, start=({}, {}), end=({}, {})",
            after_start.frame_seq, after_start.position_us, after_end.frame_seq, after_end.position_us
        );
        assert!(
            waited.frame_seq > after_start.frame_seq && wait_ms < 250,
            "wait_session did not wake promptly on frame update (wait_ms={wait_ms})"
        );
        assert!(
            paused_after.frame_seq > paused_before.frame_seq,
            "seeking while paused did not present the new seeked frame!"
        );
    }

    #[test]
    fn rate_boost_and_release_stay_monotonic_without_stutter() {
        let manifest_dir = std::path::PathBuf::from(env!("CARGO_MANIFEST_DIR"));
        let sample_mp4 = manifest_dir.join("../../../cmd/drama-preview/clips/1.mp4");
        if !sample_mp4.exists() {
            return;
        }
        let engine = XoPlayerEngine::new();
        let sid = open_session(engine, sample_mp4.to_str().unwrap());
        assert_ne!(sid, 0);
        set_session_muted(sid, true);

        // 1. Warm up at 1.0x until >= 0.8s
        let mut warmed = false;
        for _ in 0..200 {
            if let Some(pkt) = poll_session(sid) {
                if pkt.state == STATE_READY && pkt.frame_seq >= 10 && pkt.position_us >= 800_000 {
                    warmed = true;
                    break;
                }
            }
            std::thread::sleep(Duration::from_millis(15));
        }
        assert!(warmed, "video failed to warm up at 1.0x");

        // 2. Engage 2.5x long-press boost and sample continuously for 500ms:
        //    position must stay monotonic (no clock jump!) and frames must advance rapidly!
        let before_boost = poll_session(sid).unwrap();
        set_session_rate(sid, 2.5);
        let mut prev_pos = before_boost.position_us;
        let mut max_jump_us = 0i64;
        for _ in 0..10 {
            std::thread::sleep(Duration::from_millis(50));
            let pkt = poll_session(sid).unwrap();
            let step = pkt.position_us - prev_pos;
            if step.abs() > max_jump_us {
                max_jump_us = step.abs();
            }
            prev_pos = pkt.position_us;
        }
        let after_boost = poll_session(sid).unwrap();

        // 3. Release back to 1.0x and verify immediate smooth continuation (no freeze!)
        set_session_rate(sid, 1.0);
        std::thread::sleep(Duration::from_millis(400));
        let after_release = poll_session(sid).unwrap();
        close_session(sid);

        let boost_frames = after_boost.frame_seq.saturating_sub(before_boost.frame_seq);
        let release_frames = after_release.frame_seq.saturating_sub(after_boost.frame_seq);
        eprintln!(
            "[rate-test] before=({}, {}) boost=({}, {}, +{boost_frames}f, max_jump={}ms) release=({}, {}, +{release_frames}f)",
            before_boost.frame_seq, before_boost.position_us,
            after_boost.frame_seq, after_boost.position_us, max_jump_us / 1000,
            after_release.frame_seq, after_release.position_us
        );
        assert!(
            boost_frames >= 12,
            "2.5x boost stalled or dropped too many frames (boost_frames={boost_frames})"
        );
        assert!(
            release_frames >= 6,
            "release from 2.5x -> 1.0x froze or stuttered (release_frames={release_frames})"
        );
        assert!(
            max_jump_us < 600_000,
            "rate transition caused an abnormal clock jump ({}ms)",
            max_jump_us / 1000
        );
    }
}
