//go:build windows

package video

import (
	"fmt"
	"unsafe"
)

// Direct3D 11 Video Processor COM IIDs & vtable slots (Windows SDK d3d11.h).
var (
	iidID3D11VideoDevice  = guid{0x10EC4D5B, 0x975A, 0x4689, [8]byte{0xB9, 0xE4, 0xD0, 0xAA, 0xC3, 0x0F, 0xE3, 0x33}}
	iidID3D11VideoContext = guid{0x61F21C45, 0x3C0E, 0x4A74, [8]byte{0x9C, 0xEA, 0x67, 0x10, 0x0D, 0x9A, 0xD5, 0xE4}}

	// NVIDIA RTX Video Super Resolution stream extension GUID (mpv / Chromium / VLC).
	guidNVIDIAVSR = guid{0xD43CE1B3, 0x1F4B, 0x48AC, [8]byte{0xBA, 0xEE, 0xC3, 0xC2, 0x53, 0x75, 0xE6, 0xF7}}
	// Intel Video Super Resolution stream extension GUID.
	guidIntelVSR = guid{0x3A21614E, 0xA64B, 0x4E8E, [8]byte{0xA2, 0x1C, 0x8F, 0x5F, 0x7D, 0x71, 0x62, 0x26}}
)

const (
	// ID3D11VideoDevice vtable indices
	vdevCreateVideoProcessor          = 4
	vdevCreateVideoProcessorInputView = 8
	vdevCreateVideoProcessorOutputView = 9
	vdevCreateVideoProcessorEnumerator = 10

	// ID3D11VideoContext vtable indices
	vctxSetOutputTargetRect         = 13
	vctxSetStreamFrameFormat        = 27
	vctxSetStreamSourceRect         = 30
	vctxSetStreamDestRect           = 31
	vctxSetStreamAutoProcessingMode = 37
	vctxSetStreamFilter             = 38
	vctxSetStreamExtension          = 39
	vctxVideoProcessorBlt           = 53

	// D3D11_VIDEO_PROCESSOR_FILTER_EDGE_ENHANCEMENT = 5
	vpFilterEdgeEnhancement = 5
	// D3D11_VIDEO_USAGE_OPTIMAL_QUALITY = 2
	vpUsageOptimalQuality = 2
	// D3D11_VPIV_DIMENSION_TEXTURE2D / D3D11_VPOV_DIMENSION_TEXTURE2D = 1
	vpViewDimTexture2D = 1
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

// d3d11VSR holds the per-engine Direct3D 11 VideoProcessor pipeline used to
// hardware-upscale Media Foundation decoded frames directly on the GPU.
type d3d11VSR struct {
	vdev, vctx     uintptr
	enum, proc     uintptr
	srcTex, srcIV  uintptr
	inW, inH       int
	outW, outH     int
	mode           SuperResMode
	backendLabel   string
	failed         bool
}

func (v *d3d11VSR) close() {
	if v == nil {
		return
	}
	free(&v.srcIV)
	free(&v.srcTex)
	free(&v.proc)
	free(&v.enum)
	free(&v.vctx)
	free(&v.vdev)
}

func (v *d3d11VSR) resetPipeline() {
	free(&v.srcIV)
	free(&v.srcTex)
	free(&v.proc)
	free(&v.enum)
	v.inW, v.inH, v.outW, v.outH = 0, 0, 0, 0
}

func (e *mfEngine) ensureVSR(inW, inH, outW, outH int, mode SuperResMode) *d3d11VSR {
	if e.vsr != nil && e.vsr.failed {
		return nil
	}
	if e.vsr == nil {
		v := &d3d11VSR{}
		if failed(call(e.dev, comQueryInterface, uintptr(unsafe.Pointer(&iidID3D11VideoDevice)), uintptr(unsafe.Pointer(&v.vdev)))) ||
			failed(call(e.ctx, comQueryInterface, uintptr(unsafe.Pointer(&iidID3D11VideoContext)), uintptr(unsafe.Pointer(&v.vctx)))) {
			v.close()
			v.failed = true
			e.vsr = v
			return nil
		}
		e.vsr = v
	}
	v := e.vsr
	if v.proc != 0 && v.inW == inW && v.inH == inH && v.outW == outW && v.outH == outH && v.mode == mode {
		return v
	}
	// Release cached output views on all ring frames before recreating the enumerator.
	for i := range e.ring {
		free(&e.ring[i].ov)
	}
	v.resetPipeline()

	// Create private BGRA input texture for Media Foundation TransferVideoFrame.
	const (
		formatB8G8R8A8Unorm = 87
		usageDefault        = 0
		bindShaderResource  = 0x8
		bindRenderTarget    = 0x20
	)
	tdesc := texture2DDesc{
		Width: uint32(inW), Height: uint32(inH), MipLevels: 1, ArraySize: 1,
		Format: formatB8G8R8A8Unorm, SampleCount: 1,
		Usage: usageDefault, BindFlags: bindShaderResource | bindRenderTarget,
	}
	if failed(call(e.dev, devCreateTexture2D, uintptr(unsafe.Pointer(&tdesc)), 0, uintptr(unsafe.Pointer(&v.srcTex)))) {
		v.failed = true
		return nil
	}

	cdesc := vpContentDesc{
		InputFrameFormat: 0,
		InputWidth:       uint32(inW),
		InputHeight:      uint32(inH),
		OutputWidth:      uint32(outW),
		OutputHeight:     uint32(outH),
		Usage:            vpUsageOptimalQuality,
	}
	if failed(call(v.vdev, vdevCreateVideoProcessorEnumerator, uintptr(unsafe.Pointer(&cdesc)), uintptr(unsafe.Pointer(&v.enum)))) ||
		failed(call(v.vdev, vdevCreateVideoProcessor, v.enum, 0, uintptr(unsafe.Pointer(&v.proc)))) {
		v.resetPipeline()
		v.failed = true
		return nil
	}

	ivDesc := vpInputViewDesc{ViewDimension: vpViewDimTexture2D}
	if failed(call(v.vdev, vdevCreateVideoProcessorInputView, v.srcTex, v.enum, uintptr(unsafe.Pointer(&ivDesc)), uintptr(unsafe.Pointer(&v.srcIV)))) {
		v.resetPipeline()
		v.failed = true
		return nil
	}

	// Configure progressive frame, rects, and vendor super-resolution extensions.
	call(v.vctx, vctxSetStreamFrameFormat, v.proc, 0, 0)
	srcRect := [4]int32{0, 0, int32(inW), int32(inH)}
	dstRect := [4]int32{0, 0, int32(outW), int32(outH)}
	call(v.vctx, vctxSetStreamSourceRect, v.proc, 0, 1, uintptr(unsafe.Pointer(&srcRect)))
	call(v.vctx, vctxSetStreamDestRect, v.proc, 0, 1, uintptr(unsafe.Pointer(&dstRect)))
	call(v.vctx, vctxSetOutputTargetRect, v.proc, 1, uintptr(unsafe.Pointer(&dstRect)))

	backend := ""
	tryNVIDIA := func() bool {
		param := nvidiaVSRParam{Version: 1, Method: 2, Enable: 1}
		hr := call(v.vctx, vctxSetStreamExtension, v.proc, 0, uintptr(unsafe.Pointer(&guidNVIDIAVSR)), unsafe.Sizeof(param), uintptr(unsafe.Pointer(&param)))
		if !failed(hr) {
			backend = fmt.Sprintf("NVIDIA RTX VSR 硬件超分 (%dx%d → %dx%d)", inW, inH, outW, outH)
			return true
		}
		return false
	}
	tryIntel := func() bool {
		param := uint32(1)
		hr := call(v.vctx, vctxSetStreamExtension, v.proc, 0, uintptr(unsafe.Pointer(&guidIntelVSR)), unsafe.Sizeof(param), uintptr(unsafe.Pointer(&param)))
		if !failed(hr) {
			backend = fmt.Sprintf("Intel VSR 硬件超分 (%dx%d → %dx%d)", inW, inH, outW, outH)
			return true
		}
		return false
	}

	switch mode {
	case SuperResRTX:
		if !tryNVIDIA() {
			backend = fmt.Sprintf("D3D11 硬件高质量超分+锐化 (%dx%d → %dx%d)", inW, inH, outW, outH)
		}
	case SuperResIntel:
		if !tryIntel() {
			backend = fmt.Sprintf("D3D11 硬件高质量超分+锐化 (%dx%d → %dx%d)", inW, inH, outW, outH)
		}
	case SuperResAuto:
		if !tryNVIDIA() && !tryIntel() {
			backend = fmt.Sprintf("D3D11 通用显卡硬件超分+锐化 (%dx%d → %dx%d)", inW, inH, outW, outH)
		}
	default: // SuperResHQ
		backend = fmt.Sprintf("D3D11 通用显卡硬件超分+锐化 (%dx%d → %dx%d)", inW, inH, outW, outH)
	}

	// Enable D3D11 hardware auto-processing & edge enhancement (gracefully ignored if unsupported).
	call(v.vctx, vctxSetStreamAutoProcessingMode, v.proc, 0, 1)
	if mode == SuperResHQ || (backend != "" && backend[0] == 'D') {
		call(v.vctx, vctxSetStreamFilter, v.proc, 0, vpFilterEdgeEnhancement, 1, 50)
	}

	v.inW, v.inH, v.outW, v.outH, v.mode = inW, inH, outW, outH, mode
	v.backendLabel = backend
	setActiveSuperResBackend(backend)
	return v
}

func (e *mfEngine) transferWithVSR(f *sharedFrame, inW, inH, outW, outH int, mode SuperResMode) bool {
	v := e.ensureVSR(inW, inH, outW, outH, mode)
	if v == nil {
		return false
	}
	if f.tex == 0 || f.w != outW || f.h != outH {
		e.freeFrame(f)
		if !e.newShared(f, outW, outH) {
			return false
		}
	}
	if f.ov == 0 {
		ovDesc := vpOutputViewDesc{ViewDimension: vpViewDimTexture2D}
		if failed(call(v.vdev, vdevCreateVideoProcessorOutputView, f.tex, v.enum, uintptr(unsafe.Pointer(&ovDesc)), uintptr(unsafe.Pointer(&f.ov)))) {
			v.failed = true
			return false
		}
	}

	// 1. Decode native frame into private input texture via Media Foundation.
	srcRect := [4]int32{0, 0, int32(inW), int32(inH)}
	border := uint32(0xff000000)
	if failed(call(e.engine, engineTransferVideoFrame, v.srcTex, 0, uintptr(unsafe.Pointer(&srcRect)), uintptr(unsafe.Pointer(&border)))) {
		return false
	}

	// 2. Lock shared output texture and run GPU D3D11 VideoProcessorBlt (RTX VSR / Intel VSR / HQ 2x).
	const acquireTimeout = 100
	if hr := call(f.mutex, keyedAcquireSync, 0, acquireTimeout); failed(hr) || hr == 0x102 {
		return false
	}
	stream := vpStream{
		Enable:        1,
		pInputSurface: v.srcIV,
	}
	hr := call(v.vctx, vctxVideoProcessorBlt, v.proc, f.ov, 0, 1, uintptr(unsafe.Pointer(&stream)))
	call(f.mutex, keyedReleaseSync, 0)
	if failed(hr) {
		v.failed = true
		return false
	}
	return true
}
