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

// casParams matches cbuffer CASParams in HLSL (48-byte / 16-byte aligned).
type casParams struct {
	TexelW       float32
	TexelH       float32
	Sharpness    float32
	DetailGain   float32
	ScaleStep    float32
	Clarity      float32
	Vibrance     float32
	SplitCompare float32
	UVScaleX     float32
	UVScaleY     float32
	Pad0         float32
	Pad1         float32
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

// Edge-Aware Super-Resolution & Noise-Cored Reconstruction Pixel Shader:
// 0. Directional Sobel structure mask + gentle bilateral de-noise on flat/grainy regions
// 1. Edge-gated source-pitch AMD FidelityFX CAS (de-blurs true edges without amplifying background grain)
// 2. Noise-cored 8-tap multi-scale detail reconstruction with tight anti-ringing clamp
// 3. Edge-guided local micro-contrast clarity (clean object separation, zero flat-surface grit)
// 4. Subtle adaptive perceptual vibrance (gentle color restoration without clipping skin tones)
// 5. Optional live left/right split-screen comparison (left = original, right = enhanced)
const casPixelShaderHLSL = `
Texture2D srcTex : register(t0);
SamplerState linSamp : register(s0);

cbuffer CASParams : register(b0) {
	float2 texelSize;
	float sharpness;
	float detailGain;
	float scaleStep;
	float clarity;
	float vibrance;
	float splitCompare;
	float2 uvScale;
	float2 pad0;
};

struct PSIn {
	float4 pos : SV_Position;
	float2 uv  : TEXCOORD0;
};

float luma(float3 c) {
	return dot(c, float3(0.2126, 0.7152, 0.0722));
}

float3 sampleClamped(float2 p, float2 uvMax) {
	return srcTex.SampleLevel(linSamp, clamp(p, float2(0.0, 0.0), uvMax), 0).rgb;
}

float4 main(PSIn i) : SV_Target {
	float2 uvMax = max(uvScale - texelSize * 0.5, float2(0.0, 0.0));
	float2 uv = clamp(i.uv * uvScale, float2(0.0, 0.0), uvMax);
	float3 e = sampleClamped(uv, uvMax);

	// Live split-screen before/after preview (left = untouched original, right = enhanced).
	if (splitCompare > 0.5) {
		if (abs(i.uv.x - 0.5) < texelSize.x * 1.2) {
			return float4(0.32, 0.90, 1.0, 1.0);
		}
		if (i.uv.x < 0.5) {
			return float4(e, 1.0);
		}
	}

	float s1 = max(1.0, scaleStep);
	float2 dx1 = float2(texelSize.x * s1, 0.0);
	float2 dy1 = float2(0.0, texelSize.y * s1);

	// Sample 3x3 source-pitch neighborhood.
	float3 b = sampleClamped(uv - dy1, uvMax);
	float3 d = sampleClamped(uv - dx1, uvMax);
	float3 f = sampleClamped(uv + dx1, uvMax);
	float3 h = sampleClamped(uv + dy1, uvMax);

	float3 a = sampleClamped(uv - dx1 - dy1, uvMax);
	float3 c = sampleClamped(uv + dx1 - dy1, uvMax);
	float3 g = sampleClamped(uv - dx1 + dy1, uvMax);
	float3 k = sampleClamped(uv + dx1 + dy1, uvMax);

	// Stage 0: Coherent Sobel structure mask & edge-preserving bilateral clean-up.
	// Uncorrelated film grain / H.264 mosquito noise cancels out in Sobel while
	// coherent edges (text, outlines, hair, objects) sum strongly.
	float lA = luma(a), lB = luma(b), lC = luma(c);
	float lD = luma(d), lE = luma(e), lF = luma(f);
	float lG = luma(g), lH = luma(h), lK = luma(k);

	float gx = (lC + 2.0 * lF + lK) - (lA + 2.0 * lD + lG);
	float gy = (lG + 2.0 * lH + lK) - (lA + 2.0 * lB + lC);
	float gradMag = sqrt(gx * gx + gy * gy) * 0.25;

	float lMin = min(min(min(lD, lE), min(lF, lB)), min(min(lA, lC), min(lG, min(lH, lK))));
	float lMax = max(max(max(lD, lE), max(lF, lB)), max(max(lA, lC), max(lG, max(lH, lK))));
	float lumaRange = lMax - lMin;

	// Zero sharpening on flat/grainy surfaces; full sharpening on coherent edges & details.
	float edgeMask = smoothstep(0.032, 0.095, gradMag);
	float detailMask = smoothstep(0.040, 0.115, max(gradMag * 1.15, lumaRange * 0.55));

	// Gentle 9-tap bilateral smoothing strictly inside low-contrast flat/noisy regions
	// so compressed parchment/sky/skin backgrounds look cleaner than the source.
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

	// Stage 1: Edge-gated Source-pitch FidelityFX CAS (reverses upscale softness on true edges only).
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

	float peak = -rcp(lerp(8.0, 5.0, saturate(sharpness)));
	float3 wRGB = rcp(ampRGB) * peak;
	float3 rcpWeight = rcp(1.0 + 4.0 * wRGB);
	float3 casRaw = saturate((b * wRGB + d * wRGB + f * wRGB + h * wRGB + e) * rcpWeight);
	float3 casRGB = lerp(cleanBase, casRaw, edgeMask);

	// Stage 2: Noise-cored multi-scale 8-tap texture & line detail reconstruction.
	float s2 = s1 * 2.0;
	float2 dx2 = float2(texelSize.x * s2, 0.0);
	float2 dy2 = float2(0.0, texelSize.y * s2);

	float3 mN  = sampleClamped(uv - dy2, uvMax);
	float3 mS  = sampleClamped(uv + dy2, uvMax);
	float3 mW  = sampleClamped(uv - dx2, uvMax);
	float3 mE  = sampleClamped(uv + dx2, uvMax);
	float3 mNW = sampleClamped(uv - dx2 - dy2, uvMax);
	float3 mNE = sampleClamped(uv + dx2 - dy2, uvMax);
	float3 mSW = sampleClamped(uv - dx2 + dy2, uvMax);
	float3 mSE = sampleClamped(uv + dx2 + dy2, uvMax);

	float3 blurRing = (e * 4.0 + (mN + mS + mW + mE) * 2.0 + (mNW + mNE + mSW + mSE)) * (1.0 / 16.0);
	float hiLuma = luma(casRGB) - luma(blurRing);

	// Soft coring dead-zone removes residual micro-grain; soft knee prevents harsh halos.
	float coredHi = sign(hiLuma) * max(0.0, abs(hiLuma) - 0.015);
	float detailDelta = coredHi / (1.0 + abs(coredHi) * 5.0);
	float shadowGate = smoothstep(0.03, 0.12, lE);
	float3 outRGB = casRGB + detailDelta * (detailGain * detailMask * shadowGate);

	// Tight anti-ringing clamp around local neighborhood keeps lines clean & halo-free.
	float3 softLo = localMin - 0.045;
	float3 softHi = localMax + 0.045;
	outRGB = saturate(clamp(outRGB, softLo, softHi));

	// Stage 3: Edge-guided local micro-contrast clarity (lifts object separation without boosting grain).
	float s3 = s1 * 4.2;
	float2 d3 = float2(texelSize.x * s3, texelSize.y * s3);
	float3 w1 = sampleClamped(uv + float2( d3.x,  d3.y), uvMax);
	float3 w2 = sampleClamped(uv + float2(-d3.x,  d3.y), uvMax);
	float3 w3 = sampleClamped(uv + float2( d3.x, -d3.y), uvMax);
	float3 w4 = sampleClamped(uv + float2(-d3.x, -d3.y), uvMax);
	float wideLuma = luma((w1 + w2 + w3 + w4) * 0.25);

	float midMask = smoothstep(0.06, 0.20, lE) * (1.0 - smoothstep(0.80, 0.96, lE));
	float localDiff = clamp(luma(outRGB) - wideLuma, -0.14, 0.14);
	float clarityGate = smoothstep(0.022, 0.075, abs(localDiff)) * detailMask * midMask;
	outRGB = saturate(outRGB + localDiff * (clarity * clarityGate));

	// Stage 4: Subtle adaptive perceptual vibrance (gentle restoration without clipping).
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
	// Constant buffer for casParams (48 bytes, D3D11_BIND_CONSTANT_BUFFER = 4).
	bdesc := d3dBufferDesc{ByteWidth: 48, Usage: 0, BindFlags: 4}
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
	vdev, vctx        uintptr
	enum, proc        uintptr
	srcTex, srcIV     uintptr
	srcSRV            uintptr
	upTex, upOV, upSRV uintptr
	cas               *casShaderPipeline
	inW, inH          int
	srcTexW, srcTexH  int
	outW, outH        int
	mode              SuperResMode
	strength          SuperResStrength
	upscaled          bool
	vendorName        string
	failed            bool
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
	if wantUpscale && v.vdev != 0 && v.vctx != 0 {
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

	v.inW, v.inH, v.srcTexW, v.srcTexH, v.outW, v.outH = inW, inH, srcTexW, srcTexH, outW, outH
	v.mode, v.strength = mode, strength
	v.vendorName = vendor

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
			backend = fmt.Sprintf("%s + FidelityFX CAS [%s] (%dx%d → %dx%d)", vendor, strengthLabel(strength), inW, inH, outW, outH)
		} else {
			backend = fmt.Sprintf("%s 硬件升频 (%dx%d → %dx%d)", vendor, inW, inH, outW, outH)
		}
	} else {
		badge = fmt.Sprintf("CAS锐化 %s", outTag)
		backend = fmt.Sprintf("FidelityFX CAS 细节锐化 [%s] (原片 %dx%d)", strengthLabel(strength), inW, inH)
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

func (v *d3d11VSR) runCASPass(ctx, srv, rtv uintptr, inW, inH, srvW, srvH, outW, outH int, strength SuperResStrength, splitCompare bool) {
	sharp, detailGain, clarity, vibrance := strengthCASParams(strength)
	scaleStep := float32(1.0)
	if inW > 0 && outW > inW {
		scaleStep = float32(outW) / float32(inW)
		if scaleStep > 2.5 {
			scaleStep = 2.5
		}
	}
	splitVal := float32(0.0)
	if splitCompare {
		splitVal = 1.0
	}
	uvScaleX, uvScaleY := float32(1.0), float32(1.0)
	if srvW > 0 && outW < srvW {
		uvScaleX = float32(outW) / float32(srvW)
	}
	if srvH > 0 && outH < srvH {
		uvScaleY = float32(outH) / float32(srvH)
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
		Clarity:      clarity,
		Vibrance:     vibrance,
		SplitCompare: splitVal,
		UVScaleX:     uvScaleX,
		UVScaleY:     uvScaleY,
	}
	call(ctx, ctxUpdateSubresource, v.cas.cbuf, 0, 0, uintptr(unsafe.Pointer(&params)), 0, 0)

	vp := d3dViewport{Width: float32(outW), Height: float32(outH), MaxDepth: 1.0}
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
	call(ctx, ctxPSSetShaderResources, 0, 1, uintptr(unsafe.Pointer(&srv)))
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
		const acquireTimeout = 100
		if hr := call(f.mutex, keyedAcquireSync, 0, acquireTimeout); failed(hr) || hr == 0x102 {
			return false
		}
		v.runCASPass(e.vdev.ctx, v.upSRV, f.rtv, inW, inH, targetW, targetH, targetW, targetH, strength, GetSuperResSplitCompare())
		call(f.mutex, keyedReleaseSync, 0)
		return true
	}

	if !v.upscaled && useCAS {
		// Native 2K/4K path: lightweight 1x FidelityFX CAS + multi-scale detail sharpening directly on GPU.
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
		v.runCASPass(e.vdev.ctx, v.srcSRV, f.rtv, inW, inH, v.srcTexW, v.srcTexH, targetW, targetH, strength, GetSuperResSplitCompare())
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
