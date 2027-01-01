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
    D3D11_BIND_SHADER_RESOURCE, D3D11_BUFFER_DESC, D3D11_COMPARISON_NEVER, D3D11_CPU_ACCESS_READ,
    D3D11_CREATE_DEVICE_BGRA_SUPPORT, D3D11_CREATE_DEVICE_VIDEO_SUPPORT,
    D3D11_FILTER_MIN_MAG_MIP_LINEAR, D3D11_MAPPED_SUBRESOURCE, D3D11_MAP_READ,
    D3D11_RESOURCE_MISC_SHARED_KEYEDMUTEX, D3D11_RESOURCE_MISC_SHARED_NTHANDLE,
    D3D11_SAMPLER_DESC, D3D11_SDK_VERSION, D3D11_TEXTURE2D_DESC, D3D11_TEXTURE_ADDRESS_CLAMP,
    D3D11_USAGE_DEFAULT, D3D11_USAGE_STAGING, D3D11_VIEWPORT,
};
use windows::Win32::Graphics::Dxgi::Common::{DXGI_FORMAT_B8G8R8A8_UNORM, DXGI_SAMPLE_DESC};
use windows::Win32::Graphics::Dxgi::{
    IDXGIKeyedMutex, IDXGIResource1, DXGI_SHARED_RESOURCE_READ, DXGI_SHARED_RESOURCE_WRITE,
};
use windows::Win32::Media::Audio::{
    eMultimedia, eRender, IAudioClient, IAudioRenderClient, IMMDeviceEnumerator,
    MMDeviceEnumerator, AUDCLNT_SHAREMODE_SHARED,
};
use windows::Win32::Media::MediaFoundation::{
    IMFSourceReader, MFCreateAttributes, MFCreateDXGIDeviceManager,
    MFCreateMediaType, MFCreateSourceReaderFromByteStream, MFCreateSourceReaderFromURL,
    MFShutdown, MFStartup, MFAudioFormat_Float, MFMediaType_Audio, MFMediaType_Video,
    MFSTARTUP_LITE, MFVideoFormat_RGB32, MF_MT_AUDIO_AVG_BYTES_PER_SECOND,
    MF_MT_AUDIO_BITS_PER_SAMPLE, MF_MT_AUDIO_BLOCK_ALIGNMENT, MF_MT_AUDIO_NUM_CHANNELS,
    MF_MT_AUDIO_SAMPLES_PER_SECOND, MF_MT_FRAME_RATE, MF_MT_FRAME_SIZE, MF_MT_MAJOR_TYPE,
    MF_MT_SUBTYPE, MF_PD_DURATION, MF_READWRITE_ENABLE_HARDWARE_TRANSFORMS,
    MF_SOURCE_READER_ALL_STREAMS, MF_SOURCE_READER_D3D_MANAGER,
    MF_SOURCE_READER_ENABLE_VIDEO_PROCESSING, MF_SOURCE_READER_FIRST_AUDIO_STREAM,
    MF_SOURCE_READER_FIRST_VIDEO_STREAM, MF_SOURCE_READER_MEDIASOURCE, MF_SOURCE_READERF_ENDOFSTREAM,
    MF_VERSION,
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

fn sessions() -> &'static Mutex<BTreeMap<u64, Arc<PlayerSession>>> {
    SESSIONS.get_or_init(|| Mutex::new(BTreeMap::new()))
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

    // Published playback state (read lock-free by XoPlayerSessionPoll)
    state: AtomicU32,
    out_w: AtomicU32,
    out_h: AtomicU32,
    duration_us: AtomicI64,
    position_us: AtomicI64,
    interval_us: AtomicI64,
    published_handle: AtomicU64,
    published_native_id: AtomicU64,
    frame_seq: AtomicU64,

    // Latest CPU-accessible RGBA snapshot for readback / OCR / screenshots
    last_rgba: Mutex<(u32, u32, Vec<u8>)>,
    // Active Rust byte sources (HLS/FLV/Range/Memory) so close_session unblocks live reads instantly
    sources: Mutex<Vec<Arc<dyn XoByteSource>>>,
}

