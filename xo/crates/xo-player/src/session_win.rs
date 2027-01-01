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

use std::collections::BTreeMap;
use std::ffi::c_void;
use std::sync::atomic::{AtomicBool, AtomicI64, AtomicU32, AtomicU64, Ordering};
use std::sync::{Arc, OnceLock};
use std::thread::JoinHandle;
use std::time::{Duration, Instant};

use parking_lot::Mutex;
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
    MMDeviceEnumerator, AUDCLNT_SHAREMODE_SHARED,
};
use windows::Win32::Media::MediaFoundation::{
    IMF2DBuffer, IMFDXGIBuffer, IMFSample, IMFSourceReader, MFCreateAttributes,
    MFCreateDXGIDeviceManager, MFCreateMediaType, MFCreateSourceReaderFromByteStream,
    MFCreateSourceReaderFromURL, MFStartup, MFAudioFormat_Float, MFMediaType_Audio,
    MFMediaType_Video, MFSTARTUP_FULL, MFVideoFormat_ARGB32, MFVideoFormat_NV12,
    MFVideoFormat_P010, MFVideoFormat_RGB32, MF_MT_AUDIO_NUM_CHANNELS,
    MF_MT_AUDIO_SAMPLES_PER_SECOND,
    MF_MT_DEFAULT_STRIDE, MF_MT_FRAME_RATE, MF_MT_FRAME_SIZE, MF_MT_MAJOR_TYPE,
    MF_MT_MINIMUM_DISPLAY_APERTURE, MF_MT_SUBTYPE, MF_PD_DURATION,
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
use crate::sr_shader::{SrMode, HLSL_SR_10TAP_PS, HLSL_SR_14TAP_PS};
use crate::stream_source::{resolve_stream_source, MemoryByteSource, XoByteSource};
use crate::win_bytestream::XoComByteStream;
use crate::XoPlayerEngine;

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
};
struct PSIn {
    float4 pos : SV_POSITION;
    float2 uv  : TEXCOORD0;
};
float luma(float3 c) { return dot(c, float3(0.299, 0.587, 0.114)); }
float4 PSMain(PSIn i) : SV_TARGET {
    float3 c = srcTex.Sample(linSamp, i.uv).rgb;
    if (colorMode > 0.5 && colorMode < 1.5) {
        float l = luma(c);
        c = lerp(float3(l, l, l), c, 1.14);
        c = saturate((c - 0.5) * 1.05 + 0.5);
    } else if (colorMode >= 1.5 && colorMode < 2.5) {
        c = saturate(pow(max(c, 0.0), 1.04) * float3(1.02, 1.00, 0.96));
    } else if (colorMode >= 2.5) {
        c = saturate(c * float3(1.03, 0.98, 0.88));
    }
    return float4(c, 1.0);
}
"#;

