//go:build windows

package video

import (
	"fmt"
	"math"
	"sync"
	"syscall"
	"unsafe"
)

// Direct3D 11 Video Processor & Shader COM IIDs & vtable slots (Windows SDK d3d11.h).
var (
	iidID3D11VideoDevice  = guid{0x10EC4D5B, 0x975A, 0x4689, [8]byte{0xB9, 0xE4, 0xD0, 0xAA, 0xC3, 0x0F, 0xE3, 0x33}}
	iidID3D11VideoContext = guid{0x61F21C45, 0x3C0E, 0x4A74, [8]byte{0x9C, 0xEA, 0x67, 0x10, 0x0D, 0x9A, 0xD5, 0xE4}}

	// NVIDIA RTX Video Super Resolution stream extension GUID (mpv / Chromium / VLC).
	guidNVIDIAVSR = guid{0xD43CE1B3, 0x1F4B, 0x48AC, [8]byte{0xBA, 0xEE, 0xC3, 0xC2, 0x53, 0x75, 0xE6, 0xF7}}
	// Intel Video Super Resolution stream extension GUID.
	guidIntelVSR = guid{0x3A21614E, 0xA64B, 0x4E8E, [8]byte{0xA2, 0x1C, 0x8F, 0x5F, 0x7D, 0x71, 0x62, 0x26}}
)

const (
	// ID3D11Device vtable indices
	devCreateBuffer             = 3
	devCreateShaderResourceView = 7
	devCreateRenderTargetView   = 9
	devCreateVertexShader       = 12
	devCreatePixelShader        = 15
	devCreateRasterizerState    = 22
	devCreateSamplerState       = 23

	// ID3D11DeviceContext vtable indices
	ctxPSSetShaderResources = 8
	ctxPSSetShader          = 9
	ctxPSSetSamplers        = 10
	ctxVSSetShader          = 11
	ctxDraw                 = 13
	ctxPSSetConstantBuffers = 16
	ctxIASetInputLayout     = 17
	ctxIASetPrimTopology    = 24
	ctxOMSetRenderTargets   = 33
	ctxOMSetBlendState      = 35
	ctxRSSetState           = 43
	ctxRSSetViewports       = 44
	ctxUpdateSubresource    = 48

	// ID3D11VideoDevice vtable indices
	vdevCreateVideoProcessor           = 4
	vdevCreateVideoProcessorInputView  = 8
	vdevCreateVideoProcessorOutputView = 9
	vdevCreateVideoProcessorEnumerator = 10

	// ID3D11VideoProcessorEnumerator vtable indices
	venumGetFilterRange = 12

	// ID3D11VideoContext vtable indices
	vctxSetOutputTargetRect         = 13
	vctxSetStreamFrameFormat        = 27
	vctxSetStreamSourceRect         = 30
	vctxSetStreamDestRect           = 31
	vctxSetStreamAutoProcessingMode = 37
	vctxSetStreamFilter             = 38
	vctxSetStreamExtension          = 39
	vctxVideoProcessorBlt           = 53

	// ID3DBlob vtable indices
	blobGetBufferPointer = 3
	blobGetBufferSize    = 4

	// D3D11_VIDEO_PROCESSOR_FILTER_EDGE_ENHANCEMENT = 5
	vpFilterEdgeEnhancement = 5
	// D3D11_VIDEO_USAGE_OPTIMAL_QUALITY = 2
	vpUsageOptimalQuality = 2
	// D3D11_VPIV_DIMENSION_TEXTURE2D / D3D11_VPOV_DIMENSION_TEXTURE2D = 1
	vpViewDimTexture2D = 1

	// D3D11 primitive topology: D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST = 4
	d3dTopologyTriangleList = 4
)

type vpContentDesc struct {
	InputFrameFormat uint32
	InputFrameRate   [2]uint32
	InputWidth       uint32
	InputHeight      uint32
	OutputFrameRate  [2]uint32
	OutputWidth      uint32
	OutputHeight     uint32
	Usage            uint32
}

type vpFilterRange struct {
	Minimum    int32
	Maximum    int32
	Default    int32
	Multiplier float32
}

type vpInputViewDesc struct {
	FourCC        uint32
	ViewDimension uint32
	MipSlice      uint32
	ArraySlice    uint32
}

type vpOutputViewDesc struct {
	ViewDimension uint32
	MipSlice      uint32
	ArraySlice    uint32
}

type vpStream struct {
	Enable                int32
	OutputIndex           uint32
	InputFrameOrField     uint32
	PastFrames            uint32
	FutureFrames          uint32
	ppPastSurfaces        uintptr
	pInputSurface         uintptr
	ppFutureSurfaces      uintptr
	ppPastSurfacesRight   uintptr
	pInputSurfaceRight    uintptr
	ppFutureSurfacesRight uintptr
}

type nvidiaVSRParam struct {
	Version uint32
	Method  uint32
	Enable  uint32
}

type d3dBufferDesc struct {
	ByteWidth           uint32
	Usage               uint32
	BindFlags           uint32
	CPUAccessFlags      uint32
	MiscFlags           uint32
	StructureByteStride uint32
}

type d3dSamplerDesc struct {
	Filter         uint32
	AddressU       uint32
	AddressV       uint32
	AddressW       uint32
	MipLODBias     float32
	MaxAnisotropy  uint32
	ComparisonFunc uint32
	BorderColor    [4]float32
	MinLOD         float32
	MaxLOD         float32
}

type d3dRasterizerDesc struct {
	FillMode              uint32
	CullMode              uint32
	FrontCounterClockwise int32
	DepthBias             int32
	DepthBiasClamp        float32
	SlopeScaledDepthBias  float32
	DepthClipEnable       int32
	ScissorEnable         int32
	MultisampleEnable     int32
	AntialiasedLineEnable int32
}

type d3dViewport struct {
	TopLeftX float32
	TopLeftY float32
	Width    float32
	Height   float32
	MinDepth float32
	MaxDepth float32
}

// casParams matches cbuffer CASParams in HLSL (64-byte / 16-byte aligned).
type casParams struct {
	TexelW       float32
	TexelH       float32
	Sharpness    float32
	DetailGain   float32
	ScaleStep    float32
	EdgeWarp     float32
	Vibrance     float32
	SplitCompare float32
	UVScaleX     float32
	UVScaleY     float32
	RawUVScaleX  float32
	RawUVScaleY  float32
	ColorPreset  float32
	_pad0        float32
	_pad1        float32
	_pad2        float32
}

// Fullscreen triangle vertex shader (no vertex buffer needed).
const casVertexShaderHLSL = `
struct VSOut {
	float4 pos : SV_Position;
	float2 uv  : TEXCOORD0;
};
VSOut main(uint vid : SV_VertexID) {
	VSOut o;
	float2 p = float2((vid << 1) & 2, vid & 2);
	o.uv = p;
	o.pos = float4(p.x * 2.0 - 1.0, 1.0 - p.y * 2.0, 0.0, 1.0);
	return o;
}
`