impl SharedControl {
    fn new(engine: Arc<XoPlayerEngine>) -> Arc<Self> {
        let cfg = engine.status().config;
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
            out_w: AtomicU32::new(0),
            out_h: AtomicU32::new(0),
            duration_us: AtomicI64::new(0),
            position_us: AtomicI64::new(0),
            interval_us: AtomicI64::new(16_667),
            published_handle: AtomicU64::new(0),
            published_native_id: AtomicU64::new(0),
            frame_seq: AtomicU64::new(0),
            last_rgba: Mutex::new((0, 0, Vec::new())),
            sources: Mutex::new(Vec::new()),
        })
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

    fn snapshot(&self) -> XoFramePacket {
        XoFramePacket {
            state: self.state.load(Ordering::Acquire),
            width: self.out_w.load(Ordering::Relaxed),
            height: self.out_h.load(Ordering::Relaxed),
            duration_us: self.duration_us.load(Ordering::Relaxed),
            position_us: self.position_us.load(Ordering::Relaxed),
            interval_us: self.interval_us.load(Ordering::Relaxed),
            nt_handle: self.published_handle.load(Ordering::Acquire) as usize,
            native_id: self.published_native_id.load(Ordering::Acquire),
            frame_seq: self.frame_seq.load(Ordering::Acquire),
        }
    }
}

struct PlayerSession {
    ctrl: Arc<SharedControl>,
    worker: Mutex<Option<JoinHandle<()>>>,
}

