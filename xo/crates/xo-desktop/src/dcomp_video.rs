//! Direct3D 11 + DirectComposition Zero-Copy 4K Video Presenter for `xo-desktop`.
//!
//! Architecture:
//! - Owns the single `IDCompositionDevice` & `IDCompositionTarget` bound to the main Win32 HWND.
//! - Builds a 2-layer hardware visual tree inside `root_visual`:
//!     1. `video_visual` (bottom): bound to `IDXGISwapChain1` (`CreateSwapChainForComposition`),
//!        drawing `xo-player`'s shared D3D11 NT textures directly on GPU with 0 CPU copies!
//!     2. `ui_visual` (top): handed to `ICoreWebView2CompositionController::SetRootVisualTarget`,
//!        rendering our transparent 1:1 desktop UI overlay (top bar, floating-center danmaku capsule,
//!        bottom controls, comment/live drawers) composited cleanly over the 4K hardware video.
//! - Supports dynamic video viewport rects (smoothly shrinks when Comment/Live drawer opens),
//!   fit/cover modes, 90/180/270° rotation, horizontal mirror, and instant preloaded session switching.

#![cfg(target_os = "windows")]

use std::collections::HashMap;
use std::ffi::c_void;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::Arc;

use parking_lot::Mutex;
use serde::{Deserialize, Serialize};
use windows::core::Interface;
use windows::Win32::Foundation::{HANDLE, HWND};
use windows::Win32::Graphics::Direct3D::Fxc::D3DCompile;
use windows::Win32::Graphics::Direct3D::{
    D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST, D3D_DRIVER_TYPE_HARDWARE, D3D_DRIVER_TYPE_WARP,
    D3D_FEATURE_LEVEL_11_0, D3D_FEATURE_LEVEL_11_1,
};
use windows::Win32::Graphics::Direct3D11::{
    D3D11CreateDevice, ID3D11Buffer, ID3D11Device, ID3D11Device1, ID3D11DeviceContext,
    ID3D11Multithread, ID3D11PixelShader, ID3D11RenderTargetView, ID3D11SamplerState,
    ID3D11ShaderResourceView, ID3D11Texture2D, ID3D11VertexShader, D3D11_BIND_CONSTANT_BUFFER,
    D3D11_BUFFER_DESC, D3D11_COMPARISON_NEVER, D3D11_CREATE_DEVICE_BGRA_SUPPORT,
    D3D11_FILTER_MIN_MAG_MIP_LINEAR, D3D11_SAMPLER_DESC, D3D11_SDK_VERSION,
    D3D11_TEXTURE_ADDRESS_CLAMP, D3D11_USAGE_DEFAULT, D3D11_VIEWPORT,
};
use windows::Win32::Graphics::DirectComposition::{
    DCompositionCreateDevice, IDCompositionDevice, IDCompositionTarget, IDCompositionVisual,
};
use windows::Win32::Graphics::Dxgi::Common::{
    DXGI_ALPHA_MODE_PREMULTIPLIED, DXGI_FORMAT_B8G8R8A8_UNORM, DXGI_SAMPLE_DESC,
};
use windows::Win32::Graphics::Dxgi::{
    IDXGIDevice, IDXGIFactory2, IDXGIKeyedMutex, IDXGISwapChain1, DXGI_PRESENT,
    DXGI_SCALING_STRETCH, DXGI_SWAP_CHAIN_DESC1, DXGI_SWAP_CHAIN_FLAG,
    DXGI_SWAP_EFFECT_FLIP_SEQUENTIAL, DXGI_USAGE_RENDER_TARGET_OUTPUT,
};