// Dual-Scale Anime4K + 9-Tap FidelityFX RCAS + Local Clarity Ultra Pixel Shader (14 taps):
// 0. True Raw-vs-Enhanced live split-screen compare (left = untouched native frame t1, right = VSR + shader)
// 1. Native-pitch 3x3 neighborhood (9 L1-coherent taps) -> Sobel structure gradient + flat-only rational de-grain
// 2. Zero-extra-derivative 2D Hessian Anime4K Edge-Directed Thinning (1 warped tap) — physically tightens
//    blurry 3-4px lines, text, hair & facial contours into razor-sharp 1-1.5px edges with zero grain boost
// 3. Full 9-tap isotropic FidelityFX RCAS (axial + diagonal crispness) + fine micro-texture clarity pop
// 4. 4-tap wide-radius diamond clarity ring (medium-scale local contrast & depth recovery, noise-cored)
// 5. Adaptive mid-tone perceptual vibrance
const casPixelShaderHLSL = `
Texture2D srcTex : register(t0);
Texture2D rawTex : register(t1);
SamplerState linSamp : register(s0);

cbuffer CASParams : register(b0) {
	float2 texelSize;
	float sharpness;
	float detailGain;
	float scaleStep;
	float edgeWarp;
	float vibrance;
	float splitCompare;
	float2 uvScale;
	float2 rawUVScale;
	float colorPreset;
	float3 _padColor;
};

struct PSIn {
	float4 pos : SV_Position;
	float2 uv  : TEXCOORD0;
};

float luma(float3 c) {
	return dot(c, float3(0.2126, 0.7152, 0.0722));
}

float3 applyColorPreset(float3 rgb, float mode) {
	if (mode < 0.5) {
		return rgb;
	}
	if (mode < 1.5) {
		// Vivid: clean contrast curve + protected chroma boost.
		float l = luma(rgb);
		float3 satRGB = lerp(float3(l, l, l), rgb, 1.16);
		float3 ctr = saturate((satRGB - 0.5) * 1.07 + 0.505);
		return ctr;
	}
	if (mode < 2.5) {
		// Cinema: deeper shadows, gently warm highlights, refined filmic contrast.
		float l = luma(rgb);
		float3 c = saturate((rgb - 0.5) * 1.09 + 0.492);
		float3 warmHi = float3(1.03, 1.005, 0.96);
		float3 coolSh = float3(0.97, 0.99, 1.03);
		c *= lerp(coolSh, warmHi, smoothstep(0.18, 0.78, l));
		return saturate(c);
	}
	// Eye-Care: gentle warm blue-light filter + soft highlight comfort.
	float3 eye = rgb * float3(1.02, 0.955, 0.79);
	eye = pow(saturate(eye), float3(1.03, 1.03, 1.03)) * 0.93;
	return saturate(eye);
}

float3 sampleClamped(float2 p, float2 uvMax) {
	return srcTex.SampleLevel(linSamp, clamp(p, float2(0.0, 0.0), uvMax), 0).rgb;
}

float4 main(PSIn i) : SV_Target {
	float s1 = max(1.0, scaleStep);

	// True live split-screen before/after preview:
	// Left half samples rawTex (untouched native decoded frame before RTX VSR & shader).
	// Right half runs the full hardware VSR + Dual-Scale Anime4K + RCAS reconstruction pipeline.
	if (splitCompare > 0.5) {
		if (abs(i.uv.x - 0.5) < texelSize.x * 1.2) {
			return float4(0.32, 0.90, 1.0, 1.0);
		}
		if (i.uv.x < 0.5) {
			float2 rawMax = max(rawUVScale - texelSize * (s1 * 0.5), float2(0.0, 0.0));
			float2 rawUV = clamp(i.uv * rawUVScale, float2(0.0, 0.0), rawMax);
			return float4(rawTex.SampleLevel(linSamp, rawUV, 0).rgb, 1.0);
		}
	}

	float2 uvMax = max(uvScale - texelSize * 0.5, float2(0.0, 0.0));
	float2 uv = clamp(i.uv * uvScale, float2(0.0, 0.0), uvMax);
	float3 e = sampleClamped(uv, uvMax);

	// Fine output-texel pitch captures true 4K micro-detail (hair, text, eyelashes)
	// while scaling adaptively on 2x-4x low-res upscales so soft ramps & blocks are caught cleanly.
	float p1 = lerp(1.0, min(1.50, s1), 0.33);
	float lowResBoost = saturate((s1 - 2.0) * 0.5);
	float2 dx1 = float2(texelSize.x * p1, 0.0);
	float2 dy1 = float2(0.0, texelSize.y * p1);

	// 9-tap L1-coherent 3x3 neighborhood.
	float3 b = sampleClamped(uv - dy1, uvMax);
	float3 d = sampleClamped(uv - dx1, uvMax);
	float3 f = sampleClamped(uv + dx1, uvMax);
	float3 h = sampleClamped(uv + dy1, uvMax);

	float3 a = sampleClamped(uv - dx1 - dy1, uvMax);
	float3 c = sampleClamped(uv + dx1 - dy1, uvMax);
	float3 g = sampleClamped(uv - dx1 + dy1, uvMax);
	float3 k = sampleClamped(uv + dx1 + dy1, uvMax);

	float lA = luma(a), lB = luma(b), lC = luma(c);
	float lD = luma(d), lE = luma(e), lF = luma(f);
	float lG = luma(g), lH = luma(h), lK = luma(k);

	// Stage 1: Coherent Sobel structure gradient & flat-only rational de-grain.
	// Uncorrelated film grain / H.264 mosquito noise cancels in Sobel while coherent
	// edges & fine textures sum constructively.
	float gx = (lC + 2.0 * lF + lK) - (lA + 2.0 * lD + lG);
	float gy = (lG + 2.0 * lH + lK) - (lA + 2.0 * lB + lC);
	float gradLen = sqrt(gx * gx + gy * gy);
	float gradMag = gradLen * 0.25;

	float lMin = min(min(min(lD, lE), min(lF, lB)), min(min(lA, lC), min(lG, min(lH, lK))));
	float lMax = max(max(max(lD, lE), max(lF, lB)), max(max(lA, lC), max(lG, max(lH, lK))));
	float lumaRange = lMax - lMin;

	// Responsive structure masks: completely quiet on flat/grainy parchment & sky,
	// immediately active on soft real edges and fine textures.
	float edgeMask = smoothstep(0.018, 0.062, gradMag);
	float detailMask = smoothstep(0.022, 0.072, max(gradMag * 1.25, lumaRange * 0.62));

	// Fast rational bilateral clean-up ONLY in flat/noisy zones (zero edge softening).
	const float invSigma2 = 1.0 / (0.040 * 0.040);
	float dA = lA - lE, dB = lB - lE, dC = lC - lE, dD = lD - lE;
	float dF = lF - lE, dG = lG - lE, dH = lH - lE, dK = lK - lE;
	float wA = 0.5 * rcp(1.0 + dA * dA * invSigma2);
	float wB = rcp(1.0 + dB * dB * invSigma2);
	float wC = 0.5 * rcp(1.0 + dC * dC * invSigma2);
	float wD = rcp(1.0 + dD * dD * invSigma2);
	float wF = rcp(1.0 + dF * dF * invSigma2);
	float wG = 0.5 * rcp(1.0 + dG * dG * invSigma2);
	float wH = rcp(1.0 + dH * dH * invSigma2);
	float wK = 0.5 * rcp(1.0 + dK * dK * invSigma2);
	float wSum = 1.5 + wA + wB + wC + wD + wF + wG + wH + wK;
	float3 bilatRGB = (e * 1.5 + a * wA + b * wB + c * wC + d * wD + f * wF + g * wG + h * wH + k * wK) / wSum;
	float flatClean = (1.0 - edgeMask) * (1.0 - smoothstep(0.024, 0.060, lumaRange)) * (0.58 + lowResBoost * 0.14);
	float3 cleanBase = lerp(e, bilatRGB, flatClean);

	// Stage 2: Zero-Extra-Tap 2D Hessian Anime4K Edge-Directed Thinning (1 warped tap).
	// Computes exact 2nd directional derivative along the Sobel edge normal directly from
	// the cached 3x3 luminance grid, tightening soft ramps into crisp 1px edges with zero halos.
	float2 nDir = (gradLen > 1e-4) ? (float2(gx, gy) / gradLen) : float2(0.0, 0.0);
	float dxx = lD + lF - 2.0 * lE;
	float dyy = lB + lH - 2.0 * lE;
	float dxy = 0.25 * (lK - lG - lC + lA);
	float d2 = nDir.x * nDir.x * dxx + 2.0 * nDir.x * nDir.y * dxy + nDir.y * nDir.y * dyy;
	float shock = clamp(-d2 / max(gradMag * 0.45, 0.016), -1.0, 1.0);
	float warpScale = min(2.35, max(1.0, s1)) * edgeWarp * 0.72;
	float2 warpUV = uv + nDir * texelSize * (warpScale * shock * edgeMask);
	float3 warpedRGB = sampleClamped(warpUV, uvMax);
	float3 baseRGB = lerp(cleanBase, warpedRGB, edgeMask * 0.92);

	// Stage 3: Full 9-tap Isotropic FidelityFX RCAS (axial + weighted diagonals).
	float3 mnRGB = min(min(min(d, e), min(f, b)), h);
	float3 mnRGB2 = min(mnRGB, min(min(a, c), min(g, k)));
	float3 localMin = mnRGB2;
	mnRGB += mnRGB2;

	float3 mxRGB = max(max(max(d, e), max(f, b)), h);
	float3 mxRGB2 = max(mxRGB, max(max(a, c), max(g, k)));
	float3 localMax = mxRGB2;
	mxRGB += mxRGB2;

	float3 rcpMRGB = rcp(max(mxRGB, 1e-5));
	float3 ampRGB = saturate(min(mnRGB, 2.0 - mxRGB) * rcpMRGB);
	ampRGB = rsqrt(max(ampRGB, 1e-5));

	float peak = -rcp(lerp(8.5, 5.0, saturate(sharpness)));
	float3 wRGB = rcp(ampRGB) * peak;
	float3 nbAvg = ((b + d + f + h) * 2.0 + (a + c + g + k)) * (1.0 / 12.0);
	float3 rcpWeight = rcp(1.0 + 4.0 * wRGB);
	float3 casRaw = saturate((nbAvg * (4.0 * wRGB) + baseRGB) * rcpWeight);
	float3 casRGB = lerp(baseRGB, casRaw, max(edgeMask, detailMask * 0.78));

	// Stage 4: Dual-Scale Noise-Cored Texture & Local Clarity Recovery.
	// 4a. Fine-scale 3x3 Gaussian detail pop (zero extra texture fetches).
	float3 gaussFine = (baseRGB * 4.0 + (b + d + f + h) * 2.0 + (a + c + g + k)) * (1.0 / 16.0);
	float hiFine = luma(casRGB) - luma(gaussFine);
	float coredFine = sign(hiFine) * max(0.0, abs(hiFine) - 0.008);
	float fineDelta = coredFine / (1.0 + abs(coredFine) * 2.8);

	// 4b. Wide-radius 4-tap rotated diamond clarity ring (4 taps -> 14 total taps).
	// Restores medium-scale 3D local depth & texture separation on faces, hair, clothes & scenery.
	float s2 = p1 * 2.15;
	float2 dDiag = texelSize * s2;
	float3 wNW = sampleClamped(uv + float2(-dDiag.x, -dDiag.y), uvMax);
	float3 wNE = sampleClamped(uv + float2( dDiag.x, -dDiag.y), uvMax);
	float3 wSW = sampleClamped(uv + float2(-dDiag.x,  dDiag.y), uvMax);
	float3 wSE = sampleClamped(uv + float2( dDiag.x,  dDiag.y), uvMax);
	float3 gaussWide = (gaussFine * 2.0 + wNW + wNE + wSW + wSE) * (1.0 / 6.0);
	float hiWide = luma(casRGB) - luma(gaussWide);
	float coredWide = sign(hiWide) * max(0.0, abs(hiWide) - 0.011);
	float wideDelta = coredWide / (1.0 + abs(coredWide) * 3.4);

	float shadowGate = smoothstep(0.022, 0.095, lE);
	float totalDelta = (fineDelta * 0.72 + wideDelta * 0.48) * (detailGain * detailMask * shadowGate);
	float3 outRGB = casRGB + totalDelta;

	// Smart anti-ringing envelope: generous enough for crisp 4K texture pop, tight enough for zero halos.
	float ringMargin = lerp(0.035, 0.072, saturate(sharpness * 0.85));
	outRGB = saturate(clamp(outRGB, localMin - ringMargin, localMax + ringMargin));

	// Stage 5: Adaptive mid-tone perceptual vibrance (vivid clarity without clipping skin tones).
	float midMask = smoothstep(0.06, 0.20, lE) * (1.0 - smoothstep(0.80, 0.96, lE));
	float chMax = max(outRGB.r, max(outRGB.g, outRGB.b));
	float chMin = min(outRGB.r, min(outRGB.g, outRGB.b));
	float sat = chMax - chMin;
	float vibWeight = vibrance * (1.0 - sat) * midMask;
	float lumOut = luma(outRGB);
	outRGB = saturate(lerp(float3(lumOut, lumOut, lumOut), outRGB, 1.0 + vibWeight));
	outRGB = applyColorPreset(outRGB, colorPreset);

	return float4(outRGB, 1.0);
}
`