impl Drop for PlayerSession {
    fn drop(&mut self) {
        self.ctrl.closed.store(true, Ordering::SeqCst);
        if let Some(h) = self.worker.lock().take() {
            let _ = h.join();
        }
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

struct D3d11SrRenderer {
    device: ID3D11Device,
    ctx: ID3D11DeviceContext,
    vs: ID3D11VertexShader,
    ps_pass: ID3D11PixelShader,
    ps_10tap: ID3D11PixelShader,
    ps_14tap: ID3D11PixelShader,
    sampler: ID3D11SamplerState,
    cbuf: ID3D11Buffer,
    src_tex: Option<ID3D11Texture2D>,
    src_srv: Option<ID3D11ShaderResourceView>,
    src_w: u32,
    src_h: u32,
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

        let vs_blob = compile_hlsl(HLSL_FULLSCREEN_VS, "VSMain", "vs_5_0")?;
        let ps_pass_blob = compile_hlsl(HLSL_PASSTHROUGH_PS, "PSMain", "ps_5_0")?;
        let ps_10_blob = compile_hlsl(HLSL_SR_10TAP_PS, "PSMain", "ps_5_0")?;
        let ps_14_blob = compile_hlsl(HLSL_SR_14TAP_PS, "PSMain", "ps_5_0")?;

        let mut vs = None;
        let mut ps_pass = None;
        let mut ps_10tap = None;
        let mut ps_14tap = None;
        unsafe {
            device
                .CreateVertexShader(&vs_blob, None, Some(&mut vs))
                .map_err(|e| format!("CreateVertexShader: {e}"))?;
            device
                .CreatePixelShader(&ps_pass_blob, None, Some(&mut ps_pass))
                .map_err(|e| format!("CreatePixelShader pass: {e}"))?;
            device
                .CreatePixelShader(&ps_10_blob, None, Some(&mut ps_10tap))
                .map_err(|e| format!("CreatePixelShader 10tap: {e}"))?;
            device
                .CreatePixelShader(&ps_14_blob, None, Some(&mut ps_14tap))
                .map_err(|e| format!("CreatePixelShader 14tap: {e}"))?;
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
            sampler: sampler.unwrap(),
            cbuf: cbuf.unwrap(),
            src_tex: None,
            src_srv: None,
            src_w: 0,
            src_h: 0,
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
            BindFlags: D3D11_BIND_SHADER_RESOURCE.0 as u32,
            ..Default::default()
        };
        let mut tex = None;
        let mut srv = None;
        unsafe {
            self.device
                .CreateTexture2D(&desc, None, Some(&mut tex))
                .map_err(|e| format!("CreateTexture2D src: {e}"))?;
            let t = tex.as_ref().unwrap();
            self.device
                .CreateShaderResourceView(t, None, Some(&mut srv))
                .map_err(|e| format!("CreateSRV src: {e}"))?;
        }
        self.src_tex = tex;
        self.src_srv = srv;
        self.src_w = w;
        self.src_h = h;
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

    /// Uploads one decoded BGRA frame, runs our D3D11 10-Tap / 14-Tap 4K HLSL shader directly
    /// into the next shared ring texture (keyed mutex key 0), and returns `(nt_handle, native_id, out_w, out_h)`.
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
        let (out_w, out_h) = compute_sr_output_size(src_w, src_h, sr_mode);
        let slot_idx = self.next_slot;
        self.next_slot = (self.next_slot + 1) % RING_SLOTS;
        self.ensure_ring_slot(slot_idx, out_w, out_h)?;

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
                .AcquireSync(0, 16)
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

        Ok((slot.nt_handle, slot.native_id, out_w, out_h))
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
        // 100ms shared-mode buffer (100ns units = 1_000_000) for jitter-free playback
        let init_ok = unsafe {
            client
                .Initialize(AUDCLNT_SHAREMODE_SHARED, 0, 1_000_000, 0, fmt_ptr, None)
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

    /// Processes stereo f32 PCM through 10-band EQ + WSOLA tempo and writes available space into WASAPI.
    fn push_stereo_f32(&mut self, stereo: &[f32], eq_cfg: &crate::dsp::EqConfig, rate: f64, volume: f32) -> usize {
        if self.dsp.eq.config() != eq_cfg {
            self.dsp.eq.set_config(eq_cfg.clone());
        }
        self.dsp.tempo.set_tempo(rate);
        self.dsp.volume = volume;
        let processed = self.dsp.process(stereo);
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

struct OpenedReader {
    reader: IMFSourceReader,
    has_video: bool,
    width: u32,
    height: u32,
    duration_us: i64,
    interval_us: i64,
    has_audio: bool,
    is_live: bool,
}

fn create_mf_reader_for_source(
    url_or_mem: EitherSource<'_>,
    device: Option<&ID3D11Device>,
    ctrl: &Arc<SharedControl>,
) -> Result<(IMFSourceReader, bool), String> {
    let mut attrs = None;
    unsafe {
        MFCreateAttributes(&mut attrs, 4).map_err(|e| format!("MFCreateAttributes: {e}"))?;
        let a = attrs.as_ref().unwrap();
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
            let _ = a.SetUINT32(&MF_SOURCE_READER_ENABLE_VIDEO_PROCESSING, 1);
            let _ = a.SetUINT32(&MF_READWRITE_ENABLE_HARDWARE_TRANSFORMS, 1);
        }
    }

    match url_or_mem {
        EitherSource::Memory(bytes) => {
            let src: Arc<dyn XoByteSource> = Arc::new(MemoryByteSource::new(bytes));
            ctrl.sources.lock().push(src.clone());
            let bs = XoComByteStream::create(src)
                .map_err(|e| format!("XoComByteStream::create(mem): {e}"))?;
            let reader = unsafe {
                MFCreateSourceReaderFromByteStream(&bs, attrs.as_ref())
                    .map_err(|e| format!("MFCreateSourceReaderFromByteStream(mem): {e}"))?
            };
            Ok((reader, false))
        }
        EitherSource::Url(url) => {
            if let Ok(Some(src)) = resolve_stream_source(url) {
                let is_live = !src.is_seekable();
                ctrl.sources.lock().push(src.clone());
                let bs = XoComByteStream::create(src)
                    .map_err(|e| format!("XoComByteStream::create({url}): {e}"))?;
                let reader = unsafe {
                    MFCreateSourceReaderFromByteStream(&bs, attrs.as_ref())
                        .map_err(|e| format!("MFCreateSourceReaderFromByteStream: {e}"))?
                };
                return Ok((reader, is_live));
            }
            let reader = unsafe {
                MFCreateSourceReaderFromURL(&HSTRING::from(url), attrs.as_ref())
                    .map_err(|e| format!("MFCreateSourceReaderFromURL: {e}"))?
            };
            Ok((reader, false))
        }
    }
}

enum EitherSource<'a> {
    Url(&'a str),
    Memory(Vec<u8>),
}

fn configure_source_reader(
    src: EitherSource<'_>,
    device: Option<&ID3D11Device>,
    audio_sr: u32,
    want_video: bool,
    want_audio: bool,
    ctrl: &Arc<SharedControl>,
) -> Result<OpenedReader, String> {
    let (reader, is_live) = create_mf_reader_for_source(src, device, ctrl)?;

    // Configure decoded video format: MFVideoFormat_RGB32 (BGRA) when present & requested
    let mut has_video = false;
    let mut width = 0u32;
    let mut height = 0u32;
    let mut interval_us = 16_667i64;

    if want_video {
        if let Ok(vtype) = unsafe { MFCreateMediaType() } {
            let ok = unsafe {
                vtype.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video).is_ok()
                    && vtype.SetGUID(&MF_MT_SUBTYPE, &MFVideoFormat_RGB32).is_ok()
                    && reader
                        .SetCurrentMediaType(
                            MF_SOURCE_READER_FIRST_VIDEO_STREAM.0 as u32,
                            None,
                            &vtype,
                        )
                        .is_ok()
            };
            if ok {
                if let Ok(cur_vtype) =
                    unsafe { reader.GetCurrentMediaType(MF_SOURCE_READER_FIRST_VIDEO_STREAM.0 as u32) }
                {
                    let size_packed = unsafe { cur_vtype.GetUINT64(&MF_MT_FRAME_SIZE).unwrap_or(0) };
                    width = (size_packed >> 32) as u32;
                    height = (size_packed & 0xFFFF_FFFF) as u32;
                    if width > 0 && height > 0 {
                        has_video = true;
                        let fps_packed =
                            unsafe { cur_vtype.GetUINT64(&MF_MT_FRAME_RATE).unwrap_or(0) };
                        let fps_num = (fps_packed >> 32) as i64;
                        let fps_den = (fps_packed & 0xFFFF_FFFF) as i64;
                        if fps_num > 0 && fps_den > 0 {
                            interval_us = ((1_000_000 * fps_den) / fps_num).clamp(4_000, 100_000);
                        }
                    }
                }
            }
        }
    } else {
        unsafe {
            let _ = reader.SetStreamSelection(MF_SOURCE_READER_FIRST_VIDEO_STREAM.0 as u32, false);
        }
    }

    // Configure decoded audio format: stereo IEEE float32 matching WASAPI mix rate
    let has_audio = if want_audio {
        unsafe {
            if let Ok(atype) = MFCreateMediaType() {
                let sr = audio_sr.max(44_100);
                let _ = atype.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Audio);
                let _ = atype.SetGUID(&MF_MT_SUBTYPE, &MFAudioFormat_Float);
                let _ = atype.SetUINT32(&MF_MT_AUDIO_NUM_CHANNELS, 2);
                let _ = atype.SetUINT32(&MF_MT_AUDIO_SAMPLES_PER_SECOND, sr);
                let _ = atype.SetUINT32(&MF_MT_AUDIO_BITS_PER_SAMPLE, 32);
                let _ = atype.SetUINT32(&MF_MT_AUDIO_BLOCK_ALIGNMENT, 8);
                let _ = atype.SetUINT32(&MF_MT_AUDIO_AVG_BYTES_PER_SECOND, sr * 8);
                reader
                    .SetCurrentMediaType(MF_SOURCE_READER_FIRST_AUDIO_STREAM.0 as u32, None, &atype)
                    .is_ok()
            } else {
                false
            }
        }
    } else {
        unsafe {
            let _ = reader.SetStreamSelection(MF_SOURCE_READER_FIRST_AUDIO_STREAM.0 as u32, false);
        }
        false
    };

    if !has_video && !has_audio {
        return Err("stream has neither decodable video nor decodable audio".into());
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
        width,
        height,
        duration_us,
        interval_us,
        has_audio,
        is_live,
    })
}

fn run_playback_loop(input: SessionInput, ctrl: Arc<SharedControl>) {
    let _ = unsafe { CoInitializeEx(None, COINIT_MULTITHREADED) };
    if unsafe { MFStartup(MF_VERSION, MFSTARTUP_LITE).is_err() } {
        ctrl.state.store(STATE_FAILED, Ordering::Release);
        return;
    }

    struct MfGuard {
        ctrl: Arc<SharedControl>,
    }
    impl Drop for MfGuard {
        fn drop(&mut self) {
            for s in self.ctrl.sources.lock().drain(..) {
                s.close();
            }
            unsafe {
                let _ = MFShutdown();
            }
        }
    }
    let _mf_guard = MfGuard { ctrl: ctrl.clone() };

    let mut renderer = match D3d11SrRenderer::new() {
        Ok(r) => r,
        Err(_) => {
            ctrl.state.store(STATE_FAILED, Ordering::Release);
            return;
        }
    };

    let mut audio = WasapiAudioSink::try_open();
    let audio_sr = audio.as_ref().map(|a| a.sample_rate).unwrap_or(48_000);

    // Open single muxed reader OR synchronized Dual-Track DASH (video_reader + audio_reader)
    let (primary, dual_audio): (OpenedReader, Option<OpenedReader>) = match input {
        SessionInput::SingleUrl(url) => match configure_source_reader(
            EitherSource::Url(&url),
            Some(&renderer.device),
            audio_sr,
            true,
            true,
            &ctrl,
        ) {
            Ok(r) => (r, None),
            Err(_) => {
                ctrl.state.store(STATE_FAILED, Ordering::Release);
                return;
            }
        },
        SessionInput::Memory(bytes) => match configure_source_reader(
            EitherSource::Memory(bytes),
            Some(&renderer.device),
            audio_sr,
            true,
            true,
            &ctrl,
        ) {
            Ok(r) => (r, None),
            Err(_) => {
                ctrl.state.store(STATE_FAILED, Ordering::Release);
                return;
            }
        },
        SessionInput::DualUrl { video, audio: aurl } => {
            let v_opened = match configure_source_reader(
                EitherSource::Url(&video),
                Some(&renderer.device),
                audio_sr,
                true,
                false,
                &ctrl,
            ) {
                Ok(r) => r,
                Err(_) => {
                    ctrl.state.store(STATE_FAILED, Ordering::Release);
                    return;
                }
            };
            let a_opened = if !aurl.trim().is_empty() {
                configure_source_reader(
                    EitherSource::Url(&aurl),
                    None,
                    audio_sr,
                    false,
                    true,
                    &ctrl,
                )
                .ok()
            } else {
                None
            };
            (v_opened, a_opened)
        }
    };

    let has_video = primary.has_video;
    let src_w = primary.width;
    let src_h = primary.height;
    let is_live = primary.is_live;
    let duration_us = primary
        .duration_us
        .max(dual_audio.as_ref().map(|a| a.duration_us).unwrap_or(0));
    let interval_us = primary.interval_us;
    let has_audio = dual_audio
        .as_ref()
        .map(|a| a.has_audio)
        .unwrap_or(primary.has_audio);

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

    let mut cached_video: Option<(i64, Vec<u8>)> = None;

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
            ctrl.position_us.store(seek_us, Ordering::Relaxed);
            if ctrl.state.load(Ordering::Relaxed) == STATE_ENDED {
                ctrl.state.store(STATE_READY, Ordering::Release);
            }
        }