const HLSL_PRESENT_VS: &str = r#"
struct VSOut {
    float4 pos : SV_POSITION;
    float2 uv  : TEXCOORD0;
};
cbuffer PresentParams : register(b0) {
    float4 quadRect;   // x0, y0, x1, y1 in NDC (-1..1)
    float  rotQuarter; // 0, 1, 2, 3 (90 deg clockwise steps)
    float  mirrorX;    // 0 or 1
    float2 pad0;
};
VSOut VSMain(uint vid : SV_VertexID) {
    float2 corners[6] = {
        float2(0.0, 0.0), float2(1.0, 0.0), float2(0.0, 1.0),
        float2(1.0, 0.0), float2(1.0, 1.0), float2(0.0, 1.0)
    };
    float2 c = corners[vid];
    float2 uv = c;
    if (mirrorX > 0.5) {
        uv.x = 1.0 - uv.x;
    }
    int r = (int)(rotQuarter + 0.5) & 3;
    if (r == 1) {
        uv = float2(uv.y, 1.0 - uv.x);
    } else if (r == 2) {
        uv = float2(1.0 - uv.x, 1.0 - uv.y);
    } else if (r == 3) {
        uv = float2(1.0 - uv.y, uv.x);
    }
    VSOut o;
    o.pos = float4(lerp(quadRect.x, quadRect.z, c.x), lerp(quadRect.y, quadRect.w, c.y), 0.0, 1.0);
    o.uv = uv;
    return o;
}
"#;

const HLSL_PRESENT_PS: &str = r#"
Texture2D srcTex : register(t0);
SamplerState linSamp : register(s0);
struct PSIn {
    float4 pos : SV_POSITION;
    float2 uv  : TEXCOORD0;
};
float4 PSMain(PSIn i) : SV_TARGET {
    float3 rgb = srcTex.Sample(linSamp, i.uv).rgb;
    return float4(rgb, 1.0);
}
"#;

#[repr(C)]
#[derive(Clone, Copy)]
struct PresentCBuffer {
    x0: f32,
    y0: f32,
    x1: f32,
    y1: f32,
    rot_quarter: f32,
    mirror_x: f32,
    pad0: f32,
    pad1: f32,
}

#[derive(Debug, Clone, Copy, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct VideoViewport {
    pub x: f32,
    pub y: f32,
    pub width: f32,
    pub height: f32,
    /// "contain" (default) | "cover"
    pub fit_cover: bool,
    /// Rotation in 90-degree clockwise steps (0, 1, 2, 3)
    pub rotation: u32,
    pub mirror: bool,
    /// Whether the video canvas is visible (false on search/settings full-page views)
    pub visible: bool,
}

impl Default for VideoViewport {
    fn default() -> Self {
        Self {
            x: 0.0,
            y: 44.0,
            width: 1280.0,
            height: 676.0,
            fit_cover: false,
            rotation: 0,
            mirror: false,
            visible: true,
        }
    }
}

struct OpenedSharedTex {
    _tex: ID3D11Texture2D,
    srv: ID3D11ShaderResourceView,
    mutex: IDXGIKeyedMutex,
    last_used_tick: u64,
}

/// Shared control state between the Win32/Axum threads and the D3D11 DirectComposition presenter.
pub struct PresenterControl {
    pub active_session: AtomicU64,
    pub stop: AtomicBool,
    pub dirty: AtomicBool,
    pub viewport: Mutex<VideoViewport>,
    pub window_size: Mutex<(u32, u32)>,
}

impl PresenterControl {
    pub fn new(w: u32, h: u32) -> Arc<Self> {
        Arc::new(Self {
            active_session: AtomicU64::new(0),
            stop: AtomicBool::new(false),
            dirty: AtomicBool::new(true),
            viewport: Mutex::new(VideoViewport {
                x: 0.0,
                y: 44.0,
                width: w as f32,
                height: (h.saturating_sub(44)) as f32,
                ..Default::default()
            }),
            window_size: Mutex::new((w.max(2), h.max(2))),
        })
    }

    pub fn set_active_session(&self, sid: u64) {
        self.active_session.store(sid, Ordering::Release);
        self.dirty.store(true, Ordering::Release);
    }

    pub fn set_window_size(&self, w: u32, h: u32) {
        *self.window_size.lock() = (w.max(2), h.max(2));
        self.dirty.store(true, Ordering::Release);
    }

    pub fn set_viewport(&self, vp: VideoViewport) {
        *self.viewport.lock() = vp;
        self.dirty.store(true, Ordering::Release);
    }
}