// High-Detail 10-Tap 4K/60fps GPU Super-Resolution Reconstruction Pixel Shader:
// Designed specifically for 720p->2K, 1080p->4K & 2K->4K at locked 60-120fps (<0.8ms at 3840x2160).
// Uses ONLY 10 L1-cache-coherent texture fetches (9-tap 3x3 + 1 Hessian-warped edge tap) to execute:
// 1. Flat-region rational de-grain (zero sandpaper on compressed backgrounds)
// 2. 2D Hessian Anime4K Edge-Directed Thinning (tightens blurry ramps & lines to 1px crisp edges)
// 3. Full 9-tap Isotropic FidelityFX RCAS (razor-sharp axial + diagonal detail)
// 4. Noise-cored micro-texture detail & local contrast pop + adaptive perceptual vibrance
const casFastPixelShaderHLSL = `
Texture2D srcTex : register(t0);
Texture2D rawTex : register(t1);
SamplerState linSamp : register(s0);

cbuffer CASParams : register(b0) {
	float2 texelSize;
	float sharpness;
	float detailGain;
	float scaleStep;
	float edgeWarp;
	float vibrance;
	float splitCompare;
	float2 uvScale;
	float2 rawUVScale;
	float colorPreset;
	float3 _padColor;
};

struct PSIn {
	float4 pos : SV_Position;
	float2 uv  : TEXCOORD0;
};

float luma(float3 c) {
	return dot(c, float3(0.2126, 0.7152, 0.0722));
}

float3 applyColorPreset(float3 rgb, float mode) {
	if (mode < 0.5) {
		return rgb;
	}
	if (mode < 1.5) {
		// Vivid: clean contrast curve + protected chroma boost.
		float l = luma(rgb);
		float3 satRGB = lerp(float3(l, l, l), rgb, 1.16);
		float3 ctr = saturate((satRGB - 0.5) * 1.07 + 0.505);
		return ctr;
	}
	if (mode < 2.5) {
		// Cinema: deeper shadows, gently warm highlights, refined filmic contrast.
		float l = luma(rgb);
		float3 c = saturate((rgb - 0.5) * 1.09 + 0.492);
		float3 warmHi = float3(1.03, 1.005, 0.96);
		float3 coolSh = float3(0.97, 0.99, 1.03);
		c *= lerp(coolSh, warmHi, smoothstep(0.18, 0.78, l));
		return saturate(c);
	}
	// Eye-Care: gentle warm blue-light filter + soft highlight comfort.
	float3 eye = rgb * float3(1.02, 0.955, 0.79);
	eye = pow(saturate(eye), float3(1.03, 1.03, 1.03)) * 0.93;
	return saturate(eye);
}

float3 sampleClamped(float2 p, float2 uvMax) {
	return srcTex.SampleLevel(linSamp, clamp(p, float2(0.0, 0.0), uvMax), 0).rgb;
}

float4 main(PSIn i) : SV_Target {
	float s1 = max(1.0, scaleStep);
	if (splitCompare > 0.5) {
		if (abs(i.uv.x - 0.5) < texelSize.x * 1.2) {
			return float4(0.32, 0.90, 1.0, 1.0);
		}
		if (i.uv.x < 0.5) {
			float2 rawMax = max(rawUVScale - texelSize * (s1 * 0.5), float2(0.0, 0.0));
			float2 rawUV = clamp(i.uv * rawUVScale, float2(0.0, 0.0), rawMax);
			return float4(rawTex.SampleLevel(linSamp, rawUV, 0).rgb, 1.0);
		}
	}

	float2 uvMax = max(uvScale - texelSize * 0.5, float2(0.0, 0.0));
	float2 uv = clamp(i.uv * uvScale, float2(0.0, 0.0), uvMax);
	float p1 = lerp(1.0, min(1.50, s1), 0.33);
	float lowResBoost = saturate((s1 - 2.0) * 0.5);
	float2 dx = float2(texelSize.x * p1, 0.0);
	float2 dy = float2(0.0, texelSize.y * p1);

	float3 e = sampleClamped(uv, uvMax);
	float3 b = sampleClamped(uv - dy, uvMax);
	float3 d = sampleClamped(uv - dx, uvMax);
	float3 f = sampleClamped(uv + dx, uvMax);
	float3 h = sampleClamped(uv + dy, uvMax);
	float3 a = sampleClamped(uv - dx - dy, uvMax);
	float3 c = sampleClamped(uv + dx - dy, uvMax);
	float3 g = sampleClamped(uv - dx + dy, uvMax);
	float3 k = sampleClamped(uv + dx + dy, uvMax);

	float lA = luma(a), lB = luma(b), lC = luma(c);
	float lD = luma(d), lE = luma(e), lF = luma(f);
	float lG = luma(g), lH = luma(h), lK = luma(k);

	// Sobel structure gradient & noise-immune masks.
	float gx = (lC + 2.0 * lF + lK) - (lA + 2.0 * lD + lG);
	float gy = (lG + 2.0 * lH + lK) - (lA + 2.0 * lB + lC);
	float gradLen = sqrt(gx * gx + gy * gy);
	float gradMag = gradLen * 0.25;

	float lMin = min(min(min(lD, lE), min(lF, lB)), min(min(lA, lC), min(lG, min(lH, lK))));
	float lMax = max(max(max(lD, lE), max(lF, lB)), max(max(lA, lC), max(lG, max(lH, lK))));
	float lumaRange = lMax - lMin;

	float edgeMask = smoothstep(0.018, 0.062, gradMag);
	float detailMask = smoothstep(0.022, 0.072, max(gradMag * 1.25, lumaRange * 0.62));

	// Zero-extra-tap flat-region bilateral grain suppression.
	float flatClean = (1.0 - edgeMask) * (1.0 - smoothstep(0.024, 0.060, lumaRange)) * (0.50 + lowResBoost * 0.14);
	float3 avg3 = (e * 4.0 + (b + d + f + h) * 2.0 + (a + c + g + k)) * (1.0 / 16.0);
	float3 cleanBase = lerp(e, avg3, flatClean);

	// 1-tap 2D Hessian Anime4K Edge-Directed Thinning (10th and final texture tap).
	float2 nDir = (gradLen > 1e-4) ? (float2(gx, gy) / gradLen) : float2(0.0, 0.0);
	float dxx = lD + lF - 2.0 * lE;
	float dyy = lB + lH - 2.0 * lE;
	float dxy = 0.25 * (lK - lG - lC + lA);
	float d2 = nDir.x * nDir.x * dxx + 2.0 * nDir.x * nDir.y * dxy + nDir.y * nDir.y * dyy;
	float shock = clamp(-d2 / max(gradMag * 0.45, 0.016), -1.0, 1.0);
	float2 warpUV = uv + nDir * texelSize * (min(2.35, s1) * edgeWarp * 0.68 * shock * edgeMask);
	float3 baseRGB = lerp(cleanBase, sampleClamped(warpUV, uvMax), edgeMask * 0.90);

	// Full 9-tap Isotropic FidelityFX RCAS.
	float3 mnRGB = min(min(min(d, e), min(f, b)), h);
	float3 mnRGB2 = min(mnRGB, min(min(a, c), min(g, k)));
	float3 localMin = mnRGB2;
	mnRGB += mnRGB2;

	float3 mxRGB = max(max(max(d, e), max(f, b)), h);
	float3 mxRGB2 = max(mxRGB, max(max(a, c), max(g, k)));
	float3 localMax = mxRGB2;
	mxRGB += mxRGB2;

	float3 ampRGB = saturate(min(mnRGB, 2.0 - mxRGB) * rcp(max(mxRGB, 1e-5)));
	ampRGB = rsqrt(max(ampRGB, 1e-5));

	float peak = -rcp(lerp(8.5, 5.0, saturate(sharpness)));
	float3 wRGB = rcp(ampRGB) * peak;
	float3 nbAvg = ((b + d + f + h) * 2.0 + (a + c + g + k)) * (1.0 / 12.0);
	float3 casRaw = saturate((nbAvg * (4.0 * wRGB) + baseRGB) * rcp(1.0 + 4.0 * wRGB));
	float3 casRGB = lerp(baseRGB, casRaw, max(edgeMask, detailMask * 0.78));

	// Zero-extra-tap noise-cored micro-texture detail & clarity boost.
	float hiFine = luma(casRGB) - luma(avg3);
	float coredHi = sign(hiFine) * max(0.0, abs(hiFine) - 0.008);
	float detailDelta = coredHi / (1.0 + abs(coredHi) * 2.8);
	float shadowGate = smoothstep(0.022, 0.095, lE);
	float3 outRGB = casRGB + detailDelta * (detailGain * 0.92 * detailMask * shadowGate);

	float ringMargin = lerp(0.035, 0.072, saturate(sharpness * 0.85));
	outRGB = saturate(clamp(outRGB, localMin - ringMargin, localMax + ringMargin));

	float lumOut = luma(outRGB);
	float midMask = smoothstep(0.06, 0.20, lumOut) * (1.0 - smoothstep(0.80, 0.96, lumOut));
	float sat = max(outRGB.r, max(outRGB.g, outRGB.b)) - min(outRGB.r, min(outRGB.g, outRGB.b));
	outRGB = saturate(lerp(float3(lumOut, lumOut, lumOut), outRGB, 1.0 + vibrance * (1.0 - sat) * midMask));
	outRGB = applyColorPreset(outRGB, colorPreset);

	return float4(outRGB, 1.0);
}
`

