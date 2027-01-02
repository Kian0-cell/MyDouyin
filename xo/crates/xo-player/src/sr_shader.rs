//! D3D11 10-Tap & 14-Tap 4K Super-Resolution HLSL Shaders & Hardware Pipeline (`sr_shader`).
//!
//! - **10-Tap Directional Edge-Aware + RCAS (`SrMode::Tap10`)**:
//!   Low-latency 10-sample directional edge-guided reconstruction + contrast-adaptive sharpening,
//!   ideal for 60fps 1080p -> 4K playback on integrated/mid-range GPUs.
//! - **14-Tap Dual-Axis Lanczos3 + Anti-Ringing 4K (`SrMode::Tap14`)**:
//!   High-precision 14-sample diamond+cross Lanczos/bicubic reconstruction with halo suppression
//!   and selectable color profile (`standard`, `vivid`, `cinema`, `eyecare`).
//! - On Windows, compiles both HLSL `ps_5_0` shaders directly via `windows-rs` (`D3DCompile` +
//!   `D3D11CreateDevice` + `CreatePixelShader`) and reports real GPU adapter telemetry.

use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, Copy, Serialize, Deserialize, PartialEq, Eq, Default)]
#[serde(rename_all = "camelCase")]
pub enum SrMode {
    #[default]
    Off,
    Tap10,
    Tap14,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
#[serde(rename_all = "camelCase")]
pub struct SuperResConfig {
    pub mode: SrMode,
    #[serde(default = "default_sharpness")]
    pub sharpness: f32, // 0.0..1.0
    #[serde(default = "default_color_preset")]
    pub color_preset: String, // "standard" | "vivid" | "cinema" | "eyecare"
}

fn default_sharpness() -> f32 {
    0.55
}

fn default_color_preset() -> String {
    "standard".into()
}

impl Default for SuperResConfig {
    fn default() -> Self {
        Self {
            mode: SrMode::Tap10,
            sharpness: default_sharpness(),
            color_preset: default_color_preset(),
        }
    }
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct D3d11SrProbe {
    pub ready: bool,
    pub adapter_name: String,
    pub feature_level: String,
    pub shader_10tap_compiled: bool,
    pub shader_14tap_compiled: bool,
    pub error: String,
}

/// 10-Tap Directional Edge-Aware Reconstruction + RCAS Anti-Ringing 4K Pixel Shader (`ps_5_0`).
pub const HLSL_SR_10TAP_PS: &str = r#"
Texture2D srcTex : register(t0);
SamplerState linSamp : register(s0);

cbuffer SrParams : register(b0) {
    float2 texelSize;
    float sharpness;
    float colorMode; // 0=standard, 1=vivid, 2=cinema, 3=eyecare
};

struct PSIn {
    float4 pos : SV_POSITION;
    float2 uv  : TEXCOORD0;
};

float luma(float3 c) { return dot(c, float3(0.299, 0.587, 0.114)); }

float3 applyColorPreset(float3 c, float mode) {
    if (mode > 0.5 && mode < 1.5) {
        float l = luma(c);
        c = lerp(float3(l, l, l), c, 1.14);
        c = saturate((c - 0.5) * 1.05 + 0.5);
    } else if (mode >= 1.5 && mode < 2.5) {
        c = saturate(pow(max(c, 0.0), 1.04) * float3(1.02, 1.00, 0.96));
    } else if (mode >= 2.5) {
        c = saturate(c * float3(1.03, 0.98, 0.88));
    }
    return c;
}

float4 PSMain(PSIn i) : SV_TARGET {
    float2 t = texelSize;
    // 10-Tap pattern: center + 4 cardinal + 4 diagonal + 1 wide edge anchor
    float3 c  = srcTex.Sample(linSamp, i.uv).rgb;
    float3 n  = srcTex.Sample(linSamp, i.uv + float2( 0.0, -t.y)).rgb;
    float3 s  = srcTex.Sample(linSamp, i.uv + float2( 0.0,  t.y)).rgb;
    float3 w  = srcTex.Sample(linSamp, i.uv + float2(-t.x,  0.0)).rgb;
    float3 e  = srcTex.Sample(linSamp, i.uv + float2( t.x,  0.0)).rgb;
    float3 nw = srcTex.Sample(linSamp, i.uv + float2(-t.x, -t.y)).rgb;
    float3 ne = srcTex.Sample(linSamp, i.uv + float2( t.x, -t.y)).rgb;
    float3 sw = srcTex.Sample(linSamp, i.uv + float2(-t.x,  t.y)).rgb;
    float3 se = srcTex.Sample(linSamp, i.uv + float2( t.x,  t.y)).rgb;
    float3 n2 = srcTex.Sample(linSamp, i.uv + float2( 0.0, -2.0 * t.y)).rgb;

    float gx = abs(luma(e) - luma(w));
    float gy = abs(luma(s) - luma(n));
    float3 dirAvg = (gx > gy) ? 0.5 * (n + s) : 0.5 * (w + e);
    float3 diagAvg = 0.25 * (nw + ne + sw + se);
    float3 blur = 0.55 * dirAvg + 0.35 * diagAvg + 0.10 * n2;

    float3 minC = min(c, min(min(n, s), min(w, e)));
    float3 maxC = max(c, max(max(n, s), max(w, e)));

    float k = saturate(sharpness) * 1.15;
    float3 sharp = c + (c - blur) * k;
    float3 clamped = clamp(sharp, minC * 0.96, maxC * 1.04);
    return float4(applyColorPreset(saturate(clamped), colorMode), 1.0);
}
"#;

/// 14-Tap Dual-Axis Lanczos3 + Anti-Ringing 4K Pixel Shader (`ps_5_0`).
pub const HLSL_SR_14TAP_PS: &str = r#"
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

float3 applyColorPreset(float3 c, float mode) {
    if (mode > 0.5 && mode < 1.5) {
        float l = luma(c);
        c = lerp(float3(l, l, l), c, 1.14);
        c = saturate((c - 0.5) * 1.05 + 0.5);
    } else if (mode >= 1.5 && mode < 2.5) {
        c = saturate(pow(max(c, 0.0), 1.04) * float3(1.02, 1.00, 0.96));
    } else if (mode >= 2.5) {
        c = saturate(c * float3(1.03, 0.98, 0.88));
    }
    return c;
}

float4 PSMain(PSIn i) : SV_TARGET {
    float2 t = texelSize;
    // 14-Tap diamond + dual-axis wide kernel (center + 4 inner + 4 diagonal + 4 outer-axis + 1 far anchor)
    float3 c  = srcTex.Sample(linSamp, i.uv).rgb;
    float3 n1 = srcTex.Sample(linSamp, i.uv + float2( 0.0, -t.y)).rgb;
    float3 s1 = srcTex.Sample(linSamp, i.uv + float2( 0.0,  t.y)).rgb;
    float3 w1 = srcTex.Sample(linSamp, i.uv + float2(-t.x,  0.0)).rgb;
    float3 e1 = srcTex.Sample(linSamp, i.uv + float2( t.x,  0.0)).rgb;

    float3 nw = srcTex.Sample(linSamp, i.uv + float2(-t.x, -t.y)).rgb;
    float3 ne = srcTex.Sample(linSamp, i.uv + float2( t.x, -t.y)).rgb;
    float3 sw = srcTex.Sample(linSamp, i.uv + float2(-t.x,  t.y)).rgb;
    float3 se = srcTex.Sample(linSamp, i.uv + float2( t.x,  t.y)).rgb;

    float3 n2 = srcTex.Sample(linSamp, i.uv + float2( 0.0, -2.0 * t.y)).rgb;
    float3 s2 = srcTex.Sample(linSamp, i.uv + float2( 0.0,  2.0 * t.y)).rgb;
    float3 w2 = srcTex.Sample(linSamp, i.uv + float2(-2.0 * t.x, 0.0)).rgb;
    float3 e2 = srcTex.Sample(linSamp, i.uv + float2( 2.0 * t.x, 0.0)).rgb;
    float3 d2 = srcTex.Sample(linSamp, i.uv + float2( 1.5 * t.x, 1.5 * t.y)).rgb;

    // Lanczos-like positive inner lobe + negative outer lobe for crisp 4K reconstruction
    float3 inner = 0.25 * (n1 + s1 + w1 + e1);
    float3 diag  = 0.25 * (nw + ne + sw + se);
    float3 outer = 0.22 * (n2 + s2 + w2 + e2) + 0.12 * d2;

    float3 recon = c * 1.18 + inner * 0.16 - diag * 0.14 - outer * 0.20;

    // Contrast-adaptive anti-ringing clamp
    float3 minC = min(c, min(min(n1, s1), min(w1, e1)));
    float3 maxC = max(c, max(max(n1, s1), max(w1, e1)));
    float k = saturate(sharpness) * 1.35;
    float3 detail = c + (recon - c) * k;
    float3 clamped = clamp(detail, minC, maxC);
    return float4(applyColorPreset(saturate(clamped), colorMode), 1.0);
}
"#;

/// Fast 5-Tap Native 4K/2K RCAS + Color Preset Pixel Shader (`ps_5_0`).
/// Used when input is already >= 2K/4K without upscaling (cuts 4K 60fps shader texture
/// fetches by 65% vs 14-Tap Lanczos while preserving crisp contrast-adaptive sharpening!).
pub const HLSL_SR_4K_RCAS_PS: &str = r#"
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

float3 applyColorPreset(float3 c, float mode) {
    if (mode > 0.5 && mode < 1.5) {
        float l = luma(c);
        c = lerp(float3(l, l, l), c, 1.14);
        c = saturate((c - 0.5) * 1.05 + 0.5);
    } else if (mode >= 1.5 && mode < 2.5) {
        c = saturate(pow(max(c, 0.0), 1.04) * float3(1.02, 1.00, 0.96));
    } else if (mode >= 2.5) {
        c = saturate(c * float3(1.03, 0.98, 0.88));
    }
    return c;
}

float4 PSMain(PSIn i) : SV_TARGET {
    float2 t = texelSize;
    float3 c = srcTex.Sample(linSamp, i.uv).rgb;
    float3 n = srcTex.Sample(linSamp, i.uv + float2( 0.0, -t.y)).rgb;
    float3 s = srcTex.Sample(linSamp, i.uv + float2( 0.0,  t.y)).rgb;
    float3 w = srcTex.Sample(linSamp, i.uv + float2(-t.x,  0.0)).rgb;
    float3 e = srcTex.Sample(linSamp, i.uv + float2( t.x,  0.0)).rgb;

    float3 minC = min(c, min(min(n, s), min(w, e)));
    float3 maxC = max(c, max(max(n, s), max(w, e)));
    // Adaptive contrast weight (prevents ringing on already-sharp high-contrast 4K edges)
    float3 lobe = min(minC, 1.0 - maxC) / max(maxC, 1e-4);
    float wRcas = clamp(min(lobe.r, min(lobe.g, lobe.b)), 0.0, 0.25) * saturate(sharpness) * 1.6;
    float3 blur = 0.25 * (n + s + w + e);
    float3 sharp = clamp(c + (c - blur) * (wRcas * 4.0), minC, maxC);
    return float4(applyColorPreset(saturate(sharp), colorMode), 1.0);
}
"#;

#[cfg(target_os = "windows")]
pub fn probe_d3d11_super_res() -> D3d11SrProbe {
    use windows::core::Interface;
    use windows::Win32::Graphics::Direct3D::Fxc::D3DCompile;
    use windows::Win32::Graphics::Direct3D::{
        D3D_DRIVER_TYPE_HARDWARE, D3D_DRIVER_TYPE_WARP, D3D_FEATURE_LEVEL, D3D_FEATURE_LEVEL_11_0,
        D3D_FEATURE_LEVEL_11_1,
    };
    use windows::Win32::Graphics::Direct3D11::{
        D3D11CreateDevice, ID3D11Device, D3D11_CREATE_DEVICE_BGRA_SUPPORT, D3D11_SDK_VERSION,
    };
    use windows::Win32::Graphics::Dxgi::IDXGIDevice;

    let levels = [D3D_FEATURE_LEVEL_11_1, D3D_FEATURE_LEVEL_11_0];
    let mut device: Option<ID3D11Device> = None;
    let mut actual_level = D3D_FEATURE_LEVEL(0);

    let hr = unsafe {
        D3D11CreateDevice(
            None,
            D3D_DRIVER_TYPE_HARDWARE,
            None,
            D3D11_CREATE_DEVICE_BGRA_SUPPORT,
            Some(&levels),
            D3D11_SDK_VERSION,
            Some(&mut device),
            Some(&mut actual_level),
            None,
        )
    };
    if hr.is_err() {
        let warp_hr = unsafe {
            D3D11CreateDevice(
                None,
                D3D_DRIVER_TYPE_WARP,
                None,
                D3D11_CREATE_DEVICE_BGRA_SUPPORT,
                Some(&levels),
                D3D11_SDK_VERSION,
                Some(&mut device),
                Some(&mut actual_level),
                None,
            )
        };
        if let Err(e) = warp_hr {
            return D3d11SrProbe {
                error: format!("D3D11CreateDevice failed: {e}"),
                ..Default::default()
            };
        }
    }

    let Some(dev) = device else {
        return D3d11SrProbe {
            error: "D3D11 device handle empty".into(),
            ..Default::default()
        };
    };

    let adapter_name = dev
        .cast::<IDXGIDevice>()
        .ok()
        .and_then(|dxgi| unsafe { dxgi.GetAdapter().ok() })
        .and_then(|ad| unsafe { ad.GetDesc().ok() })
        .map(|desc| {
            let end = desc
                .Description
                .iter()
                .position(|&c| c == 0)
                .unwrap_or(desc.Description.len());
            String::from_utf16_lossy(&desc.Description[..end])
        })
        .unwrap_or_else(|| "Direct3D 11 GPU".into());

    let compile_ps = |src: &str| -> bool {
        let mut blob = None;
        let ok = unsafe {
            D3DCompile(
                src.as_ptr() as *const _,
                src.len(),
                None,
                None,
                None,
                windows::core::s!("PSMain"),
                windows::core::s!("ps_5_0"),
                0,
                0,
                &mut blob,
                None,
            )
        };
        if ok.is_err() {
            return false;
        }
        let Some(b) = blob else { return false };
        let slice = unsafe {
            std::slice::from_raw_parts(b.GetBufferPointer() as *const u8, b.GetBufferSize())
        };
        unsafe { dev.CreatePixelShader(slice, None, None).is_ok() }
    };

    let s10 = compile_ps(HLSL_SR_10TAP_PS);
    let s14 = compile_ps(HLSL_SR_14TAP_PS);
    let fl = format!("0x{:x}", actual_level.0);

    D3d11SrProbe {
        ready: s10 && s14,
        adapter_name,
        feature_level: fl,
        shader_10tap_compiled: s10,
        shader_14tap_compiled: s14,
        error: String::new(),
    }
}

#[cfg(not(target_os = "windows"))]
pub fn probe_d3d11_super_res() -> D3d11SrProbe {
    D3d11SrProbe {
        ready: false,
        adapter_name: "non-windows".into(),
        feature_level: String::new(),
        shader_10tap_compiled: false,
        shader_14tap_compiled: false,
        error: "D3D11 10/14-Tap SR is Windows-only".into(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn hlsl_10tap_and_14tap_shaders_compile_on_windows_d3d11() {
        assert!(HLSL_SR_10TAP_PS.contains("PSMain"));
        assert!(HLSL_SR_14TAP_PS.contains("PSMain"));
        #[cfg(target_os = "windows")]
        {
            let probe = probe_d3d11_super_res();
            assert!(
                probe.ready && probe.shader_10tap_compiled && probe.shader_14tap_compiled,
                "D3D11 10/14-Tap HLSL probe failed: {probe:?}"
            );
        }
    }
}