/// Owns the DirectComposition tree on the Win32 UI thread; `ui_visual` is passed to WebView2.
pub struct DCompHost {
    pub dcomp_device: IDCompositionDevice,
    pub _target: IDCompositionTarget,
    pub _root_visual: IDCompositionVisual,
    pub _video_visual: IDCompositionVisual,
    pub ui_visual: IDCompositionVisual,
    pub presenter: Arc<Mutex<D3d11VideoPresenter>>,
}

pub struct D3d11VideoPresenter {
    device: ID3D11Device,
    device1: ID3D11Device1,
    ctx: ID3D11DeviceContext,
    swapchain: IDXGISwapChain1,
    rtv: Option<ID3D11RenderTargetView>,
    vs: ID3D11VertexShader,
    ps: ID3D11PixelShader,
    sampler: ID3D11SamplerState,
    cbuf: ID3D11Buffer,
    sc_w: u32,
    sc_h: u32,
    shared_cache: HashMap<u64, OpenedSharedTex>,
    tick: u64,
    last_rendered_sid: u64,
    last_rendered_seq: u64,
}

// D3D11 device has `SetMultithreadProtected(true)` enabled on creation, and every
// access to `D3d11VideoPresenter` is strictly serialized behind `Mutex`.
unsafe impl Send for D3d11VideoPresenter {}