var (
	d3dCompilerOnce sync.Once
	d3dCompileMu    sync.Mutex
	procD3DCompile  *syscall.LazyProc
)

func loadD3DCompiler() *syscall.LazyProc {
	d3dCompilerOnce.Do(func() {
		dll := syscall.NewLazyDLL("d3dcompiler_47.dll")
		if dll.Load() == nil {
			p := dll.NewProc("D3DCompile")
			if p.Find() == nil {
				procD3DCompile = p
			}
		}
	})
	return procD3DCompile
}

func compileHLSL(src, entry, target string) ([]byte, error) {
	proc := loadD3DCompiler()
	if proc == nil {
		return nil, fmt.Errorf("d3dcompiler_47.dll unavailable")
	}
	d3dCompileMu.Lock()
	defer d3dCompileMu.Unlock()
	srcBytes := []byte(src)
	entryBytes := append([]byte(entry), 0)
	targetBytes := append([]byte(target), 0)
	var codeBlob, errBlob uintptr
	const d3dCompileOptimizationLevel3 = 1 << 15
	hr, _, _ := proc.Call(
		uintptr(unsafe.Pointer(&srcBytes[0])),
		uintptr(len(srcBytes)),
		0, 0, 0,
		uintptr(unsafe.Pointer(&entryBytes[0])),
		uintptr(unsafe.Pointer(&targetBytes[0])),
		d3dCompileOptimizationLevel3,
		0,
		uintptr(unsafe.Pointer(&codeBlob)),
		uintptr(unsafe.Pointer(&errBlob)),
	)
	if errBlob != 0 {
		free(&errBlob)
	}
	if failed(hr) || codeBlob == 0 {
		return nil, fmt.Errorf("D3DCompile %s failed: %#x", target, uint32(hr))
	}
	defer free(&codeBlob)
	ptr := call(codeBlob, blobGetBufferPointer)
	size := call(codeBlob, blobGetBufferSize)
	if ptr == 0 || size == 0 {
		return nil, fmt.Errorf("D3DCompile %s empty bytecode", target)
	}
	out := make([]byte, size)
	copy(out, unsafe.Slice((*byte)(cptr(ptr)), size))
	return out, nil
}

