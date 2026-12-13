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

	// Create a 16x16 soft edge input texture (left=96, mid=128, right=160) and verify CAS boosts edge contrast.
	const w, h = 16, 16
	srcPixels := make([]byte, w*h*4)
	for y := range h {
		for x := range w {
			var v byte = 96
			if x == 7 {
				v = 112
			} else if x == 8 {
				v = 144
			} else if x > 8 {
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
	v.runCASPass(ctx, srcSRV, dstRTV, w, h, SuperResStrong)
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
	left := int(row[8*int(mapped.rowPitch)+7*4])
	right := int(row[8*int(mapped.rowPitch)+8*4])
	inDiff := 144 - 112
	outDiff := right - left
	t.Logf("CAS GPU edge contrast: input diff=%d (112->144), output diff=%d (%d->%d)", inDiff, outDiff, left, right)
	if outDiff <= inDiff {
		t.Fatalf("CAS shader did not increase edge contrast: got %d->%d (diff %d <= %d)", left, right, outDiff, inDiff)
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
