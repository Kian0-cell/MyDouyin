//go:build windows

package video

import (
	"testing"
	"unsafe"

	"github.com/egoist/mygo/internal/gpu/d3d11/device"
)

func TestD3D11CASShaderCompileAndRender(t *testing.T) {
	vs, err := compileHLSL(casVertexShaderHLSL, "main", "vs_5_0")
	if err != nil || len(vs) == 0 {
		t.Fatalf("compileHLSL vs_5_0 failed: %v (len=%d)", err, len(vs))
	}
	ps, err := compileHLSL(casPixelShaderHLSL, "main", "ps_5_0")
	if err != nil || len(ps) == 0 {
		t.Fatalf("compileHLSL ps_5_0 failed: %v (len=%d)", err, len(ps))
	}

	dev, ctx, _, err := device.NewForVideo()
	if err != nil {
		t.Skipf("no D3D11 video device: %v", err)
	}
	defer func() {
		free(&ctx)
		free(&dev)
	}()

	pipe := newCASShaderPipeline(dev)
	if pipe == nil || pipe.failed {
		t.Fatalf("newCASShaderPipeline failed")
	}
	defer pipe.close()

	// Create a 32x32 soft edge input texture simulating a 2K->4K upscaled edge
	// (ramp across 4 pixels: 96 -> 108 -> 120 -> 136 -> 148 -> 160) and verify
	// Multi-Scale CAS + Detail + Clarity boosts edge contrast monotonically across Light < Medium < Strong.
	const w, h = 32, 32
	srcPixels := make([]byte, w*h*4)
	for y := range h {
		for x := range w {
			var v byte = 96
			switch {
			case x == 14:
				v = 108
			case x == 15:
				v = 120
			case x == 16:
				v = 136
			case x == 17:
				v = 148
			case x > 17:
				v = 160
			}
			off := (y*w + x) * 4
			srcPixels[off], srcPixels[off+1], srcPixels[off+2], srcPixels[off+3] = v, v, v, 255
		}
	}
	type subresourceData struct {
		pSysMem          uintptr
		sysMemPitch      uint32
		sysMemSlicePitch uint32
	}
	initData := subresourceData{pSysMem: uintptr(unsafe.Pointer(&srcPixels[0])), sysMemPitch: w * 4}

	const (
		formatBGRA         = 87
		bindShaderResource = 0x8
		bindRenderTarget   = 0x20
		usageStaging       = 3
		cpuAccessRead      = 0x20000
	)
	var srcTex, srcSRV, dstTex, dstRTV, stgTex uintptr
	td := texture2DDesc{Width: w, Height: h, MipLevels: 1, ArraySize: 1, Format: formatBGRA, SampleCount: 1, BindFlags: bindShaderResource}
	if failed(call(dev, devCreateTexture2D, uintptr(unsafe.Pointer(&td)), uintptr(unsafe.Pointer(&initData)), uintptr(unsafe.Pointer(&srcTex)))) {
		t.Fatal("CreateTexture2D src failed")
	}
	defer free(&srcTex)
	if failed(call(dev, devCreateShaderResourceView, srcTex, 0, uintptr(unsafe.Pointer(&srcSRV)))) {
		t.Fatal("CreateShaderResourceView failed")
	}
	defer free(&srcSRV)

	dd := texture2DDesc{Width: w, Height: h, MipLevels: 1, ArraySize: 1, Format: formatBGRA, SampleCount: 1, BindFlags: bindRenderTarget}
	if failed(call(dev, devCreateTexture2D, uintptr(unsafe.Pointer(&dd)), 0, uintptr(unsafe.Pointer(&dstTex)))) {
		t.Fatal("CreateTexture2D dst failed")
	}
	defer free(&dstTex)
	if failed(call(dev, devCreateRenderTargetView, dstTex, 0, uintptr(unsafe.Pointer(&dstRTV)))) {
		t.Fatal("CreateRenderTargetView failed")
	}
	defer free(&dstRTV)

	sd := texture2DDesc{Width: w, Height: h, MipLevels: 1, ArraySize: 1, Format: formatBGRA, SampleCount: 1, Usage: usageStaging, CPUAccessFlags: cpuAccessRead}
	if failed(call(dev, devCreateTexture2D, uintptr(unsafe.Pointer(&sd)), 0, uintptr(unsafe.Pointer(&stgTex)))) {
		t.Fatal("CreateTexture2D staging failed")
	}
	defer free(&stgTex)

	v := &d3d11VSR{cas: pipe}
	measure := func(s SuperResStrength) (left, right int) {
		v.runCASPass(ctx, srcSRV, dstRTV, 20, 20, w, h, s, false)
		call(ctx, ctxCopyResource, stgTex, dstTex)
		var mapped struct {
			data               uintptr
			rowPitch, depthPit uint32
		}
		if failed(call(ctx, ctxMap, stgTex, 0, 1, 0, uintptr(unsafe.Pointer(&mapped)))) {
			t.Fatal("Map staging failed")
		}
		defer call(ctx, ctxUnmap, stgTex, 0)
		row := unsafe.Slice((*byte)(cptr(mapped.data)), int(mapped.rowPitch)*h)
		return int(row[16*int(mapped.rowPitch)+15*4]), int(row[16*int(mapped.rowPitch)+16*4])
	}

	inDiff := 136 - 120
	lL, rL := measure(SuperResLight)
	lM, rM := measure(SuperResMedium)
	lS, rS := measure(SuperResStrong)
	dL, dM, dS := rL-lL, rM-lM, rS-lS
	t.Logf("Multi-Scale GPU SR edge contrast (inDiff=%d, 120->136): Light=%d (%d->%d), Medium=%d (%d->%d), Strong=%d (%d->%d)",
		inDiff, dL, lL, rL, dM, lM, rM, dS, lS, rS)
	if !(dL > inDiff && dM > dL && dS > dM) {
		t.Fatalf("expected strictly increasing clarity Light(%d) < Medium(%d) < Strong(%d) above input(%d)", dL, dM, dS, inDiff)
	}

	// Verify Split-Screen Compare keeps left untouched (x=10), draws cyan divider at center (x=16),
	// and enhances right half (compare symmetric soft edge at x=8 vs x=24).
	for y := range h {
		for x := range w {
			var v byte = 96
			switch {
			case x == 8 || x == 24:
				v = 116
			case x == 9 || x == 25:
				v = 140
			case (x > 9 && x < 16) || x > 25:
				v = 160
			}
			off := (y*w + x) * 4
			srcPixels[off], srcPixels[off+1], srcPixels[off+2], srcPixels[off+3] = v, v, v, 255
		}
	}
	var splitSrcTex, splitSrcSRV uintptr
	if failed(call(dev, devCreateTexture2D, uintptr(unsafe.Pointer(&td)), uintptr(unsafe.Pointer(&initData)), uintptr(unsafe.Pointer(&splitSrcTex)))) {
		t.Fatal("CreateTexture2D split src failed")
	}
	defer free(&splitSrcTex)
	if failed(call(dev, devCreateShaderResourceView, splitSrcTex, 0, uintptr(unsafe.Pointer(&splitSrcSRV)))) {
		t.Fatal("CreateShaderResourceView split failed")
	}
	defer free(&splitSrcSRV)

	v.runCASPass(ctx, splitSrcSRV, dstRTV, 20, 20, w, h, SuperResStrong, true)
	call(ctx, ctxCopyResource, stgTex, dstTex)
	var mapped struct {
		data               uintptr
		rowPitch, depthPit uint32
	}
	if failed(call(ctx, ctxMap, stgTex, 0, 1, 0, uintptr(unsafe.Pointer(&mapped)))) {
		t.Fatal("Map staging split failed")
	}
	defer call(ctx, ctxUnmap, stgTex, 0)
	row := unsafe.Slice((*byte)(cptr(mapped.data)), int(mapped.rowPitch)*h)
	leftL := int(row[16*int(mapped.rowPitch)+8*4])
	leftR := int(row[16*int(mapped.rowPitch)+9*4])
	rightL := int(row[16*int(mapped.rowPitch)+24*4])
	rightR := int(row[16*int(mapped.rowPitch)+25*4])
	centerB := int(row[16*int(mapped.rowPitch)+16*4])
	t.Logf("Split-Compare check: left orig=%d->%d (diff=%d), right enhanced=%d->%d (diff=%d), centerDividerB=%d",
		leftL, leftR, leftR-leftL, rightL, rightR, rightR-rightL, centerB)
	if leftL != 116 || leftR != 140 {
		t.Fatalf("Split-Compare altered left original half: got %d->%d, want 116->140", leftL, leftR)
	}
	if rightR-rightL <= leftR-leftL {
		t.Fatalf("Split-Compare did not enhance right half: right diff=%d <= left diff=%d", rightR-rightL, leftR-leftL)
	}
	if centerB < 240 {
		t.Fatalf("Split-Compare missing center divider line: B=%d", centerB)
	}
}