// casShaderPipeline holds compiled D3D11 shaders & immutable states for the
// GPU FidelityFX CAS pass (full Anime4K+CAS for <=1080p, fast 5-tap CAS for 4K/60fps).
type casShaderPipeline struct {
	vs, ps, psFast uintptr
	sampler        uintptr
	raster         uintptr
	cbuf           uintptr
	failed         bool
}

func (p *casShaderPipeline) close() {
	if p == nil {
		return
	}
	free(&p.cbuf)
	free(&p.raster)
	free(&p.sampler)
	free(&p.psFast)
	free(&p.ps)
	free(&p.vs)
}

func newCASShaderPipeline(dev uintptr) *casShaderPipeline {
	p := &casShaderPipeline{}
	vsCode, err := compileHLSL(casVertexShaderHLSL, "main", "vs_5_0")
	if err != nil {
		p.failed = true
		return p
	}
	psCode, err := compileHLSL(casPixelShaderHLSL, "main", "ps_5_0")
	if err != nil {
		p.failed = true
		return p
	}
	if failed(call(dev, devCreateVertexShader, uintptr(unsafe.Pointer(&vsCode[0])), uintptr(len(vsCode)), 0, uintptr(unsafe.Pointer(&p.vs)))) ||
		failed(call(dev, devCreatePixelShader, uintptr(unsafe.Pointer(&psCode[0])), uintptr(len(psCode)), 0, uintptr(unsafe.Pointer(&p.ps)))) {
		p.close()
		p.failed = true
		return p
	}
	if fastCode, err := compileHLSL(casFastPixelShaderHLSL, "main", "ps_5_0"); err == nil {
		_ = call(dev, devCreatePixelShader, uintptr(unsafe.Pointer(&fastCode[0])), uintptr(len(fastCode)), 0, uintptr(unsafe.Pointer(&p.psFast)))
	}
	// Linear clamp sampler (D3D11_FILTER_MIN_MAG_MIP_LINEAR = 0x15, CLAMP = 3).
	sdesc := d3dSamplerDesc{
		Filter:   0x15,
		AddressU: 3, AddressV: 3, AddressW: 3,
		MaxAnisotropy: 1,
		MaxLOD:        3.402823466e+38,
	}
	if failed(call(dev, devCreateSamplerState, uintptr(unsafe.Pointer(&sdesc)), uintptr(unsafe.Pointer(&p.sampler)))) {
		p.close()
		p.failed = true
		return p
	}
	// Solid, CullNone rasterizer (FILL_SOLID = 3, CULL_NONE = 1).
	rdesc := d3dRasterizerDesc{FillMode: 3, CullMode: 1, DepthClipEnable: 1}
	if failed(call(dev, devCreateRasterizerState, uintptr(unsafe.Pointer(&rdesc)), uintptr(unsafe.Pointer(&p.raster)))) {
		p.close()
		p.failed = true
		return p
	}
	// Constant buffer for casParams (64 bytes, D3D11_BIND_CONSTANT_BUFFER = 4).
	bdesc := d3dBufferDesc{ByteWidth: 64, Usage: 0, BindFlags: 4}
	if failed(call(dev, devCreateBuffer, uintptr(unsafe.Pointer(&bdesc)), 0, uintptr(unsafe.Pointer(&p.cbuf)))) {
		p.close()
		p.failed = true
		return p
	}
	return p
}

// d3d11VSR holds the per-engine Direct3D 11 VideoProcessor + FidelityFX CAS
// GPU shader pipeline used to upscale and sharpen decoded frames directly on GPU.
type d3d11VSR struct {
	vdev, vctx         uintptr
	enum, proc         uintptr
	srcTex, srcIV      uintptr
	srcSRV             uintptr
	upTex, upOV, upSRV uintptr
	cas                *casShaderPipeline
	sharedDev          bool // true when vdev/vctx/cas are borrowed from shared videoDevice
	inW, inH           int
	srcTexW, srcTexH   int
	upTexW, upTexH     int
	outW, outH         int
	mode               SuperResMode
	strength           SuperResStrength
	upscaled           bool
	vendorName         string
	failed             bool
}

func (v *d3d11VSR) close() {
	if v == nil {
		return
	}
	v.resetPipeline()
	if !v.sharedDev {
		if v.cas != nil {
			v.cas.close()
			v.cas = nil
		}
		free(&v.vctx)
		free(&v.vdev)
	} else {
		v.cas = nil
		v.vctx = 0
		v.vdev = 0
	}
}

func (v *d3d11VSR) resetPipeline() {
	free(&v.upSRV)
	free(&v.upOV)
	free(&v.upTex)
	free(&v.srcSRV)
	free(&v.srcIV)
	free(&v.srcTex)
	free(&v.proc)
	free(&v.enum)
	v.inW, v.inH, v.srcTexW, v.srcTexH, v.outW, v.outH = 0, 0, 0, 0, 0, 0
	v.upscaled = false
}

