//go:build windows

package video

import (
	"fmt"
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
	UVOffsetX    float32
	UVOffsetY    float32
	RawUVOffsetX float32
	RawUVOffsetY float32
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

// Anime4K-Style Edge-Directed Gradient Thinning & Reconstruction Pixel Shader:
// 0. True Raw-vs-Enhanced live split-screen compare (left = untouched native frame t1, right = VSR + shader)
// 1. Directional Sobel structure mask + gentle 9-tap bilateral de-noise on flat/grainy backgrounds
// 2. Osher-Rudin / Anime4K gradient-normal edge tightening (warps blurry 3-4px soft ramps & lines into
//    razor-sharp 1-1.5px edges with zero overshoot halos and zero flat-background grain amplification)
// 3. Edge-gated source-pitch FidelityFX CAS + noise-cored multi-scale texture detail recovery
// 4. Subtle adaptive perceptual vibrance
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
	float2 uvOffset;
	float2 rawUVOffset;
};

struct PSIn {
	float4 pos : SV_Position;
	float2 uv  : TEXCOORD0;
};

float luma(float3 c) {
	return dot(c, float3(0.2126, 0.7152, 0.0722));
}

float3 sampleClamped(float2 p, float2 uvMin, float2 uvMax) {
	return srcTex.SampleLevel(linSamp, clamp(p, uvMin, uvMax), 0).rgb;
}