func TestVSROutputSizeCovers1KAnd2KTo4K(t *testing.T) {
	SetSuperResUpscale2K(true)
	cases := []struct {
		inW, inH, wantW, wantH int
	}{
		{720, 1280, 1440, 2560},   // 720P portrait -> 2K
		{1920, 1080, 3840, 2160},  // 1080P landscape -> 4K
		{1080, 1920, 2160, 3840},  // 1080P portrait -> 4K
		{2560, 1440, 3840, 2160},  // 2K landscape -> 4K (1.5x)
		{1440, 2560, 2160, 3840},  // 2K portrait -> 4K (1.5x)
		{3840, 2160, 3840, 2160},  // Native 4K stays 4K (1x CAS)
	}
	for _, tc := range cases {
		gw, gh := vsrOutputSize(tc.inW, tc.inH)
		if gw != tc.wantW || gh != tc.wantH {
			t.Fatalf("vsrOutputSize(%d,%d) = (%d,%d), want (%d,%d)", tc.inW, tc.inH, gw, gh, tc.wantW, tc.wantH)
		}
	}
	SetSuperResUpscale2K(false)
	defer SetSuperResUpscale2K(true)
	if gw, gh := vsrOutputSize(2560, 1440); gw != 2560 || gh != 1440 {
		t.Fatalf("with 2K upscale disabled: vsrOutputSize(2560,1440) = (%d,%d), want (2560,1440)", gw, gh)
	}
}