func (e *mfEngine) ensureVSR(inW, inH, outW, outH int, mode SuperResMode, strength SuperResStrength) *d3d11VSR {
	if e.vdev == nil || (e.vsr != nil && e.vsr.failed) {
		return nil
	}
	dev := e.vdev.dev
	ctx := e.vdev.ctx
	if e.vsr == nil {
		// First try borrowing a warm same-resolution VSR pipeline from the shared
		// videoDevice cache (0ms VRAM + RTX Tensor Core reuse on Douyin feed swipes!).
		if recycled := e.vdev.takeRecycledVSR(inW, inH, outW, outH, mode); recycled != nil {
			e.vsr = recycled
		} else {
			v := &d3d11VSR{}
			// Borrow process-shared ID3D11VideoDevice/Context & pre-compiled HLSL
			// shader pipeline from videoDevice when available (0ms per video switch!).
			if e.vdev.vdev != 0 && e.vdev.vctx != 0 {
				v.vdev = e.vdev.vdev
				v.vctx = e.vdev.vctx
				v.cas = e.vdev.ensureSharedCAS()
				v.sharedDev = true
			} else {
				_ = call(dev, comQueryInterface, uintptr(unsafe.Pointer(&iidID3D11VideoDevice)), uintptr(unsafe.Pointer(&v.vdev)))
				_ = call(ctx, comQueryInterface, uintptr(unsafe.Pointer(&iidID3D11VideoContext)), uintptr(unsafe.Pointer(&v.vctx)))
				v.cas = newCASShaderPipeline(dev)
			}
			if (v.vdev == 0 || v.vctx == 0) && (v.cas == nil || v.cas.failed) {
				v.close()
				v.failed = true
				e.vsr = v
				return nil
			}
			e.vsr = v
		}
	}
	v := e.vsr
	wantUpscale := outW > inW || outH > inH
	if v.srcTex != 0 && v.inW == inW && v.inH == inH && v.outW == outW && v.outH == outH && v.mode == mode {
		if v.strength != strength {
			// Zero-teardown in-place strength update: keep 4K textures & VideoProcessor
			// alive and only adjust the D3D11 edge filter (non-RTX) + live stats!
			v.strength = strength
			if v.upscaled && v.vendorName != "RTX超分" && v.enum != 0 && v.proc != 0 {
				var fr vpFilterRange
				if !failed(call(v.enum, venumGetFilterRange, vpFilterEdgeEnhancement, uintptr(unsafe.Pointer(&fr)))) && fr.Maximum > fr.Default {
					frac := float64(0.42)
					switch strength {
					case SuperResLight:
						frac = 0.22
					case SuperResStrong:
						frac = 0.62
					case SuperResUltra:
						frac = 0.78
					}
					level := fr.Default + int32(float64(fr.Maximum-fr.Default)*frac)
					call(v.vctx, vctxSetStreamFilter, v.proc, 0, vpFilterEdgeEnhancement, 1, uintptr(level))
				}
			}
			casOK := v.cas != nil && !v.cas.failed && ((v.upscaled && v.upSRV != 0) || (!v.upscaled && v.srcSRV != 0))
			v.publishStats(wantUpscale, casOK)
		}
		return v
	}
	// Release cached output views on all ring frames before recreating the enumerator.
	for i := range e.ring {
		free(&e.ring[i].ov)
		free(&e.ring[i].rtv)
	}
	v.resetPipeline()

	const (
		formatB8G8R8A8Unorm = 87
		usageDefault        = 0
		bindShaderResource  = 0x8
		bindRenderTarget    = 0x20
	)
	// Pad non-8-aligned cropped ultrawide inputs (e.g. 1920x818 -> 1920x832,
	// 2340x1080 -> 2352x1088) to 16-pixel macroblock boundaries so BOTH
	// TransferVideoFrame AND NVIDIA RTX VSR / Intel VSR / D3D11 VideoProcessor
	// operate exclusively on full 16-aligned surfaces (zero row-stride shear),
	// then crop the padded border away cleanly via exact UV scaling in runCASPass.
	srcTexW, srcTexH := inW, inH
	upTexW, upTexH := outW, outH
	if wantUpscale && (inW%8 != 0 || inH%8 != 0) {
		srcTexW = (inW + 15) &^ 15
		srcTexH = (inH + 15) &^ 15
		scaleX := float64(outW) / float64(inW)
		scaleY := float64(outH) / float64(inH)
		upTexW = (int(math.Ceil(float64(srcTexW)*scaleX)) + 15) &^ 15
		upTexH = (int(math.Ceil(float64(srcTexH)*scaleY)) + 15) &^ 15
		if upTexW > 4096 {
			upTexW = 4096
		}
		if upTexH > 4096 {
			upTexH = 4096
		}
	}
	tdesc := texture2DDesc{
		Width: uint32(srcTexW), Height: uint32(srcTexH), MipLevels: 1, ArraySize: 1,
		Format: formatB8G8R8A8Unorm, SampleCount: 1,
		Usage: usageDefault, BindFlags: bindShaderResource | bindRenderTarget,
	}
	if failed(call(dev, devCreateTexture2D, uintptr(unsafe.Pointer(&tdesc)), 0, uintptr(unsafe.Pointer(&v.srcTex)))) {
		v.failed = true
		return nil
	}
	_ = call(dev, devCreateShaderResourceView, v.srcTex, 0, uintptr(unsafe.Pointer(&v.srcSRV)))

	// When input is padded, CAS shader is required to UV-crop out the padded border.
	canRunVP := wantUpscale && v.vdev != 0 && v.vctx != 0 && (srcTexW == inW && srcTexH == inH || (v.cas != nil && !v.cas.failed))

	vendor := ""
	if canRunVP {
		fpsNum := uint32(math.Round(e.currentFPS()))
		if fpsNum < 15 || fpsNum > 240 {
			fpsNum = 60
		}
		cdesc := vpContentDesc{
			InputFrameFormat: 0,
			InputFrameRate:   [2]uint32{fpsNum, 1},
			InputWidth:       uint32(srcTexW),
			InputHeight:      uint32(srcTexH),
			OutputFrameRate:  [2]uint32{fpsNum, 1},
			OutputWidth:      uint32(upTexW),
			OutputHeight:     uint32(upTexH),
			Usage:            vpUsageOptimalQuality,
		}
		if !failed(call(v.vdev, vdevCreateVideoProcessorEnumerator, uintptr(unsafe.Pointer(&cdesc)), uintptr(unsafe.Pointer(&v.enum)))) &&
			!failed(call(v.vdev, vdevCreateVideoProcessor, v.enum, 0, uintptr(unsafe.Pointer(&v.proc)))) {
			ivDesc := vpInputViewDesc{ViewDimension: vpViewDimTexture2D}
			if !failed(call(v.vdev, vdevCreateVideoProcessorInputView, v.srcTex, v.enum, uintptr(unsafe.Pointer(&ivDesc)), uintptr(unsafe.Pointer(&v.srcIV)))) {
				call(v.vctx, vctxSetStreamFrameFormat, v.proc, 0, 0)
				// Feed the full 16-aligned surface to VideoProcessor / RTX VSR so
				// NVIDIA Tensor Core kernels never see a non-8-aligned srcRect/dstRect.
				srcRect := [4]int32{0, 0, int32(srcTexW), int32(srcTexH)}
				dstRect := [4]int32{0, 0, int32(upTexW), int32(upTexH)}
				call(v.vctx, vctxSetStreamSourceRect, v.proc, 0, 1, uintptr(unsafe.Pointer(&srcRect)))
				call(v.vctx, vctxSetStreamDestRect, v.proc, 0, 1, uintptr(unsafe.Pointer(&dstRect)))
				call(v.vctx, vctxSetOutputTargetRect, v.proc, 1, uintptr(unsafe.Pointer(&dstRect)))

				tryNVIDIA := func() bool {
					param := nvidiaVSRParam{Version: 1, Method: 2, Enable: 1}
					hr := call(v.vctx, vctxSetStreamExtension, v.proc, 0, uintptr(unsafe.Pointer(&guidNVIDIAVSR)), unsafe.Sizeof(param), uintptr(unsafe.Pointer(&param)))
					if !failed(hr) {
						vendor = "RTX超分"
						return true
					}
					return false
				}
				tryIntel := func() bool {
					param := uint32(1)
					hr := call(v.vctx, vctxSetStreamExtension, v.proc, 0, uintptr(unsafe.Pointer(&guidIntelVSR)), unsafe.Sizeof(param), uintptr(unsafe.Pointer(&param)))
					if !failed(hr) {
						vendor = "Intel VSR"
						return true
					}
					return false
				}
				switch mode {
				case SuperResRTX:
					if !tryNVIDIA() {
						vendor = "D3D11超分"
					}
				case SuperResIntel:
					if !tryIntel() {
						vendor = "D3D11超分"
					}
				case SuperResAuto:
					if !tryNVIDIA() && !tryIntel() {
						vendor = "D3D11超分"
					}
				default:
					vendor = "D3D11超分"
				}

				// NVIDIA RTX VSR requires AutoProcessingMode=0 and no conflicting stream filters
				// so the Tensor Core neural upscaler stays active; non-NVIDIA modes use D3D11 auto-processing.
				if vendor == "RTX超分" {
					call(v.vctx, vctxSetStreamAutoProcessingMode, v.proc, 0, 0)
				} else {
					call(v.vctx, vctxSetStreamAutoProcessingMode, v.proc, 0, 1)
					var fr vpFilterRange
					if !failed(call(v.enum, venumGetFilterRange, vpFilterEdgeEnhancement, uintptr(unsafe.Pointer(&fr)))) && fr.Maximum > fr.Default {
						frac := float64(0.42)
						switch strength {
						case SuperResLight:
							frac = 0.22
						case SuperResStrong:
							frac = 0.62
						case SuperResUltra:
							frac = 0.78
						}
						level := fr.Default + int32(float64(fr.Maximum-fr.Default)*frac)
						call(v.vctx, vctxSetStreamFilter, v.proc, 0, vpFilterEdgeEnhancement, 1, uintptr(level))
					}
				}

				// If GPU CAS pixel shader is ready, allocate intermediate upscaled texture.
				if v.cas != nil && !v.cas.failed {
					udesc := texture2DDesc{
						Width: uint32(upTexW), Height: uint32(upTexH), MipLevels: 1, ArraySize: 1,
						Format: formatB8G8R8A8Unorm, SampleCount: 1,
						Usage: usageDefault, BindFlags: bindShaderResource | bindRenderTarget,
					}
					if !failed(call(dev, devCreateTexture2D, uintptr(unsafe.Pointer(&udesc)), 0, uintptr(unsafe.Pointer(&v.upTex)))) {
						ovDesc := vpOutputViewDesc{ViewDimension: vpViewDimTexture2D}
						if failed(call(v.vdev, vdevCreateVideoProcessorOutputView, v.upTex, v.enum, uintptr(unsafe.Pointer(&ovDesc)), uintptr(unsafe.Pointer(&v.upOV)))) ||
							failed(call(dev, devCreateShaderResourceView, v.upTex, 0, uintptr(unsafe.Pointer(&v.upSRV)))) {
							free(&v.upSRV)
							free(&v.upOV)
							free(&v.upTex)
						}
					}
				}
				v.upscaled = true
			} else {
				free(&v.proc)
				free(&v.enum)
			}
		} else {
			free(&v.proc)
			free(&v.enum)
		}
	}

	casOK := v.cas != nil && !v.cas.failed && ((v.upscaled && v.upSRV != 0) || (!v.upscaled && v.srcSRV != 0))
	if !v.upscaled && !casOK {
		v.resetPipeline()
		return nil
	}

	v.inW, v.inH, v.srcTexW, v.srcTexH, v.upTexW, v.upTexH, v.outW, v.outH = inW, inH, srcTexW, srcTexH, upTexW, upTexH, outW, outH
	v.mode, v.strength = mode, strength
	v.vendorName = vendor
	v.publishStats(wantUpscale, casOK)
	return v
}