const HLSL_NV12_TO_BGRA_PS: &str = r#"
Texture2D<float> yTex : register(t0);
Texture2D<float2> uvTex : register(t1);
SamplerState linSamp : register(s0);
cbuffer Nv12Params : register(b0) {
    float2 uvScale;
    float isBt709;
    float pad0;
};
struct PSIn {
    float4 pos : SV_POSITION;
    float2 uv  : TEXCOORD0;
};
float4 PSMain(PSIn i) : SV_TARGET {
    float2 suv = i.uv * uvScale;
    float y = (yTex.Sample(linSamp, suv) - (16.0 / 255.0)) * (255.0 / 219.0);
    float2 uv = uvTex.Sample(linSamp, suv) - float2(0.5, 0.5);
    float u = uv.x * (255.0 / 224.0);
    float v = uv.y * (255.0 / 224.0);
    float3 rgb;
    if (isBt709 > 0.5) {
        rgb.r = y + 1.5748 * v;
        rgb.g = y - 0.187324 * u - 0.468124 * v;
        rgb.b = y + 1.8556 * u;
    } else {
        rgb.r = y + 1.402 * v;
        rgb.g = y - 0.344136 * u - 0.714136 * v;
        rgb.b = y + 1.772 * u;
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
}

static NEXT_SESSION_ID: AtomicU64 = AtomicU64::new(1);
static NEXT_NATIVE_ID: AtomicU64 = AtomicU64::new(100_000);
static TOTAL_FRAMES_RENDERED: AtomicU64 = AtomicU64::new(0);
static SESSIONS: OnceLock<Mutex<BTreeMap<u64, Arc<PlayerSession>>>> = OnceLock::new();
static MF_INIT: OnceLock<Result<(), String>> = OnceLock::new();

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

pub fn prewarm() {
    static WARMED: OnceLock<()> = OnceLock::new();
    WARMED.get_or_init(|| {
        let _ = std::thread::Builder::new()
            .name("xo-player-prewarm".into())
            .spawn(|| {
                let _ = ensure_mf_started();
                let _ = compiled_sr_shaders();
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
        })
    }

    fn publish_frame(&self, nt_handle: u64, native_id: u64, ow: u32, oh: u32) -> u64 {
        let mut p = self.published.lock();
        let next_seq = p.4 + 1;
        *p = (nt_handle, native_id, ow, oh, next_seq);
        self.frame_seq.store(next_seq, Ordering::Release);
        next_seq
    }

    fn set_failed(&self, msg: String) {
        eprintln!("[xo-player] {msg}");
        *self.last_error.lock() = msg;
        self.state.store(STATE_FAILED, Ordering::Release);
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
        let mut pos_us = self.position_us.load(Ordering::Relaxed);
        if state == STATE_READY && self.playing.load(Ordering::Relaxed) {
            if let Some((anchor_pts, anchor_at)) = *self.clock_anchor.lock() {
                let elapsed_us = (anchor_at.elapsed().as_micros() as i64).min(250_000);
                let extrap = anchor_pts + ((elapsed_us as f64) * self.rate()) as i64;
                pos_us = if duration_us > 0 {
                    extrap.clamp(0, duration_us)
                } else {
                    extrap.max(0)
                };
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
    ps_nv12: Vec<u8>,
}

/// Compiles all 5 HLSL `vs_5_0`/`ps_5_0` shaders ONCE per process and caches the DXBC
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
            ps_nv12: compile_hlsl(HLSL_NV12_TO_BGRA_PS, "PSMain", "ps_5_0")?,
        })
    });
    res.as_ref().map_err(|e| e.clone())
}

struct D3d11SrRenderer {
    device: ID3D11Device,
    ctx: ID3D11DeviceContext,
    vs: ID3D11VertexShader,
    ps_pass: ID3D11PixelShader,
    ps_10tap: ID3D11PixelShader,
    ps_14tap: ID3D11PixelShader,
    ps_nv12: ID3D11PixelShader,
    sampler: ID3D11SamplerState,
    cbuf: ID3D11Buffer,
    src_tex: Option<ID3D11Texture2D>,
    src_srv: Option<ID3D11ShaderResourceView>,
    src_rtv: Option<ID3D11RenderTargetView>,
    src_w: u32,
    src_h: u32,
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
}

impl D3d11SrRenderer {
    fn new() -> Result<Self, String> {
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

        Ok(Self {
            device,
            ctx,
            vs: vs.unwrap(),
            ps_pass: ps_pass.unwrap(),
            ps_10tap: ps_10tap.unwrap(),
            ps_14tap: ps_14tap.unwrap(),
            ps_nv12: ps_nv12.unwrap(),
            sampler: sampler.unwrap(),
            cbuf: cbuf.unwrap(),
            src_tex: None,
            src_srv: None,
            src_rtv: None,
            src_w: 0,
            src_h: 0,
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
        })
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
            sharpness: if disp_h > 576 { 1.0 } else { 0.0 },
            color_mode: 0.0,
        };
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

        // Update shader constant buffer
        let cb = SrCBuffer {
            texel_w: 1.0 / (src_w.max(1) as f32),
            texel_h: 1.0 / (src_h.max(1) as f32),
            sharpness: sharpness.clamp(0.0, 1.0),
            color_mode,
        };
        unsafe {
            self.ctx.UpdateSubresource(
                &self.cbuf,
                0,
                None,
                (&cb as *const SrCBuffer) as *const c_void,
                0,
                0,
            );
        }