func TestD3D11VideoProcessorBltWithNVIDIAVSR(t *testing.T) {
	dev, ctx, _, err := device.NewForVideo()
	if err != nil {
		t.Skipf("no D3D11 video device: %v", err)
	}
	defer func() {
		free(&ctx)
		free(&dev)
	}()
	eng := &mfEngine{vdev: &videoDevice{dev: dev, ctx: ctx}}
	defer func() {
		if eng.vsr != nil {
			eng.vsr.close()
		}
	}()
	v := eng.ensureVSR(1280, 720, 2560, 1440, SuperResAuto, SuperResStrong)
	if v == nil {
		t.Fatal("ensureVSR returned nil")
	}
	t.Logf("ensureVSR stats: %+v", ActiveSuperResStats())
	if !v.upscaled || v.upOV == 0 {
		t.Fatalf("upscaled=%v upOV=%x", v.upscaled, v.upOV)
	}
	stream := vpStream{Enable: 1, pInputSurface: v.srcIV}
	hr := call(v.vctx, vctxVideoProcessorBlt, v.proc, v.upOV, 0, 1, uintptr(unsafe.Pointer(&stream)))
	t.Logf("VideoProcessorBlt 1280x720->2560x1440 hr=0x%x (failed=%v)", uint32(hr), failed(hr))

	v2 := eng.ensureVSR(2560, 1440, 3840, 2160, SuperResAuto, SuperResStrong)
	if v2 == nil {
		t.Fatal("ensureVSR 2K->4K returned nil")
	}
	stream2 := vpStream{Enable: 1, pInputSurface: v2.srcIV}
	hr2 := call(v2.vctx, vctxVideoProcessorBlt, v2.proc, v2.upOV, 0, 1, uintptr(unsafe.Pointer(&stream2)))
	t.Logf("VideoProcessorBlt 2560x1440->3840x2160 hr=0x%x (failed=%v)", uint32(hr2), failed(hr2))
}