func (v *d3d11VSR) publishStats(wantUpscale, casOK bool) {
	var badge, backend string
	inTag := formatResTag(v.inW, v.inH)
	outTag := formatResTag(v.outW, v.outH)
	if v.upscaled {
		if inTag != outTag {
			badge = fmt.Sprintf("%s %s→%s", v.vendorName, inTag, outTag)
		} else {
			badge = fmt.Sprintf("%s %s", v.vendorName, outTag)
		}
		if casOK {
			shaderTag := "10-Tap 4K精修"
			if v.strength == SuperResUltra || (v.outW*v.outH <= 2_500_000 && !(v.inW*v.inH >= 2_000_000 && v.upscaled)) {
				shaderTag = "14-Tap 双尺度极致"
			}
			backend = fmt.Sprintf("%s + %s [%s] (%dx%d → %dx%d)", v.vendorName, shaderTag, strengthLabel(v.strength), v.inW, v.inH, v.outW, v.outH)
		} else {
			backend = fmt.Sprintf("%s 硬件升频 (%dx%d → %dx%d)", v.vendorName, v.inW, v.inH, v.outW, v.outH)
		}
	} else if wantUpscale && casOK {
		if inTag != outTag {
			badge = fmt.Sprintf("着色器超分 %s→%s", inTag, outTag)
		} else {
			badge = fmt.Sprintf("着色器超分 %s", outTag)
		}
		backend = fmt.Sprintf("GPU 边缘收细·RCAS 升频 [%s] (%dx%d → %dx%d)", strengthLabel(v.strength), v.inW, v.inH, v.outW, v.outH)
	} else {
		badge = fmt.Sprintf("边缘超分 %s", outTag)
		backend = fmt.Sprintf("双尺度边缘收细 + RCAS [%s] (原片 %dx%d)", strengthLabel(v.strength), v.inW, v.inH)
	}
	setActiveSuperResStats(SuperResStats{
		Active:    true,
		Mode:      v.mode,
		Strength:  v.strength,
		InW:       v.inW,
		InH:       v.inH,
		OutW:      v.outW,
		OutH:      v.outH,
		CASActive: casOK,
		Badge:     badge,
		Backend:   backend,
	})
}