float4 main(PSIn i) : SV_Target {
	float s1 = max(1.0, scaleStep);

	// True live split-screen before/after preview:
	// Left half samples rawTex (untouched native decoded frame before RTX VSR & shader).
	// Right half runs the full hardware VSR + Anime4K edge-thinning + CAS reconstruction pipeline.
	if (splitCompare > 0.5) {
		if (abs(i.uv.x - 0.5) < texelSize.x * 1.2) {
			return float4(0.32, 0.90, 1.0, 1.0);
		}
		if (i.uv.x < 0.5) {
			float2 rawMin = rawUVOffset;
			float2 rawMax = max(rawUVOffset + rawUVScale - texelSize * (s1 * 0.5), rawMin);
			float2 rawUV = clamp(rawUVOffset + i.uv * rawUVScale, rawMin, rawMax);
			return float4(rawTex.SampleLevel(linSamp, rawUV, 0).rgb, 1.0);
		}
	}

	float2 uvMin = uvOffset;
	float2 uvMax = max(uvOffset + uvScale - texelSize * 0.5, uvMin);
	float2 uv = clamp(uvOffset + i.uv * uvScale, uvMin, uvMax);
	float3 e = sampleClamped(uv, uvMin, uvMax);

	float2 dx1 = float2(texelSize.x * s1, 0.0);
	float2 dy1 = float2(0.0, texelSize.y * s1);

	// Sample 3x3 source-pitch neighborhood.
	float3 b = sampleClamped(uv - dy1, uvMin, uvMax);
	float3 d = sampleClamped(uv - dx1, uvMin, uvMax);
	float3 f = sampleClamped(uv + dx1, uvMin, uvMax);
	float3 h = sampleClamped(uv + dy1, uvMin, uvMax);

	float3 a = sampleClamped(uv - dx1 - dy1, uvMin, uvMax);
	float3 c = sampleClamped(uv + dx1 - dy1, uvMin, uvMax);
	float3 g = sampleClamped(uv - dx1 + dy1, uvMin, uvMax);
	float3 k = sampleClamped(uv + dx1 + dy1, uvMin, uvMax);

	// Stage 1: Coherent Sobel structure gradient & edge-preserving bilateral flat clean-up.
	// Uncorrelated film grain / H.264 mosquito noise cancels out in Sobel while coherent
	// edges (text, anime outlines, hair, eyes, clothes) sum constructively.
	float lA = luma(a), lB = luma(b), lC = luma(c);
	float lD = luma(d), lE = luma(e), lF = luma(f);
	float lG = luma(g), lH = luma(h), lK = luma(k);

	float gx = (lC + 2.0 * lF + lK) - (lA + 2.0 * lD + lG);
	float gy = (lG + 2.0 * lH + lK) - (lA + 2.0 * lB + lC);
	float gradLen = sqrt(gx * gx + gy * gy);
	float gradMag = gradLen * 0.25;

	float lMin = min(min(min(lD, lE), min(lF, lB)), min(min(lA, lC), min(lG, min(lH, lK))));
	float lMax = max(max(max(lD, lE), max(lF, lB)), max(max(lA, lC), max(lG, max(lH, lK))));
	float lumaRange = lMax - lMin;

	// Calibrated structure masks: silent on flat/grainy parchment & sky, responsive on soft real details.
	float edgeMask = smoothstep(0.022, 0.072, gradMag);
	float detailMask = smoothstep(0.028, 0.088, max(gradMag * 1.15, lumaRange * 0.55));

	// Gentle 9-tap bilateral clean-up strictly in flat/noisy regions (zero edge blur).
	const float invSigma2 = 1.0 / (2.0 * 0.042 * 0.042);
	float wA = exp(-(lA - lE) * (lA - lE) * invSigma2) * 0.5;
	float wB = exp(-(lB - lE) * (lB - lE) * invSigma2);
	float wC = exp(-(lC - lE) * (lC - lE) * invSigma2) * 0.5;
	float wD = exp(-(lD - lE) * (lD - lE) * invSigma2);
	float wF = exp(-(lF - lE) * (lF - lE) * invSigma2);
	float wG = exp(-(lG - lE) * (lG - lE) * invSigma2) * 0.5;
	float wH = exp(-(lH - lE) * (lH - lE) * invSigma2);
	float wK = exp(-(lK - lE) * (lK - lE) * invSigma2) * 0.5;
	float wSum = 1.5 + wA + wB + wC + wD + wF + wG + wH + wK;
	float3 bilatRGB = (e * 1.5 + a * wA + b * wB + c * wC + d * wD + f * wF + g * wG + h * wH + k * wK) / wSum;
	float3 cleanBase = lerp(e, bilatRGB, (1.0 - edgeMask) * 0.55);

	// Stage 2: Anime4K-style Gradient-Directed Edge Tightening (Osher-Rudin directional shock warp).
	// Samples along the unit edge normal n = (gx, gy)/|g| at near & wide scales to compute
	// the 2nd directional derivative d2. Dark-side ramp pixels (d2 > 0) warp toward -n (dark plateau),
	// bright-side ramp pixels (d2 < 0) warp toward +n (bright plateau), physically tightening blurry
	// 3-4px strokes and edges into crisp 1-1.5px lines with ZERO overshoot halos and ZERO grain boost.
	float2 nDir = (gradLen > 1e-4) ? (float2(gx, gy) / gradLen) : float2(0.0, 0.0);
	float2 nStep1 = nDir * texelSize;
	float2 nStep2 = nDir * texelSize * max(1.5, s1);

	float lP1 = luma(sampleClamped(uv + nStep1, uvMin, uvMax));
	float lM1 = luma(sampleClamped(uv - nStep1, uvMin, uvMax));
	float lP2 = luma(sampleClamped(uv + nStep2, uvMin, uvMax));
	float lM2 = luma(sampleClamped(uv - nStep2, uvMin, uvMax));

	float d2Near = lP1 + lM1 - 2.0 * lE;
	float d2Wide = lP2 + lM2 - 2.0 * lE;
	float d2 = d2Near * 0.80 + d2Wide * 0.20;

	// Only warp coherent edges (slope along normal aligns with Sobel gradient).
	float normSlope = max(0.0, (lP1 - lM1) * 0.5 + (lP2 - lM2) * 0.3);
	float monoGate = smoothstep(0.014, 0.048, normSlope);
	float shock = clamp(-d2 / max(gradMag * 0.55, 0.020), -1.0, 1.0);
	float warpMask = edgeMask * monoGate;
	float2 warpUV = uv + nDir * texelSize * (s1 * edgeWarp * 0.72 * shock * warpMask);
	float3 warpedRGB = sampleClamped(warpUV, uvMin, uvMax);
	float3 baseRGB = lerp(cleanBase, warpedRGB, warpMask);

	// Stage 3: Edge-gated source-pitch FidelityFX CAS + noise-cored multi-scale texture recovery.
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

	float peak = -rcp(lerp(8.0, 5.2, saturate(sharpness)));
	float3 wRGB = rcp(ampRGB) * peak;
	float3 rcpWeight = rcp(1.0 + 4.0 * wRGB);
	float3 casRaw = saturate((b * wRGB + d * wRGB + f * wRGB + h * wRGB + baseRGB) * rcpWeight);
	float3 casRGB = lerp(baseRGB, casRaw, edgeMask * 0.85);

	// Multi-scale 8-tap texture recovery with soft noise coring (dead-zone suppresses micro-grain).
	float s2 = s1 * 1.9;
	float2 dx2 = float2(texelSize.x * s2, 0.0);
	float2 dy2 = float2(0.0, texelSize.y * s2);

	float3 mN  = sampleClamped(uv - dy2, uvMin, uvMax);
	float3 mS  = sampleClamped(uv + dy2, uvMin, uvMax);
	float3 mW  = sampleClamped(uv - dx2, uvMin, uvMax);
	float3 mE  = sampleClamped(uv + dx2, uvMin, uvMax);
	float3 mNW = sampleClamped(uv - dx2 - dy2, uvMin, uvMax);
	float3 mNE = sampleClamped(uv + dx2 - dy2, uvMin, uvMax);
	float3 mSW = sampleClamped(uv - dx2 + dy2, uvMin, uvMax);
	float3 mSE = sampleClamped(uv + dx2 + dy2, uvMin, uvMax);

	float3 blurRing = (baseRGB * 4.0 + (mN + mS + mW + mE) * 2.0 + (mNW + mNE + mSW + mSE)) * (1.0 / 16.0);
	float hiLuma = luma(casRGB) - luma(blurRing);

	float coredHi = sign(hiLuma) * max(0.0, abs(hiLuma) - 0.014);
	float detailDelta = coredHi / (1.0 + abs(coredHi) * 4.8);
	float shadowGate = smoothstep(0.025, 0.10, lE);
	float3 outRGB = casRGB + detailDelta * (detailGain * detailMask * shadowGate);

	// Tight anti-ringing clamp around local neighborhood keeps tightened lines crisp & halo-free.
	float3 softLo = localMin - 0.035;
	float3 softHi = localMax + 0.035;
	outRGB = saturate(clamp(outRGB, softLo, softHi));

	// Stage 4: Subtle adaptive perceptual vibrance (gentle restoration without clipping skin tones).
	float midMask = smoothstep(0.06, 0.20, lE) * (1.0 - smoothstep(0.80, 0.96, lE));
	float chMax = max(outRGB.r, max(outRGB.g, outRGB.b));
	float chMin = min(outRGB.r, min(outRGB.g, outRGB.b));
	float sat = chMax - chMin;
	float vibWeight = vibrance * (1.0 - sat) * midMask;
	float lumOut = luma(outRGB);
	outRGB = saturate(lerp(float3(lumOut, lumOut, lumOut), outRGB, 1.0 + vibWeight));

	return float4(outRGB, 1.0);
}
`

var (
	d3dCompilerOnce sync.Once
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
// GPU FidelityFX CAS pass.
type casShaderPipeline struct {
	vs, ps  uintptr
	sampler uintptr
	raster  uintptr
	cbuf    uintptr
	failed  bool
}

func (p *casShaderPipeline) close() {
	if p == nil {
		return
	}
	free(&p.cbuf)
	free(&p.raster)
	free(&p.sampler)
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
	probeEnum          uintptr
	probeProc          uintptr
	probeIV            uintptr
	probeTex           uintptr
	probeOV            uintptr
	probeStage         uintptr
	probeFailed        bool
	bb                 blackBarTracker
	lastCrop           [4]int32
	lastBBTrimmed      bool
	lastBBDesc         string
	cas                *casShaderPipeline
	inW, inH           int
	srcTexW, srcTexH   int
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
	if v.cas != nil {
		v.cas.close()
		v.cas = nil
	}
	free(&v.vctx)
	free(&v.vdev)
}

func (v *d3d11VSR) resetPipeline() {
	free(&v.probeStage)
	free(&v.probeOV)
	free(&v.probeTex)
	free(&v.probeIV)
	free(&v.probeProc)
	free(&v.probeEnum)
	v.probeFailed = false
	v.bb.reset()
	v.lastCrop = [4]int32{}
	v.lastBBTrimmed = false
	v.lastBBDesc = ""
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

// ensureProbe lazily allocates an isolated 96x54 D3D11 VideoProcessor & staging
// texture for sub-0.05ms GPU baked-in black-bar detection without ever touching
// the main RTX/Intel VSR processor state.
func (v *d3d11VSR) ensureProbe(dev uintptr) bool {
	if v.probeStage != 0 {
		return true
	}
	if v.probeFailed || v.vdev == 0 || v.vctx == 0 || v.srcTex == 0 || v.inW <= 0 || v.inH <= 0 {
		return false
	}
	const (
		formatB8G8R8A8Unorm = 87
		usageDefault        = 0
		usageStaging        = 3
		bindRenderTarget    = 0x20
		cpuAccessRead       = 0x20000
	)
	cdesc := vpContentDesc{
		InputFrameFormat: 0,
		InputWidth:       uint32(v.srcTexW),
		InputHeight:      uint32(v.srcTexH),
		OutputWidth:      blackBarProbeW,
		OutputHeight:     blackBarProbeH,
		Usage:            0, // D3D11_VIDEO_USAGE_PLAYBACK_NORMAL
	}
	if failed(call(v.vdev, vdevCreateVideoProcessorEnumerator, uintptr(unsafe.Pointer(&cdesc)), uintptr(unsafe.Pointer(&v.probeEnum)))) ||
		failed(call(v.vdev, vdevCreateVideoProcessor, v.probeEnum, 0, uintptr(unsafe.Pointer(&v.probeProc)))) {
		v.probeFailed = true
		free(&v.probeProc)
		free(&v.probeEnum)
		return false
	}
	ivDesc := vpInputViewDesc{ViewDimension: vpViewDimTexture2D}
	if failed(call(v.vdev, vdevCreateVideoProcessorInputView, v.srcTex, v.probeEnum, uintptr(unsafe.Pointer(&ivDesc)), uintptr(unsafe.Pointer(&v.probeIV)))) {
		v.probeFailed = true
		free(&v.probeProc)
		free(&v.probeEnum)
		return false
	}
	tdesc := texture2DDesc{
		Width: blackBarProbeW, Height: blackBarProbeH, MipLevels: 1, ArraySize: 1,
		Format: formatB8G8R8A8Unorm, SampleCount: 1,
		Usage: usageDefault, BindFlags: bindRenderTarget,
	}
	if failed(call(dev, devCreateTexture2D, uintptr(unsafe.Pointer(&tdesc)), 0, uintptr(unsafe.Pointer(&v.probeTex)))) {
		v.probeFailed = true
		return false
	}
	ovDesc := vpOutputViewDesc{ViewDimension: vpViewDimTexture2D}
	if failed(call(v.vdev, vdevCreateVideoProcessorOutputView, v.probeTex, v.probeEnum, uintptr(unsafe.Pointer(&ovDesc)), uintptr(unsafe.Pointer(&v.probeOV)))) {
		v.probeFailed = true
		return false
	}
	sdesc := texture2DDesc{
		Width: blackBarProbeW, Height: blackBarProbeH, MipLevels: 1, ArraySize: 1,
		Format: formatB8G8R8A8Unorm, SampleCount: 1,
		Usage: usageStaging, CPUAccessFlags: cpuAccessRead,
	}
	if failed(call(dev, devCreateTexture2D, uintptr(unsafe.Pointer(&sdesc)), 0, uintptr(unsafe.Pointer(&v.probeStage)))) {
		v.probeFailed = true
		return false
	}
	srcRect := [4]int32{0, 0, int32(v.inW), int32(v.inH)}
	dstRect := [4]int32{0, 0, blackBarProbeW, blackBarProbeH}
	call(v.vctx, vctxSetStreamFrameFormat, v.probeProc, 0, 0)
	call(v.vctx, vctxSetStreamAutoProcessingMode, v.probeProc, 0, 0)
	call(v.vctx, vctxSetStreamSourceRect, v.probeProc, 0, 1, uintptr(unsafe.Pointer(&srcRect)))
	call(v.vctx, vctxSetStreamDestRect, v.probeProc, 0, 1, uintptr(unsafe.Pointer(&dstRect)))
	call(v.vctx, vctxSetOutputTargetRect, v.probeProc, 1, uintptr(unsafe.Pointer(&dstRect)))
	return true
}

// probeBlackBars periodically samples a 96x54 GPU thumbnail of v.srcTex to
// detect baked-in letterbox/pillarbox black bars with subtitle protection.
func (v *d3d11VSR) probeBlackBars(dev, ctx uintptr) (x0, y0, x1, y1 int, trimmed bool, desc string) {
	if !GetAutoBlackBarTrim() || v.inW <= v.inH || v.inW < 480 || v.inH < 270 {
		if !v.bb.cur.empty() {
			v.bb.reset()
		}
		return 0, 0, v.inW, v.inH, false, ""
	}
	if v.bb.shouldProbe() && v.ensureProbe(dev) {
		stream := vpStream{Enable: 1, pInputSurface: v.probeIV}
		if !failed(call(v.vctx, vctxVideoProcessorBlt, v.probeProc, v.probeOV, 0, 1, uintptr(unsafe.Pointer(&stream)))) {
			call(ctx, ctxCopyResource, v.probeStage, v.probeTex)
			var mapped struct {
				data       uintptr
				rowPitch   uint32
				depthPitch uint32
			}
			const mapRead = 1
			if !failed(call(ctx, ctxMap, v.probeStage, 0, mapRead, 0, uintptr(unsafe.Pointer(&mapped)))) {
				stride := int(mapped.rowPitch)
				if mapped.data != 0 && stride >= blackBarProbeW*4 {
					buf := unsafe.Slice((*byte)(cptr(mapped.data)), stride*blackBarProbeH)
					cand, valid := detectBlackBarsProbe(buf, stride, blackBarProbeW, blackBarProbeH)
					v.bb.update(cand, valid)
				}
				call(ctx, ctxUnmap, v.probeStage, 0)
			}
		}
	}
	return v.bb.sourceRect(v.inW, v.inH)
}

func (e *mfEngine) ensureVSR(inW, inH, outW, outH int, mode SuperResMode, strength SuperResStrength) *d3d11VSR {
	if e.vdev == nil || (e.vsr != nil && e.vsr.failed) {
		return nil
	}
	dev := e.vdev.dev
	ctx := e.vdev.ctx
	if e.vsr == nil {
		v := &d3d11VSR{}
		_ = call(dev, comQueryInterface, uintptr(unsafe.Pointer(&iidID3D11VideoDevice)), uintptr(unsafe.Pointer(&v.vdev)))
		_ = call(ctx, comQueryInterface, uintptr(unsafe.Pointer(&iidID3D11VideoContext)), uintptr(unsafe.Pointer(&v.vctx)))
		v.cas = newCASShaderPipeline(dev)
		if (v.vdev == 0 || v.vctx == 0) && (v.cas == nil || v.cas.failed) {
			v.close()
			v.failed = true
			e.vsr = v
			return nil
		}
		e.vsr = v
	}
	v := e.vsr
	wantUpscale := outW > inW || outH > inH
	if v.srcTex != 0 && v.inW == inW && v.inH == inH && v.outW == outW && v.outH == outH && v.mode == mode && v.strength == strength {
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
	// Pad Media Foundation TransferVideoFrame target to 16-pixel macroblock
	// boundaries so DXVA HEVC / H.264 hardware decoders never hit row-pitch
	// shearing on non-16-aligned mobile screen recordings (e.g. 2340x1080, 2412x1080).
	srcTexW := (inW + 15) &^ 15
	srcTexH := (inH + 15) &^ 15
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

	vendor := ""
	wantVP := v.vdev != 0 && v.vctx != 0 && (wantUpscale || (mode == SuperResOff && GetAutoBlackBarTrim() && inW > inH))
	if wantVP {
		cdesc := vpContentDesc{
			InputFrameFormat: 0,
			InputWidth:       uint32(srcTexW),
			InputHeight:      uint32(srcTexH),
			OutputWidth:      uint32(outW),
			OutputHeight:     uint32(outH),
			Usage:            vpUsageOptimalQuality,
		}
		if !failed(call(v.vdev, vdevCreateVideoProcessorEnumerator, uintptr(unsafe.Pointer(&cdesc)), uintptr(unsafe.Pointer(&v.enum)))) &&
			!failed(call(v.vdev, vdevCreateVideoProcessor, v.enum, 0, uintptr(unsafe.Pointer(&v.proc)))) {
			ivDesc := vpInputViewDesc{ViewDimension: vpViewDimTexture2D}
			if !failed(call(v.vdev, vdevCreateVideoProcessorInputView, v.srcTex, v.enum, uintptr(unsafe.Pointer(&ivDesc)), uintptr(unsafe.Pointer(&v.srcIV)))) {
				call(v.vctx, vctxSetStreamFrameFormat, v.proc, 0, 0)
				srcRect := [4]int32{0, 0, int32(inW), int32(inH)}
				dstRect := [4]int32{0, 0, int32(outW), int32(outH)}
				call(v.vctx, vctxSetStreamSourceRect, v.proc, 0, 1, uintptr(unsafe.Pointer(&srcRect)))
				call(v.vctx, vctxSetStreamDestRect, v.proc, 0, 1, uintptr(unsafe.Pointer(&dstRect)))
				call(v.vctx, vctxSetOutputTargetRect, v.proc, 1, uintptr(unsafe.Pointer(&dstRect)))
				v.lastCrop = srcRect

				if wantUpscale {
					// Vendor VSR tensor kernels can produce diagonal row-stride
					// corruption on non-8-aligned cropped ultrawide inputs (e.g. 2340x1080,
					// 2412x1080, 2532x1170). On those inputs, use standard D3D11 Optimal
					// Quality + our 4-stage GPU shader cleanly instead.
					vendorVSRSafe := inW%8 == 0 && inH%8 == 0
					tryNVIDIA := func() bool {
						if !vendorVSRSafe {
							return false
						}
						param := nvidiaVSRParam{Version: 1, Method: 2, Enable: 1}
						hr := call(v.vctx, vctxSetStreamExtension, v.proc, 0, uintptr(unsafe.Pointer(&guidNVIDIAVSR)), unsafe.Sizeof(param), uintptr(unsafe.Pointer(&param)))
						if !failed(hr) {
							vendor = "RTX超分"
							return true
						}
						return false
					}
					tryIntel := func() bool {
						if !vendorVSRSafe {
							return false
						}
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
							frac := float64(0.28)
							switch strength {
							case SuperResLight:
								frac = 0.14
							case SuperResStrong:
								frac = 0.42
							}
							level := fr.Default + int32(float64(fr.Maximum-fr.Default)*frac)
							call(v.vctx, vctxSetStreamFilter, v.proc, 0, vpFilterEdgeEnhancement, 1, uintptr(level))
						}
					}

					// If GPU CAS pixel shader is ready, allocate intermediate upscaled texture.
					if v.cas != nil && !v.cas.failed {
						udesc := texture2DDesc{
							Width: uint32(outW), Height: uint32(outH), MipLevels: 1, ArraySize: 1,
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
					// SuperResOff + AutoBlackBarTrim 1:1 passthrough VP.
					call(v.vctx, vctxSetStreamAutoProcessingMode, v.proc, 0, 0)
				}
			} else {
				free(&v.proc)
				free(&v.enum)
			}
		} else {
			free(&v.proc)
			free(&v.enum)
		}
	}

	casOK := mode != SuperResOff && v.cas != nil && !v.cas.failed && ((v.upscaled && v.upSRV != 0) || (!v.upscaled && v.srcSRV != 0))
	if !v.upscaled && !casOK && v.proc == 0 {
		v.resetPipeline()
		return nil
	}

	v.inW, v.inH, v.srcTexW, v.srcTexH, v.outW, v.outH = inW, inH, srcTexW, srcTexH, outW, outH
	v.mode, v.strength = mode, strength
	v.vendorName = vendor

	if mode == SuperResOff {
		setActiveSuperResStats(SuperResStats{
			Active:   false,
			Mode:     SuperResOff,
			Strength: strength,
			InW:      inW,
			InH:      inH,
			OutW:     outW,
			OutH:     outH,
			Backend:  "未启用",
		})
		return v
	}

	var badge, backend string
	inTag := formatResTag(inW, inH)
	outTag := formatResTag(outW, outH)
	if v.upscaled {
		if inTag != outTag {
			badge = fmt.Sprintf("%s %s→%s", vendor, inTag, outTag)
		} else {
			badge = fmt.Sprintf("%s %s", vendor, outTag)
		}
		if casOK {
			backend = fmt.Sprintf("%s + 边缘收细·CAS [%s] (%dx%d → %dx%d)", vendor, strengthLabel(strength), inW, inH, outW, outH)
		} else {
			backend = fmt.Sprintf("%s 硬件升频 (%dx%d → %dx%d)", vendor, inW, inH, outW, outH)
		}
	} else {
		badge = fmt.Sprintf("边缘超分 %s", outTag)
		backend = fmt.Sprintf("边缘收细 + FidelityFX CAS [%s] (原片 %dx%d)", strengthLabel(strength), inW, inH)
	}
	setActiveSuperResStats(SuperResStats{
		Active:    true,
		Mode:      mode,
		Strength:  strength,
		InW:       inW,
		InH:       inH,
		OutW:      outW,
		OutH:      outH,
		CASActive: casOK,
		Badge:     badge,
		Backend:   backend,
	})
	return v
}

func (v *d3d11VSR) runCASPass(ctx, srv, rawSRV, rtv uintptr, inW, inH, srvW, srvH, rawTexW, rawTexH, outW, outH int, strength SuperResStrength, splitCompare bool) {
	v.runCASPassRect(ctx, srv, rawSRV, rtv, 0, 0, inW, inH, srvW, srvH, rawTexW, rawTexH, outW, outH, false, strength, splitCompare)
}

func (v *d3d11VSR) runCASPassRect(ctx, srv, rawSRV, rtv uintptr, cropX, cropY, cropW, cropH, srvW, srvH, rawTexW, rawTexH, outW, outH int, cropOnMain bool, strength SuperResStrength, splitCompare bool) {
	sharp, detailGain, edgeWarp, vibrance := strengthCASParams(strength)
	scaleStep := float32(1.0)
	if cropW > 0 && outW > cropW {
		scaleStep = float32(outW) / float32(cropW)
		if scaleStep > 2.5 {
			scaleStep = 2.5
		}
	}
	splitVal := float32(0.0)
	if splitCompare {
		splitVal = 1.0
	}
	uvOffsetX, uvOffsetY := float32(0.0), float32(0.0)
	uvScaleX, uvScaleY := float32(1.0), float32(1.0)
	if cropOnMain && srvW > 0 && srvH > 0 {
		uvOffsetX = float32(cropX) / float32(srvW)
		uvOffsetY = float32(cropY) / float32(srvH)
		uvScaleX = float32(cropW) / float32(srvW)
		uvScaleY = float32(cropH) / float32(srvH)
	} else {
		if srvW > 0 && outW < srvW {
			uvScaleX = float32(outW) / float32(srvW)
		}
		if srvH > 0 && outH < srvH {
			uvScaleY = float32(outH) / float32(srvH)
		}
	}
	if rawSRV == 0 {
		rawSRV = srv
		rawTexW, rawTexH = srvW, srvH
	}
	rawUVOffsetX, rawUVOffsetY := float32(0.0), float32(0.0)
	rawUVScaleX, rawUVScaleY := float32(1.0), float32(1.0)
	if rawTexW > 0 && cropW > 0 {
		rawUVOffsetX = float32(cropX) / float32(rawTexW)
		rawUVScaleX = float32(cropW) / float32(rawTexW)
	}
	if rawTexH > 0 && cropH > 0 {
		rawUVOffsetY = float32(cropY) / float32(rawTexH)
		rawUVScaleY = float32(cropH) / float32(rawTexH)
	}
	texW, texH := srvW, srvH
	if texW <= 0 {
		texW = outW
	}
	if texH <= 0 {
		texH = outH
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
		UVOffsetX:    uvOffsetX,
		UVOffsetY:    uvOffsetY,
		RawUVOffsetX: rawUVOffsetX,
		RawUVOffsetY: rawUVOffsetY,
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
	call(ctx, ctxVSSetShader, v.cas.vs, 0, 0)
	call(ctx, ctxPSSetShader, v.cas.ps, 0, 0)
	call(ctx, ctxPSSetConstantBuffers, 0, 1, uintptr(unsafe.Pointer(&v.cas.cbuf)))
	call(ctx, ctxPSSetSamplers, 0, 1, uintptr(unsafe.Pointer(&v.cas.sampler)))
	call(ctx, ctxPSSetShaderResources, 0, 2, uintptr(unsafe.Pointer(&srvs[0])))
	call(ctx, ctxDraw, 3, 0)

	// Reset all immediate-context pipeline stages so Media Foundation's shared
	// DXVA decoder & TransferVideoFrame never inherit dirty shaders/viewports.
	call(ctx, ctxClearState)
}

func (e *mfEngine) transferWithVSR(f *sharedFrame, inW, inH, outW, outH int, mode SuperResMode, strength SuperResStrength) bool {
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
	if v.upscaled {
		targetW, targetH = outW, outH
	}
	if f.tex == 0 || f.w != targetW || f.h != targetH {
		e.freeFrame(f)
		if !e.newShared(f, targetW, targetH) {
			return false
		}
	}

	// 1. Decode native frame into private input texture via Media Foundation.
	srcRect := [4]int32{0, 0, int32(inW), int32(inH)}
	border := uint32(0xff000000)
	if failed(call(e.engine, engineTransferVideoFrame, v.srcTex, 0, uintptr(unsafe.Pointer(&srcRect)), uintptr(unsafe.Pointer(&border)))) {
		return false
	}

	// 1b. Real-time GPU baked-in black-bar detection (subtitle-safe, 8px aligned).
	cropX, cropY, cropX1, cropY1, bbTrimmed, bbDesc := v.probeBlackBars(e.vdev.dev, e.vdev.ctx)
	cropW, cropH := cropX1-cropX, cropY1-cropY
	cropRect := [4]int32{int32(cropX), int32(cropY), int32(cropX1), int32(cropY1)}
	if v.proc != 0 && cropRect != v.lastCrop {
		call(v.vctx, vctxSetStreamSourceRect, v.proc, 0, 1, uintptr(unsafe.Pointer(&cropRect)))
		v.lastCrop = cropRect
	}
	if bbTrimmed != v.lastBBTrimmed || bbDesc != v.lastBBDesc {
		v.lastBBTrimmed = bbTrimmed
		v.lastBBDesc = bbDesc
		st := ActiveSuperResStats()
		st.BlackBarTrimmed = bbTrimmed
		st.BlackBarDesc = bbDesc
		setActiveSuperResStats(st)
	}

	useCAS := mode != SuperResOff && v.cas != nil && !v.cas.failed && ((v.upscaled && v.upSRV != 0) || (!v.upscaled && v.srcSRV != 0))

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
		const acquireTimeout = 100
		if hr := call(f.mutex, keyedAcquireSync, 0, acquireTimeout); failed(hr) || hr == 0x102 {
			return false
		}
		v.runCASPassRect(e.vdev.ctx, v.upSRV, v.srcSRV, f.rtv, cropX, cropY, cropW, cropH, targetW, targetH, v.srcTexW, v.srcTexH, targetW, targetH, false, strength, GetSuperResSplitCompare())
		call(f.mutex, keyedReleaseSync, 0)
		return true
	}

	if !v.upscaled && useCAS {
		// Native 2K/4K path: lightweight 1x edge-thinning + FidelityFX CAS directly on GPU (with black-bar crop UV).
		if f.rtv == 0 {
			if failed(call(e.vdev.dev, devCreateRenderTargetView, f.tex, 0, uintptr(unsafe.Pointer(&f.rtv)))) {
				v.failed = true
				return false
			}
		}
		const acquireTimeout = 100
		if hr := call(f.mutex, keyedAcquireSync, 0, acquireTimeout); failed(hr) || hr == 0x102 {
			return false
		}
		v.runCASPassRect(e.vdev.ctx, v.srcSRV, v.srcSRV, f.rtv, cropX, cropY, cropW, cropH, v.srcTexW, v.srcTexH, v.srcTexW, v.srcTexH, targetW, targetH, true, strength, GetSuperResSplitCompare())
		call(f.mutex, keyedReleaseSync, 0)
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
	const acquireTimeout = 100
	if hr := call(f.mutex, keyedAcquireSync, 0, acquireTimeout); failed(hr) || hr == 0x102 {
		return false
	}
	stream := vpStream{Enable: 1, pInputSurface: v.srcIV}
	hr := call(v.vctx, vctxVideoProcessorBlt, v.proc, f.ov, 0, 1, uintptr(unsafe.Pointer(&stream)))
	call(f.mutex, keyedReleaseSync, 0)
	if failed(hr) {
		v.failed = true
		return false
	}
	return true
}