impl DCompHost {
    pub fn new(hwnd: HWND, width: u32, height: u32) -> Result<Self, String> {
        let levels = [D3D_FEATURE_LEVEL_11_1, D3D_FEATURE_LEVEL_11_0];
        let mut device: Option<ID3D11Device> = None;
        let mut ctx: Option<ID3D11DeviceContext> = None;
        unsafe {
            D3D11CreateDevice(
                None,
                D3D_DRIVER_TYPE_HARDWARE,
                None,
                D3D11_CREATE_DEVICE_BGRA_SUPPORT,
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
            .map_err(|e| format!("D3D11CreateDevice: {e}"))?;
        }
        let device = device.ok_or("null D3D11 device")?;
        let ctx = ctx.ok_or("null D3D11 context")?;
        if let Ok(mt) = device.cast::<ID3D11Multithread>() {
            unsafe {
                let _ = mt.SetMultithreadProtected(true);
            }
        }
        let device1: ID3D11Device1 = device
            .cast()
            .map_err(|e| format!("cast ID3D11Device1: {e}"))?;
        let dxgi_device: IDXGIDevice = device
            .cast()
            .map_err(|e| format!("cast IDXGIDevice: {e}"))?;
        let adapter = unsafe {
            dxgi_device
                .GetAdapter()
                .map_err(|e| format!("GetAdapter: {e}"))?
        };
        let factory: IDXGIFactory2 = unsafe {
            adapter
                .GetParent()
                .map_err(|e| format!("GetParent IDXGIFactory2: {e}"))?
        };

        let w = width.max(2);
        let h = height.max(2);
        let sc_desc = DXGI_SWAP_CHAIN_DESC1 {
            Width: w,
            Height: h,
            Format: DXGI_FORMAT_B8G8R8A8_UNORM,
            Stereo: false.into(),
            SampleDesc: DXGI_SAMPLE_DESC { Count: 1, Quality: 0 },
            BufferUsage: DXGI_USAGE_RENDER_TARGET_OUTPUT,
            BufferCount: 2,
            Scaling: DXGI_SCALING_STRETCH,
            SwapEffect: DXGI_SWAP_EFFECT_FLIP_SEQUENTIAL,
            AlphaMode: DXGI_ALPHA_MODE_PREMULTIPLIED,
            Flags: 0,
        };
        let swapchain = unsafe {
            factory
                .CreateSwapChainForComposition(&device, &sc_desc, None)
                .map_err(|e| format!("CreateSwapChainForComposition: {e}"))?
        };

        // DirectComposition visual hierarchy: root -> [video_visual (bottom), ui_visual (top)]
        let dcomp_device: IDCompositionDevice = unsafe {
            DCompositionCreateDevice(&dxgi_device)
                .map_err(|e| format!("DCompositionCreateDevice: {e}"))?
        };
        let target = unsafe {
            dcomp_device
                .CreateTargetForHwnd(hwnd, true)
                .map_err(|e| format!("CreateTargetForHwnd: {e}"))?
        };
        let root_visual = unsafe {
            dcomp_device
                .CreateVisual()
                .map_err(|e| format!("CreateVisual root: {e}"))?
        };
        let video_visual = unsafe {
            dcomp_device
                .CreateVisual()
                .map_err(|e| format!("CreateVisual video: {e}"))?
        };
        let ui_visual = unsafe {
            dcomp_device
                .CreateVisual()
                .map_err(|e| format!("CreateVisual ui: {e}"))?
        };

        unsafe {
            video_visual
                .SetContent(&swapchain)
                .map_err(|e| format!("video_visual.SetContent: {e}"))?;
            root_visual
                .AddVisual(&video_visual, false, None)
                .map_err(|e| format!("AddVisual video: {e}"))?;
            root_visual
                .AddVisual(&ui_visual, true, Some(&video_visual))
                .map_err(|e| format!("AddVisual ui: {e}"))?;
            target
                .SetRoot(&root_visual)
                .map_err(|e| format!("target.SetRoot: {e}"))?;
            dcomp_device
                .Commit()
                .map_err(|e| format!("dcomp.Commit: {e}"))?;
        }

        let vs_blob = compile_hlsl(HLSL_PRESENT_VS, "VSMain", "vs_5_0")?;
        let ps_blob = compile_hlsl(HLSL_PRESENT_PS, "PSMain", "ps_5_0")?;
        let mut vs = None;
        let mut ps = None;
        unsafe {
            device
                .CreateVertexShader(&vs_blob, None, Some(&mut vs))
                .map_err(|e| format!("CreateVertexShader: {e}"))?;
            device
                .CreatePixelShader(&ps_blob, None, Some(&mut ps))
                .map_err(|e| format!("CreatePixelShader: {e}"))?;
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
            ByteWidth: std::mem::size_of::<PresentCBuffer>() as u32,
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

        let mut presenter = D3d11VideoPresenter {
            device,
            device1,
            ctx,
            swapchain,
            rtv: None,
            vs: vs.unwrap(),
            ps: ps.unwrap(),
            sampler: sampler.unwrap(),
            cbuf: cbuf.unwrap(),
            sc_w: w,
            sc_h: h,
            shared_cache: HashMap::new(),
            tick: 0,
            last_rendered_sid: 0,
            last_rendered_seq: 0,
        };
        presenter.rebuild_rtv()?;
        presenter.clear_and_present(false)?;

        Ok(Self {
            dcomp_device,
            _target: target,
            _root_visual: root_visual,
            _video_visual: video_visual,
            ui_visual,
            presenter: Arc::new(Mutex::new(presenter)),
        })
    }

    pub fn commit(&self) {
        unsafe {
            let _ = self.dcomp_device.Commit();
        }
    }
}

impl D3d11VideoPresenter {
    fn rebuild_rtv(&mut self) -> Result<(), String> {
        self.rtv = None;
        let backbuf: ID3D11Texture2D = unsafe {
            self.swapchain
                .GetBuffer(0)
                .map_err(|e| format!("SwapChain::GetBuffer: {e}"))?
        };
        let mut rtv = None;
        unsafe {
            self.device
                .CreateRenderTargetView(&backbuf, None, Some(&mut rtv))
                .map_err(|e| format!("CreateRTV backbuf: {e}"))?;
        }
        self.rtv = rtv;
        Ok(())
    }

    fn ensure_size(&mut self, w: u32, h: u32) -> Result<(), String> {
        let w = w.max(2);
        let h = h.max(2);
        if self.sc_w == w && self.sc_h == h {
            return Ok(());
        }
        self.rtv = None;
        unsafe {
            self.ctx.OMSetRenderTargets(None, None);
            self.ctx.Flush();
            self.swapchain
                .ResizeBuffers(2, w, h, DXGI_FORMAT_B8G8R8A8_UNORM, DXGI_SWAP_CHAIN_FLAG(0))
                .map_err(|e| format!("ResizeBuffers({w}x{h}): {e}"))?;
        }
        self.sc_w = w;
        self.sc_h = h;
        self.rebuild_rtv()?;
        Ok(())
    }

    fn clear_and_present(&mut self, opaque_black: bool) -> Result<(), String> {
        let Some(rtv) = self.rtv.as_ref() else {
            return Ok(());
        };
        let color = if opaque_black {
            [0.0f32, 0.0, 0.0, 1.0]
        } else {
            [0.0f32, 0.0, 0.0, 0.0]
        };
        unsafe {
            self.ctx.ClearRenderTargetView(rtv, &color);
            let _ = self.swapchain.Present(0, DXGI_PRESENT(0));
        }
        Ok(())
    }

    /// Presents one frame if `xo-player` published a newer `frame_seq` or window/viewport changed.
    pub fn tick_present(&mut self, ctrl: &PresenterControl) -> Result<bool, String> {
        self.tick = self.tick.wrapping_add(1);
        let (win_w, win_h) = *ctrl.window_size.lock();
        let size_changed = win_w != self.sc_w || win_h != self.sc_h;
        if size_changed {
            self.ensure_size(win_w, win_h)?;
        }

        let vp = *ctrl.viewport.lock();
        let sid = ctrl.active_session.load(Ordering::Acquire);
        let dirty = ctrl.dirty.swap(false, Ordering::AcqRel) || size_changed;

        if sid == 0 || !vp.visible || vp.width < 2.0 || vp.height < 2.0 {
            if dirty || self.last_rendered_sid != 0 {
                self.last_rendered_sid = 0;
                self.last_rendered_seq = 0;
                self.clear_and_present(false)?;
            }
            return Ok(false);
        }

        let Some(pkt) = xo_player::session_win::poll_session(sid) else {
            if dirty {
                self.clear_and_present(false)?;
            }
            return Ok(false);
        };

        if pkt.nt_handle == 0 || pkt.native_id == 0 || pkt.width == 0 || pkt.height == 0 {
            if dirty {
                self.clear_and_present(false)?;
            }
            return Ok(false);
        }

        if !dirty && sid == self.last_rendered_sid && pkt.frame_seq == self.last_rendered_seq {
            return Ok(false);
        }

        // Open shared NT handle once per native_id and reuse across frames
        if !self.shared_cache.contains_key(&pkt.native_id) {
            let tex: ID3D11Texture2D = unsafe {
                self.device1
                    .OpenSharedResource1(HANDLE(pkt.nt_handle as *mut c_void))
                    .map_err(|e| format!("OpenSharedResource1: {e}"))?
            };
            let mutex: IDXGIKeyedMutex = tex
                .cast()
                .map_err(|e| format!("cast IDXGIKeyedMutex: {e}"))?;
            let mut srv = None;
            unsafe {
                self.device
                    .CreateShaderResourceView(&tex, None, Some(&mut srv))
                    .map_err(|e| format!("CreateSRV shared: {e}"))?;
            }
            self.shared_cache.insert(
                pkt.native_id,
                OpenedSharedTex {
                    _tex: tex,
                    srv: srv.unwrap(),
                    mutex,
                    last_used_tick: self.tick,
                },
            );
        }

        // Evict stale shared textures from previously closed sessions so 4K VRAM is freed promptly
        if self.shared_cache.len() > 8 {
            let cur_tick = self.tick;
            let keep_id = pkt.native_id;
            self.shared_cache
                .retain(|&k, v| k == keep_id || cur_tick.saturating_sub(v.last_used_tick) < 120);
        }

        let entry = self.shared_cache.get_mut(&pkt.native_id).unwrap();
        entry.last_used_tick = self.tick;
        let srv = entry.srv.clone();
        let mutex = entry.mutex.clone();

        // Compute NDC quad rect honoring aspect ratio (contain or cover) & rotation inside `vp`
        let rot_steps = vp.rotation & 3;
        let (eff_vw, eff_vh) = if rot_steps % 2 == 1 {
            (pkt.height as f32, pkt.width as f32)
        } else {
            (pkt.width as f32, pkt.height as f32)
        };
        let video_aspect = (eff_vw / eff_vh.max(1.0)).max(0.01);
        let stage_aspect = (vp.width / vp.height.max(1.0)).max(0.01);

        let (draw_w, draw_h) = if vp.fit_cover {
            if video_aspect > stage_aspect {
                (vp.height * video_aspect, vp.height)
            } else {
                (vp.width, vp.width / video_aspect)
            }
        } else if video_aspect > stage_aspect {
            (vp.width, vp.width / video_aspect)
        } else {
            (vp.height * video_aspect, vp.height)
        };

        let left_px = vp.x + (vp.width - draw_w) * 0.5;
        let top_px = vp.y + (vp.height - draw_h) * 0.5;
        let right_px = left_px + draw_w;
        let bottom_px = top_px + draw_h;

        let sw = self.sc_w as f32;
        let sh = self.sc_h as f32;
        let x0 = (left_px / sw) * 2.0 - 1.0;
        let x1 = (right_px / sw) * 2.0 - 1.0;
        let y0 = 1.0 - (top_px / sh) * 2.0;
        let y1 = 1.0 - (bottom_px / sh) * 2.0;

        let cb = PresentCBuffer {
            x0,
            y0,
            x1,
            y1,
            rot_quarter: rot_steps as f32,
            mirror_x: if vp.mirror { 1.0 } else { 0.0 },
            pad0: 0.0,
            pad1: 0.0,
        };

        let Some(rtv) = self.rtv.as_ref() else {
            return Ok(false);
        };

        unsafe {
            if mutex.AcquireSync(0, 50).is_err() {
                return Ok(false);
            }
            let bg = [0.0f32, 0.0, 0.0, 1.0];
            self.ctx.ClearRenderTargetView(rtv, &bg);
            self.ctx.UpdateSubresource(
                &self.cbuf,
                0,
                None,
                (&cb as *const PresentCBuffer) as *const c_void,
                0,
                0,
            );
            let d3d_vp = D3D11_VIEWPORT {
                TopLeftX: 0.0,
                TopLeftY: 0.0,
                Width: sw,
                Height: sh,
                MinDepth: 0.0,
                MaxDepth: 1.0,
            };
            let rtvs = [Some(rtv.clone())];
            let srvs = [Some(srv)];
            let samps = [Some(self.sampler.clone())];
            let cbufs = [Some(self.cbuf.clone())];
            self.ctx.OMSetRenderTargets(Some(&rtvs), None);
            self.ctx.RSSetViewports(Some(&[d3d_vp]));
            self.ctx
                .IASetPrimitiveTopology(D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
            self.ctx.VSSetShader(&self.vs, None);
            self.ctx.PSSetShader(&self.ps, None);
            self.ctx.VSSetConstantBuffers(0, Some(&cbufs));
            self.ctx.PSSetShaderResources(0, Some(&srvs));
            self.ctx.PSSetSamplers(0, Some(&samps));
            self.ctx.Draw(6, 0);

            let null_srv: [Option<ID3D11ShaderResourceView>; 1] = [None];
            let null_rtv: [Option<ID3D11RenderTargetView>; 1] = [None];
            self.ctx.PSSetShaderResources(0, Some(&null_srv));
            self.ctx.OMSetRenderTargets(Some(&null_rtv), None);
            self.ctx.Flush();
            let _ = mutex.ReleaseSync(0);
            let _ = self.swapchain.Present(0, DXGI_PRESENT(0));
        }

        self.last_rendered_sid = sid;
        self.last_rendered_seq = pkt.frame_seq;
        Ok(true)
    }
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
                let s = std::slice::from_raw_parts(
                    b.GetBufferPointer() as *const u8,
                    b.GetBufferSize(),
                );
                String::from_utf8_lossy(s).into_owned()
            })
            .unwrap_or_default();
        return Err(format!("D3DCompile({entry}/{target}): {e} {msg}"));
    }
    let b = blob.ok_or_else(|| "empty shader blob".to_string())?;
    Ok(unsafe {
        std::slice::from_raw_parts(b.GetBufferPointer() as *const u8, b.GetBufferSize()).to_vec()
    })
}