func (v *d3d11VSR) runCASPass(ctx, srv, rawSRV, rtv uintptr, inW, inH, srvW, srvH, rawTexW, rawTexH, outW, outH int, strength SuperResStrength, splitCompare bool) {
	sharp, detailGain, edgeWarp, vibrance := strengthCASParams(strength)
	if v.mode == SuperResOff {
		sharp, detailGain, edgeWarp, vibrance = 0, 0, 0, 0
	}
	scaleStep := float32(1.0)
	if inW > 0 && outW > inW {
		scaleStep = float32(outW) / float32(inW)
		if scaleStep > 4.0 {
			scaleStep = 4.0
		}
	}
	splitVal := float32(0.0)
	if splitCompare {
		splitVal = 1.0
	}
	uvScaleX, uvScaleY := float32(1.0), float32(1.0)
	if v.srcTexW > 0 && v.inW > 0 && v.inW < v.srcTexW && rawTexW == v.srcTexW {
		// Map [0..1] onto the real content region [0..inW/srcTexW], pulling back
		// half a source texel so CAS/bilinear never bleeds the black padding edge.
		uvScaleX = (float32(v.inW) - 0.5) / float32(v.srcTexW)
		if uvScaleX <= 0 {
			uvScaleX = float32(v.inW) / float32(v.srcTexW)
		}
	}
	if v.srcTexH > 0 && v.inH > 0 && v.inH < v.srcTexH && rawTexH == v.srcTexH {
		uvScaleY = (float32(v.inH) - 0.5) / float32(v.srcTexH)
		if uvScaleY <= 0 {
			uvScaleY = float32(v.inH) / float32(v.srcTexH)
		}
	}
	if rawSRV == 0 {
		rawSRV = srv
		rawTexW, rawTexH = srvW, srvH
	}
	rawUVScaleX, rawUVScaleY := uvScaleX, uvScaleY
	texW, texH := srvW, srvH
	if texW <= 0 {
		texW = outW
	}
	if texH <= 0 {
		texH = outH
	}
	// Refine sharpening slightly on native 4K masters (scaleStep == 1.0) so
	// crisp 4K sources gain clarity without looking over-processed.
	if scaleStep <= 1.02 && (inW >= 3400 || inH >= 3400) {
		sharp *= 0.84
		detailGain *= 0.78
	}
	params := casParams{
		TexelW:       1.0 / float32(texW),
		TexelH:       1.0 / float32(texH),
		Sharpness:    sharp,
		DetailGain:   detailGain,
		ScaleStep:    scaleStep,
		EdgeWarp:     edgeWarp,
		Vibrance:     vibrance,
		SplitCompare: splitVal,
		UVScaleX:     uvScaleX,
		UVScaleY:     uvScaleY,
		RawUVScaleX:  rawUVScaleX,
		RawUVScaleY:  rawUVScaleY,
		ColorPreset:  float32(GetVideoColorPreset()),
	}
	call(ctx, ctxUpdateSubresource, v.cas.cbuf, 0, 0, uintptr(unsafe.Pointer(&params)), 0, 0)

	vp := d3dViewport{Width: float32(outW), Height: float32(outH), MaxDepth: 1.0}
	srvs := [2]uintptr{srv, rawSRV}
	call(ctx, ctxOMSetRenderTargets, 1, uintptr(unsafe.Pointer(&rtv)), 0)
	call(ctx, ctxOMSetBlendState, 0, 0, 0xffffffff)
	call(ctx, ctxRSSetState, v.cas.raster)
	call(ctx, ctxRSSetViewports, 1, uintptr(unsafe.Pointer(&vp)))
	call(ctx, ctxIASetInputLayout, 0)
	call(ctx, ctxIASetPrimTopology, d3dTopologyTriangleList)
	// Shader dispatch:
	// - SuperResUltra or <=2.5M px (non-HFR) outputs: full 14-tap Dual-Scale Anime4K + 9-Tap RCAS + Wide Clarity.
	// - High-pixel-rate 2K/4K (>2.5M px or >=48fps 2K+/4K): 10-tap 4K Edge-Thinning + 9-Tap RCAS + Micro-Clarity
	//   to keep 4 GB–8 GB GPUs locked at rock-steady 60/120fps without frame-time spikes.
	ps := v.cas.ps
	highFPS := ActiveVideoFPS() >= 48 && outW*outH >= 2_000_000
	if strength != SuperResUltra && v.cas.psFast != 0 && (outW*outH > 2_500_000 || highFPS || (inW*inH >= 2_000_000 && v.upscaled)) {
		ps = v.cas.psFast
	}
	call(ctx, ctxVSSetShader, v.cas.vs, 0, 0)
	call(ctx, ctxPSSetShader, ps, 0, 0)
	call(ctx, ctxPSSetConstantBuffers, 0, 1, uintptr(unsafe.Pointer(&v.cas.cbuf)))
	call(ctx, ctxPSSetSamplers, 0, 1, uintptr(unsafe.Pointer(&v.cas.sampler)))
	call(ctx, ctxPSSetShaderResources, 0, 2, uintptr(unsafe.Pointer(&srvs[0])))
	call(ctx, ctxDraw, 3, 0)

	// Unbind only SRVs and RTV instead of calling heavy ctxClearState() every
	// frame, avoiding driver command-queue pipeline flushes that cause 2K/4K FPS jitter.
	var nullSRVs [2]uintptr
	var nullRTV uintptr
	call(ctx, ctxPSSetShaderResources, 0, 2, uintptr(unsafe.Pointer(&nullSRVs[0])))
	call(ctx, ctxOMSetRenderTargets, 1, uintptr(unsafe.Pointer(&nullRTV)), 0)
}

func (e *mfEngine) transferWithVSR(f *sharedFrame, inW, inH, outW, outH int, mode SuperResMode, strength SuperResStrength, acquireTimeout uintptr) bool {
	if e.vdev == nil {
		return false
	}
	e.vdev.ctxMu.Lock()
	defer e.vdev.ctxMu.Unlock()

	v := e.ensureVSR(inW, inH, outW, outH, mode, strength)
	if v == nil {
		return false
	}
	targetW, targetH := inW, inH
	if v.upscaled || (outW > inW || outH > inH) {
		targetW, targetH = outW, outH
	}
	if f.tex == 0 || f.w != targetW || f.h != targetH {
		e.freeFrame(f)
		if !e.newShared(f, targetW, targetH) {
			return false
		}
	}

	// Acquire the shared ring slot's keyed mutex BEFORE running TransferVideoFrame
	// or 2x VideoProcessorBlt! If the compositor is still presenting this slot,
	// we fail fast without wasting a full 4K GPU decode + VSR pass.
	if hr := call(f.mutex, keyedAcquireSync, 0, acquireTimeout); failed(hr) || hr == 0x102 {
		return false
	}
	defer call(f.mutex, keyedReleaseSync, 0)

	// 1. Decode native frame into private input texture via Media Foundation
	// (or WIC software MFT upload when swDecode is active for non-8-aligned streams).
	if !e.transferToD3DTexture(v.srcTex, inW, inH, v.srcTexW, v.srcTexH) {
		return false
	}

	useCAS := v.cas != nil && !v.cas.failed && ((v.upscaled && v.upSRV != 0) || (!v.upscaled && v.srcSRV != 0))

	if v.upscaled && useCAS {
		// 2a. Hardware 2x upscale (RTX VSR / Intel VSR / D3D11 Optimal Quality) into intermediate GPU texture.
		stream := vpStream{Enable: 1, pInputSurface: v.srcIV}
		if failed(call(v.vctx, vctxVideoProcessorBlt, v.proc, v.upOV, 0, 1, uintptr(unsafe.Pointer(&stream)))) {
			v.failed = true
			return false
		}
		// 2b. Ensure RTV on shared ring output texture and run FidelityFX CAS GPU pixel shader.
		if f.rtv == 0 {
			if failed(call(e.vdev.dev, devCreateRenderTargetView, f.tex, 0, uintptr(unsafe.Pointer(&f.rtv)))) {
				v.failed = true
				return false
			}
		}
		v.runCASPass(e.vdev.ctx, v.upSRV, v.srcSRV, f.rtv, inW, inH, v.upTexW, v.upTexH, v.srcTexW, v.srcTexH, targetW, targetH, strength, GetSuperResSplitCompare())
		return true
	}

	if !v.upscaled && useCAS {
		// Pure 3D shader path: either 1x native 2K/4K CAS OR 2x shader upscale
		// for non-8-aligned cropped ultrawide inputs (zero VideoProcessorBlt).
		if f.rtv == 0 {
			if failed(call(e.vdev.dev, devCreateRenderTargetView, f.tex, 0, uintptr(unsafe.Pointer(&f.rtv)))) {
				v.failed = true
				return false
			}
		}
		v.runCASPass(e.vdev.ctx, v.srcSRV, v.srcSRV, f.rtv, inW, inH, v.srcTexW, v.srcTexH, v.srcTexW, v.srcTexH, targetW, targetH, strength, GetSuperResSplitCompare())
		return true
	}

	// Fallback path (no CAS shader): Hardware D3D11 VideoProcessorBlt directly into shared output texture.
	if f.ov == 0 {
		ovDesc := vpOutputViewDesc{ViewDimension: vpViewDimTexture2D}
		if failed(call(v.vdev, vdevCreateVideoProcessorOutputView, f.tex, v.enum, uintptr(unsafe.Pointer(&ovDesc)), uintptr(unsafe.Pointer(&f.ov)))) {
			v.failed = true
			return false
		}
	}
	stream := vpStream{Enable: 1, pInputSurface: v.srcIV}
	hr := call(v.vctx, vctxVideoProcessorBlt, v.proc, f.ov, 0, 1, uintptr(unsafe.Pointer(&stream)))
	if failed(hr) {
		v.failed = true
		return false
	}
	return true
}