        let slot = self.ring[slot_idx].as_ref().unwrap();
        let ps = match sr_mode {
            SrMode::Tap14 => &self.ps_14tap,
            SrMode::Tap10 => &self.ps_10tap,
            SrMode::Off => &self.ps_pass,
        };

        unsafe {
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
            let srvs = [self.src_srv.clone()];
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
    // Upscale sub-4K sources up to 2x capped within 3840x2160 (or 2160x3840 portrait)
    let long_edge = w.max(h);
    if long_edge >= 3840 {
        return (w, h);
    }
    let scale = (3840.0 / (long_edge as f64)).min(2.0);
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
            dsp: AudioDspChain::new(sr, 2),
            pending_pcm: Vec::new(),
        })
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
        self.dsp.tempo.set_tempo(rate);
        self.dsp.volume = volume;
        let processed = self.dsp.process(&resampled);
        self.pending_pcm.extend_from_slice(&processed);
        self.drain_to_device()
    }

    fn drain_to_device(&mut self) -> usize {
        let pad = unsafe { self.client.GetCurrentPadding().unwrap_or(self.buffer_frames) };
        let avail = self.buffer_frames.saturating_sub(pad) as usize;
        let have_frames = self.pending_pcm.len() / 2;
        let to_write = avail.min(have_frames);
        if to_write == 0 {
            return 0;
        }
        let Ok(ptr) = (unsafe { self.render.GetBuffer(to_write as u32) }) else {
            return 0;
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
        let _ = unsafe { self.render.ReleaseBuffer(to_write as u32, 0) };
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
) -> Option<(u32, u32, u32, u32, i32, i64)> {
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
    Some((coded_w, coded_h, disp_w, disp_h, default_stride, interval_us))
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
            if let Some((cw, ch, dw, dh, stride, iv)) = read_video_type_info(&reader, pix_fmt) {
                has_video = true;
                coded_w = cw;
                coded_h = ch;
                width = dw;
                height = dh;
                default_stride = stride;
                interval_us = iv;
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
    let pix_fmt = primary.pix_fmt;
    let mut coded_w = primary.coded_w;
    let mut coded_h = primary.coded_h;
    let mut src_w = primary.width;
    let mut src_h = primary.height;
    let mut default_stride = primary.default_stride;
    let is_live = primary.is_live;
    let duration_us = primary
        .duration_us
        .max(dual_audio.as_ref().map(|a| a.duration_us).unwrap_or(0));
    let interval_us = primary.interval_us;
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

    ctrl.duration_us.store(duration_us, Ordering::Relaxed);
    ctrl.interval_us.store(interval_us, Ordering::Relaxed);

    // Master A/V Sync clock anchored to monotonic wall time + audio playback progress
    let mut clock_anchor_wall = Instant::now();
    let mut clock_anchor_pts_us: i64 = 0;
    let mut clock_initialized = false;
    let mut video_eos = !has_video;
    let mut audio_eos = !has_audio;
    let mut last_audio_pts_us: i64 = 0;
    let mut last_presented_pts_us: i64 = -1;
    let mut consecutive_render_errs: u32 = 0;
    let mut consecutive_skips: u32 = 0;

    let mut cached_video: Option<(i64, DecodedVideoFrame)> = None;

    while !ctrl.closed.load(Ordering::Relaxed) {
        // 1. Handle Seek request immediately (< 50ms flush & jump across both tracks in Dual-DASH!)
        let seek_us = ctrl.seek_req_us.swap(-1, Ordering::AcqRel);
        if seek_us >= 0 && !is_live {
            let pos_100ns = seek_us.saturating_mul(10);
            let pv = PROPVARIANT::from(pos_100ns);
            unsafe {
                let _ = video_reader.Flush(MF_SOURCE_READER_ALL_STREAMS.0 as u32);
                let _ = video_reader.SetCurrentPosition(&windows::core::GUID::zeroed(), &pv);
                if dual_audio.is_some() {
                    let pv2 = PROPVARIANT::from(pos_100ns);
                    let _ = audio_reader.Flush(MF_SOURCE_READER_ALL_STREAMS.0 as u32);
                    let _ = audio_reader.SetCurrentPosition(&windows::core::GUID::zeroed(), &pv2);
                }
            }
            if let Some(a) = audio.as_mut() {
                a.flush();
            }
            cached_video = None;
            video_eos = !has_video;
            audio_eos = !has_audio;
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
        }

        let playing = ctrl.playing.load(Ordering::Relaxed);
        if let Some(a) = audio.as_mut() {
            a.set_playing(playing && clock_initialized);
        }

        let first_frame_ready =
            ctrl.frame_seq.load(Ordering::Relaxed) > 0 || (!has_video && clock_initialized);
        if !playing && first_frame_ready {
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

        let rate = ctrl.rate();
        let volume = ctrl.volume();
        let pcfg = ctrl.engine.current_config();

        // 2. Keep WASAPI audio buffer topped up (Audio-Master A/V Sync; deeper 120ms cushion on live!)
        if has_audio && !audio_eos {
            if let Some(a) = audio.as_mut() {
                a.drain_to_device();
                let target_audio_us = if is_live { 120_000 } else { 70_000 };
                let max_pulls = if is_live { 6 } else { 4 };
                let mut pulls = 0;
                while a.queued_duration_us() < target_audio_us
                    && pulls < max_pulls
                    && !ctrl.closed.load(Ordering::Relaxed)
                {
                    pulls += 1;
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
                        break;
                    }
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
                        if let Ok(buf) = unsafe { s.ConvertToContiguousBuffer() } {
                            let mut ptr = std::ptr::null_mut();
                            let mut cur_len = 0u32;
                            if unsafe { buf.Lock(&mut ptr, None, Some(&mut cur_len)).is_ok() } {
                                let count = (cur_len as usize) / 4;
                                let floats =
                                    unsafe { std::slice::from_raw_parts(ptr as *const f32, count) };
                                a.push_decoded_f32(
                                    floats,
                                    audio_src_sr,
                                    audio_src_ch,
                                    &pcfg.eq,
                                    rate,
                                    volume,
                                );
                                let _ = unsafe { buf.Unlock() };
                            }
                        }
                        let apts = ts_100ns / 10;
                        last_audio_pts_us = apts;
                        let heard_us = (apts - a.queued_duration_us()).max(0);
                        if !clock_initialized {
                            clock_anchor_pts_us = heard_us;
                            clock_anchor_wall = Instant::now();
                            clock_initialized = true;
                            ctrl.set_clock_anchor(clock_anchor_pts_us, clock_anchor_wall);
                        } else {
                            // Gently lock monotonic anchor onto real WASAPI playback clock
                            let wall_est = clock_anchor_pts_us
                                + ((clock_anchor_wall.elapsed().as_micros() as f64) * rate) as i64;
                            if (heard_us - wall_est).abs() > 25_000 {
                                clock_anchor_pts_us = heard_us;
                                clock_anchor_wall = Instant::now();
                                ctrl.set_clock_anchor(clock_anchor_pts_us, clock_anchor_wall);
                            }
                        }
                        // Pure-audio playback (e.g. Bili 听视频 / music mode): mark ready & track position
                        if !has_video {
                            ctrl.set_clock_anchor(heard_us, Instant::now());
                            ctrl.state.store(STATE_READY, Ordering::Release);
                        }
                    }
                }
            }
        }

        // Pure-audio EOS / pacing branch
        if !has_video {
            if audio_eos {
                if !is_live && ctrl.loop_on.load(Ordering::Relaxed) {
                    ctrl.seek_req_us.store(0, Ordering::Release);
                } else {
                    ctrl.state.store(STATE_ENDED, Ordering::Release);
                    std::thread::sleep(Duration::from_millis(16));
                }
            } else {
                std::thread::sleep(Duration::from_millis(5));
            }
            continue;
        }

        // 3. Decode next video frame if not already buffered
        if cached_video.is_none() && !video_eos {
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
                if ctrl.frame_seq.load(Ordering::Relaxed) == 0 {
                    ctrl.set_failed(format!("ReadSample(video frame0): {e}"));
                    return;
                }
                video_eos = true;
            } else if (flags & (MF_SOURCE_READERF_ENDOFSTREAM.0 as u32)) != 0 {
                video_eos = true;
            } else {
                if (flags & (MF_SOURCE_READERF_CURRENTMEDIATYPECHANGED.0 as u32)) != 0 {
                    if let Some((cw, ch, dw, dh, stride, iv)) =
                        read_video_type_info(video_reader, pix_fmt)
                    {
                        coded_w = cw;
                        coded_h = ch;
                        src_w = dw;
                        src_h = dh;
                        default_stride = stride;
                        ctrl.interval_us.store(iv, Ordering::Relaxed);
                    }
                }
                if let Some(s) = sample {
                    let vpts_us = ts_100ns / 10;
                    // Guard against non-monotonic backwards B-frame PTS jumping backwards on screen!
                    let is_stale_backwards = !is_live
                        && last_presented_pts_us >= 0
                        && vpts_us < last_presented_pts_us;
                    if !is_stale_backwards {
                        if let Some(frame) = extract_video_frame(
                            s,
                            pix_fmt,
                            coded_w,
                            coded_h,
                            src_w,
                            src_h,
                            default_stride,
                        ) {
                            // CRITICAL: Stage DXVA GPU textures IMMEDIATELY into renderer.src_tex while
                            // IMFSample is STILL ALIVE, then drop IMFSample so the DXVA DPB pool can NEVER
                            // overwrite our slice while waiting for PTS (eliminates forward/backward frame jumping!).
                            let ready_frame = match frame {
                                DecodedVideoFrame::Gpu {
                                    sample: keep_alive,
                                    tex,
                                    subresource,
                                    w,
                                    h,
                                } => match renderer.stage_gpu_tex(&tex, subresource, w, h) {
                                    Ok((sw, sh)) => DecodedVideoFrame::StagedGpu { w: sw, h: sh },
                                    Err(e) => {
                                        eprintln!("[xo-player] GPU stage fallback to CPU: {e}");
                                        match extract_cpu_video_frame(
                                            &keep_alive,
                                            pix_fmt,
                                            coded_w,
                                            coded_h,
                                            src_w,
                                            src_h,
                                            default_stride,
                                        ) {
                                            Some(cpu_f) => cpu_f,
                                            None => continue,
                                        }
                                    }
                                },
                                other => other,
                            };
                            cached_video = Some((vpts_us, ready_frame));
                        }
                    }
                }
            }
        }

        // 4. Present video frame when its PTS reaches master clock (via D3D11 10/14-Tap 4K HLSL shader!)
        if let Some((vpts_us, frame)) = cached_video.take() {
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

            // Live HLS/FLV smooth jitter absorption: if a fragment arrived late (>150ms) or PTS
            // jumped (>1.5s), re-anchor cleanly and RENDER the frame instead of dropping bursts of
            // live frames ("观看直播播放一会卡一会")!
            if is_live && (delta_us < -150_000 || delta_us > 1_500_000) {
                clock_anchor_pts_us = vpts_us;
                clock_anchor_wall = Instant::now();
                ctrl.set_clock_anchor(clock_anchor_pts_us, clock_anchor_wall);
                if delta_us.abs() > 1_500_000 {
                    last_presented_pts_us = -1;
                }
                delta_us = 0;
            }

            // Present opening frame immediately (even if paused during preload) so UI exits Loading without delay!
            let is_opening_frame = ctrl.frame_seq.load(Ordering::Relaxed) == 0;
            if !is_opening_frame && delta_us > 1_500 {
                // Frame is in the future: put back and pace tightly (<0.5ms jitter on 2K/4K 60fps!)
                cached_video = Some((vpts_us, frame));
                let real_wait_us = ((delta_us as f64) / rate) as i64;
                if real_wait_us > 4_000 {
                    let sleep_ms = ((real_wait_us - 2_000) / 1000).clamp(1, 5) as u64;
                    std::thread::sleep(Duration::from_millis(sleep_ms));
                } else {
                    std::thread::yield_now();
                }
                continue;
            }

            // Skip GPU shader pass only if severely behind on VOD (never drop >2 consecutive frames so motion stays smooth)
            let late_thresh = if is_live { -250_000 } else { -100_000 };
            let skip_late = delta_us < late_thresh
                && ctrl.frame_seq.load(Ordering::Relaxed) > 0
                && consecutive_skips < 2;
            if !skip_late {
                consecutive_skips = 0;
                let color_mode = match pcfg.super_res.color_preset.as_str() {
                    "vivid" => 1.0,
                    "cinema" => 2.0,
                    "eyecare" => 3.0,
                    _ => 0.0,
                };
                // ZERO GPU->CPU staging stalls during normal 2K/4K playback!
                // Only read back RGBA on-demand when Screenshot or WinRT OCR explicitly calls readback_session().
                let want_readback = ctrl.readback_req.swap(false, Ordering::AcqRel);
                let mut cap_guard = if want_readback {
                    Some(ctrl.last_rgba.lock())
                } else {
                    None
                };
                let res = match frame {
                    DecodedVideoFrame::StagedGpu { w, h } => renderer.render_staged_src(
                        w,
                        h,
                        pcfg.super_res.mode,
                        pcfg.super_res.sharpness,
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
                        pcfg.super_res.mode,
                        pcfg.super_res.sharpness,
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
                        pcfg.super_res.mode,
                        pcfg.super_res.sharpness,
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
                        pcfg.super_res.mode,
                        pcfg.super_res.sharpness,
                        color_mode,
                        cap_guard.as_deref_mut(),
                    ),
                };
                drop(cap_guard);
                if want_readback {
                    ctrl.readback_seq.fetch_add(1, Ordering::Release);
                }

                match res {
                    Ok((nt_handle, native_id, ow, oh)) => {
                        consecutive_render_errs = 0;
                        ctrl.publish_frame(nt_handle.0 as u64, native_id, ow, oh);
                        TOTAL_FRAMES_RENDERED.fetch_add(1, Ordering::Relaxed);
                        ctrl.state.store(STATE_READY, Ordering::Release);
                        last_presented_pts_us = vpts_us;
                    }
                    Err(e) => {
                        consecutive_render_errs = consecutive_render_errs.saturating_add(1);
                        eprintln!("[xo-player] render error ({consecutive_render_errs}): {e}");
                        if ctrl.frame_seq.load(Ordering::Relaxed) == 0 && consecutive_render_errs >= 10 {
                            ctrl.set_failed(format!("render failed: {e}"));
                            return;
                        }
                    }
                }
            } else {
                consecutive_skips += 1;
                last_presented_pts_us = vpts_us;
            }
            let reported_pos = vpts_us.max(last_audio_pts_us.min(vpts_us));
            ctrl.position_us.store(reported_pos, Ordering::Relaxed);
            if !has_audio {
                ctrl.set_clock_anchor(reported_pos, Instant::now());
            }
        } else if video_eos {
            if !is_live && ctrl.loop_on.load(Ordering::Relaxed) {
                ctrl.seek_req_us.store(0, Ordering::Release);
            } else {
                ctrl.state.store(STATE_ENDED, Ordering::Release);
                std::thread::sleep(Duration::from_millis(16));
            }
        } else {
            std::thread::sleep(Duration::from_millis(2));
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
        // Immediately wake any blocking live HLS/FLV byte stream reads; worker exits & drops MF/D3D11 off-thread
        for s in sess.ctrl.sources.lock().iter() {
            s.close();
        }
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
        sess.ctrl.seek_req_us.store(pos_us.max(0), Ordering::Release);
    }
}

pub fn set_session_rate(id: u64, rate: f64) {
    if let Some(sess) = sessions().lock().get(&id).cloned() {
        if rate.is_finite() && rate > 0.0 {
            sess.ctrl
                .rate_bits
                .store(rate.clamp(0.25, 4.0).to_bits(), Ordering::Relaxed);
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
        }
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
}