        let playing = ctrl.playing.load(Ordering::Relaxed);
        if let Some(a) = audio.as_mut() {
            a.set_playing(playing && clock_initialized);
        }

        if !playing && clock_initialized {
            // Re-anchor clock while paused so resuming continues smoothly without jumping
            clock_anchor_pts_us = ctrl.position_us.load(Ordering::Relaxed);
            clock_anchor_wall = Instant::now();
            std::thread::sleep(Duration::from_millis(8));
            continue;
        }

        let rate = ctrl.rate();
        let volume = ctrl.volume();
        let pcfg = ctrl.engine.status().config;

        // 2. Keep WASAPI audio buffer topped up (Audio-Master A/V Sync)
        if has_audio && !audio_eos {
            if let Some(a) = audio.as_mut() {
                a.drain_to_device();
                let mut pulls = 0;
                while a.queued_duration_us() < 65_000
                    && pulls < 4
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
                    if let Some(s) = sample {
                        if let Ok(buf) = unsafe { s.ConvertToContiguousBuffer() } {
                            let mut ptr = std::ptr::null_mut();
                            let mut cur_len = 0u32;
                            if unsafe { buf.Lock(&mut ptr, None, Some(&mut cur_len)).is_ok() } {
                                let count = (cur_len as usize) / 4;
                                let floats =
                                    unsafe { std::slice::from_raw_parts(ptr as *const f32, count) };
                                a.push_stereo_f32(floats, &pcfg.eq, rate, volume);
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
                        } else {
                            // Gently lock monotonic anchor onto real WASAPI playback clock
                            let wall_est = clock_anchor_pts_us
                                + ((clock_anchor_wall.elapsed().as_micros() as f64) * rate) as i64;
                            if (heard_us - wall_est).abs() > 25_000 {
                                clock_anchor_pts_us = heard_us;
                                clock_anchor_wall = Instant::now();
                            }
                        }
                        // Pure-audio playback (e.g. Bili 听视频 / music mode): mark ready & track position
                        if !has_video {
                            ctrl.position_us.store(heard_us, Ordering::Relaxed);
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
            if hr.is_err() || (flags & (MF_SOURCE_READERF_ENDOFSTREAM.0 as u32)) != 0 {
                video_eos = true;
            } else if let Some(s) = sample {
                if let Ok(buf) = unsafe { s.ConvertToContiguousBuffer() } {
                    let mut ptr = std::ptr::null_mut();
                    let mut cur_len = 0u32;
                    if unsafe { buf.Lock(&mut ptr, None, Some(&mut cur_len)).is_ok() } {
                        let bytes =
                            unsafe { std::slice::from_raw_parts(ptr as *const u8, cur_len as usize) }
                                .to_vec();
                        let _ = unsafe { buf.Unlock() };
                        cached_video = Some((ts_100ns / 10, bytes));
                    }
                }
            }
        }

        // 4. Present video frame when its PTS reaches master clock (via D3D11 10/14-Tap 4K HLSL shader!)
        if let Some((vpts_us, bgra)) = cached_video.take() {
            if !clock_initialized {
                clock_anchor_pts_us = vpts_us;
                clock_anchor_wall = Instant::now();
                clock_initialized = true;
                if let Some(a) = audio.as_mut() {
                    a.set_playing(playing);
                }
            }

            let now_pts_us = clock_anchor_pts_us
                + ((clock_anchor_wall.elapsed().as_micros() as f64) * rate) as i64;
            let mut delta_us = vpts_us - now_pts_us;

            // Live HLS/FLV discontinuity guard: if live PTS jumps > 2s, re-anchor immediately
            if is_live && delta_us.abs() > 2_000_000 {
                clock_anchor_pts_us = vpts_us;
                clock_anchor_wall = Instant::now();
                delta_us = 0;
            }

            if delta_us > 4_000 {
                // Frame is in the future: put back and sleep briefly (keeping WASAPI fed!)
                cached_video = Some((vpts_us, bgra));
                let wait_ms = ((delta_us as f64 / rate) / 1000.0).clamp(1.0, 6.0) as u64;
                std::thread::sleep(Duration::from_millis(wait_ms));
                continue;
            }

            // Skip GPU shader pass only if severely behind (> 80ms) after first frame is already shown
            let skip_late = delta_us < -80_000 && ctrl.frame_seq.load(Ordering::Relaxed) > 0;
            if !skip_late {
                let stride = (bgra.len() / (src_h.max(1) as usize)) as u32;
                let color_mode = match pcfg.super_res.color_preset.as_str() {
                    "vivid" => 1.0,
                    "cinema" => 2.0,
                    "eyecare" => 3.0,
                    _ => 0.0,
                };
                // Refresh CPU snapshot every 4th frame (or first frame) to keep OCR/Screenshot fresh with minimal overhead
                let seq_now = ctrl.frame_seq.load(Ordering::Relaxed);
                let mut cap_guard = if seq_now == 0 || seq_now % 4 == 0 {
                    Some(ctrl.last_rgba.lock())
                } else {
                    None
                };
                let res = renderer.render_bgra(
                    &bgra,
                    src_w,
                    src_h,
                    stride.max(src_w * 4),
                    pcfg.super_res.mode,
                    pcfg.super_res.sharpness,
                    color_mode,
                    cap_guard.as_deref_mut(),
                );
                drop(cap_guard);

                if let Ok((nt_handle, native_id, ow, oh)) = res {
                    ctrl.out_w.store(ow, Ordering::Relaxed);
                    ctrl.out_h.store(oh, Ordering::Relaxed);
                    ctrl.published_handle
                        .store(nt_handle.0 as u64, Ordering::Release);
                    ctrl.published_native_id.store(native_id, Ordering::Release);
                    ctrl.frame_seq.fetch_add(1, Ordering::Release);
                    TOTAL_FRAMES_RENDERED.fetch_add(1, Ordering::Relaxed);
                    ctrl.state.store(STATE_READY, Ordering::Release);
                }
            }
            ctrl.position_us
                .store(vpts_us.max(last_audio_pts_us.min(vpts_us)), Ordering::Relaxed);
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
        // Immediately wake any blocking live HLS/FLV byte stream reads before joining!
        for s in sess.ctrl.sources.lock().iter() {
            s.close();
        }
        if let Some(h) = sess.worker.lock().take() {
            let _ = h.join();
        }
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
    let guard = sess.ctrl.last_rgba.lock();
    let (w, h, ref bytes) = *guard;
    if w == 0 || h == 0 || bytes.is_empty() || dst.len() < bytes.len() {
        return None;
    }
    dst[..bytes.len()].copy_from_slice(bytes);
    Some((w, h, bytes.len()))
}

#[cfg(test)]
mod tests {
    use super::*;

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
}
