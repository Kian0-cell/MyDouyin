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
	psFast, err := compileHLSL(casFastPixelShaderHLSL, "main", "ps_5_0")
	if err != nil || len(psFast) == 0 {
		t.Fatalf("compileHLSL fast ps_5_0 failed: %v (len=%d)", err, len(psFast))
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
		v.runCASPass(ctx, srcSRV, srcSRV, dstRTV, 20, 20, w, h, w, h, w, h, s, false)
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
	lU, rU := measure(SuperResUltra)
	dL, dM, dS, dU := rL-lL, rM-lM, rS-lS, rU-lU
	t.Logf("Multi-Scale GPU SR edge contrast (inDiff=%d, 120->136): Light=%d (%d->%d), Medium=%d (%d->%d), Strong=%d (%d->%d), Ultra=%d (%d->%d)",
		inDiff, dL, lL, rL, dM, lM, rM, dS, lS, rS, dU, lU, rU)
	if !(dL > inDiff && dM > dL && dS > dM && dU >= dS) {
		t.Fatalf("expected strictly increasing clarity Light(%d) < Medium(%d) < Strong(%d) <= Ultra(%d) above input(%d)", dL, dM, dS, dU, inDiff)
	}

	// Also verify the 10-Tap 4K Fast shader directly (used for 1080p->4K & 2K->4K 60fps):
	// it must also deliver strong edge thinning + RCAS clarity, not weak 5-tap blur.
	fastOnlyPipe := &casShaderPipeline{
		vs: pipe.vs, ps: pipe.psFast, psFast: pipe.psFast,
		sampler: pipe.sampler, raster: pipe.raster, cbuf: pipe.cbuf,
	}
	vFast := &d3d11VSR{cas: fastOnlyPipe}
	vFast.runCASPass(ctx, srcSRV, srcSRV, dstRTV, 20, 20, w, h, w, h, w, h, SuperResStrong, false)
	call(ctx, ctxCopyResource, stgTex, dstTex)
	var mappedFast struct {
		data               uintptr
		rowPitch, depthPit uint32
	}
	if failed(call(ctx, ctxMap, stgTex, 0, 1, 0, uintptr(unsafe.Pointer(&mappedFast)))) {
		t.Fatal("Map staging fast failed")
	}
	rowFast := unsafe.Slice((*byte)(cptr(mappedFast.data)), int(mappedFast.rowPitch)*h)
	fL := int(rowFast[16*int(mappedFast.rowPitch)+15*4])
	fR := int(rowFast[16*int(mappedFast.rowPitch)+16*4])
	call(ctx, ctxUnmap, stgTex, 0)
	fDiff := fR - fL
	t.Logf("10-Tap 4K Fast SR edge contrast (inDiff=%d): Strong=%d (%d->%d)", inDiff, fDiff, fL, fR)
	if fDiff <= inDiff+10 {
		t.Fatalf("10-Tap 4K Fast SR contrast too weak: %d (inDiff=%d)", fDiff, inDiff)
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

	v.runCASPass(ctx, splitSrcSRV, splitSrcSRV, dstRTV, 20, 20, w, h, 20, 20, w, h, SuperResStrong, true)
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

func TestD3D11CASShaderSuppressesFlatNoise(t *testing.T) {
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

	// Synthesize a compressed parchment/brown flat background (RGB ~ 92,68,46)
	// with realistic +/-5 pixel grain noise (the exact failure mode from cartoon/
	// history videos with paper-texture backgrounds). Verify Strong super-res
	// suppresses grain instead of amplifying it into sandpaper.
	const w, h = 64, 64
	const baseB, baseG, baseR = 46, 68, 92
	srcPixels := make([]byte, w*h*4)
	inAbsSum := 0
	for y := range h {
		for x := range w {
			// Deterministic pseudo-random uncorrelated grain in [-5, +5]
			hash := ((x*73856093) ^ (y*19349663)) & 0xFF
			delta := (hash % 11) - 5
			inAbsSum += max(delta, -delta)
			off := (y*w + x) * 4
			srcPixels[off] = byte(baseB + delta)
			srcPixels[off+1] = byte(baseG + delta)
			srcPixels[off+2] = byte(baseR + delta)
			srcPixels[off+3] = 255
		}
	}
	inMAD := float64(inAbsSum) / float64(w*h)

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
	v.runCASPass(ctx, srcSRV, srcSRV, dstRTV, 32, 32, w, h, w, h, w, h, SuperResStrong, false)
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

	// Measure interior (skip 4px border) green-channel deviation from its mean.
	sumG, cnt := 0, 0
	for y := 4; y < h-4; y++ {
		for x := 4; x < w-4; x++ {
			sumG += int(row[y*int(mapped.rowPitch)+x*4+1])
			cnt++
		}
	}
	meanG := float64(sumG) / float64(cnt)
	outAbsSum, maxDev := 0.0, 0.0
	for y := 4; y < h-4; y++ {
		for x := 4; x < w-4; x++ {
			diff := float64(row[y*int(mapped.rowPitch)+x*4+1]) - meanG
			if diff < 0 {
				diff = -diff
			}
			outAbsSum += diff
			if diff > maxDev {
				maxDev = diff
			}
		}
	}
	outMAD := outAbsSum / float64(cnt)
	t.Logf("Flat noisy parchment (SuperResStrong): inMAD=%.2f -> outMAD=%.2f (maxDev=%.2f)", inMAD, outMAD, maxDev)
	if outMAD > inMAD {
		t.Fatalf("shader amplified flat-surface grain noise: inMAD=%.2f -> outMAD=%.2f", inMAD, outMAD)
	}
}

func TestD3D11Anime4KEdgeThinningAndTrueRawSplitCompare(t *testing.T) {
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

	const w, h = 64, 64
	const (
		formatBGRA         = 87
		bindShaderResource = 0x8
		bindRenderTarget   = 0x20
		usageStaging       = 3
		cpuAccessRead      = 0x20000
	)
	type subresourceData struct {
		pSysMem          uintptr
		sysMemPitch      uint32
		sysMemSlicePitch uint32
	}

	makeSRV := func(pixels []byte) (tex, srv uintptr) {
		td := texture2DDesc{Width: w, Height: h, MipLevels: 1, ArraySize: 1, Format: formatBGRA, SampleCount: 1, BindFlags: bindShaderResource}
		initData := subresourceData{pSysMem: uintptr(unsafe.Pointer(&pixels[0])), sysMemPitch: w * 4}
		if failed(call(dev, devCreateTexture2D, uintptr(unsafe.Pointer(&td)), uintptr(unsafe.Pointer(&initData)), uintptr(unsafe.Pointer(&tex)))) {
			t.Fatal("CreateTexture2D failed")
		}
		if failed(call(dev, devCreateShaderResourceView, tex, 0, uintptr(unsafe.Pointer(&srv)))) {
			t.Fatal("CreateShaderResourceView failed")
		}
		return tex, srv
	}

	var dstTex, dstRTV, stgTex uintptr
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

	// 1. Verify Anime4K-style gradient edge thinning on a blurry 5px dark anime outline
	//    (background 200 -> blur shoulder 140 -> core 60 -> blur shoulder 140 -> background 200).
	linePixels := make([]byte, w*h*4)
	for y := range h {
		for x := range w {
			var v byte = 200
			switch x {
			case 30, 34:
				v = 172
			case 31, 33:
				v = 128
			case 32:
				v = 56
			}
			off := (y*w + x) * 4
			linePixels[off], linePixels[off+1], linePixels[off+2], linePixels[off+3] = v, v, v, 255
		}
	}
	lineTex, lineSRV := makeSRV(linePixels)
	defer free(&lineTex)
	defer free(&lineSRV)

	v := &d3d11VSR{cas: pipe}
	v.runCASPass(ctx, lineSRV, lineSRV, dstRTV, 32, 32, w, h, w, h, w, h, SuperResStrong, false)
	call(ctx, ctxCopyResource, stgTex, dstTex)
	var mapped struct {
		data               uintptr
		rowPitch, depthPit uint32
	}
	if failed(call(ctx, ctxMap, stgTex, 0, 1, 0, uintptr(unsafe.Pointer(&mapped)))) {
		t.Fatal("Map staging failed")
	}
	row := unsafe.Slice((*byte)(cptr(mapped.data)), int(mapped.rowPitch)*h)
	s30 := int(row[32*int(mapped.rowPitch)+30*4])
	s31 := int(row[32*int(mapped.rowPitch)+31*4])
	s32 := int(row[32*int(mapped.rowPitch)+32*4])
	s33 := int(row[32*int(mapped.rowPitch)+33*4])
	s34 := int(row[32*int(mapped.rowPitch)+34*4])
	call(ctx, ctxUnmap, stgTex, 0)
	t.Logf("Anime4K line thinning (in: 172,128,56,128,172): out=%d,%d,%d,%d,%d", s30, s31, s32, s33, s34)
	if s31 <= 128 || s33 <= 128 || s32 > 64 {
		t.Fatalf("expected blurry shoulders (128) to thin toward background (200) while core stays dark: got %d,%d,%d", s31, s32, s33)
	}

	// 2. Verify True Raw-vs-Enhanced Split-Compare binds distinct rawSRV (t1) on left
	//    and enhanced upSRV (t0) on right (never comparing upSRV against itself).
	rawPixels := make([]byte, w*h*4)
	upPixels := make([]byte, w*h*4)
	for i := 0; i < len(rawPixels); i += 4 {
		rawPixels[i], rawPixels[i+1], rawPixels[i+2], rawPixels[i+3] = 44, 44, 44, 255
		upPixels[i], upPixels[i+1], upPixels[i+2], upPixels[i+3] = 204, 204, 204, 255
	}
	rawTex, rawSRV := makeSRV(rawPixels)
	defer free(&rawTex)
	defer free(&rawSRV)
	upTex, upSRV := makeSRV(upPixels)
	defer free(&upTex)
	defer free(&upSRV)

	v.runCASPass(ctx, upSRV, rawSRV, dstRTV, w, h, w, h, w, h, w, h, SuperResMedium, true)
	call(ctx, ctxCopyResource, stgTex, dstTex)
	if failed(call(ctx, ctxMap, stgTex, 0, 1, 0, uintptr(unsafe.Pointer(&mapped)))) {
		t.Fatal("Map staging split raw failed")
	}
	row = unsafe.Slice((*byte)(cptr(mapped.data)), int(mapped.rowPitch)*h)
	leftVal := int(row[32*int(mapped.rowPitch)+12*4])
	rightVal := int(row[32*int(mapped.rowPitch)+52*4])
	divB := int(row[32*int(mapped.rowPitch)+32*4])
	call(ctx, ctxUnmap, stgTex, 0)
	t.Logf("True Raw Split-Compare: left(rawTex)=%d (want 44), right(upTex)=%d (want 204), dividerB=%d", leftVal, rightVal, divB)
	if leftVal != 44 || rightVal != 204 || divB < 240 {
		t.Fatalf("True Raw Split-Compare mismatch: left=%d right=%d divB=%d", leftVal, rightVal, divB)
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

	// Verify <1K (360P/480P/540P) up to 4x upscaling & 2K / 4KMax target tiers.
	SetSuperResUpscale2K(true)
	SetSuperResTarget(SuperResTargetAuto)
	defer SetSuperResTarget(SuperResTargetAuto)
	if gw, gh := vsrOutputSize(640, 360); gw != 2560 || gh != 1440 {
		t.Fatalf("Auto 360P->2K (4x): got (%d,%d), want (2560,1440)", gw, gh)
	}
	if gw, gh := vsrOutputSize(960, 540); gw != 2560 || gh != 1440 {
		t.Fatalf("Auto 540P->2K: got (%d,%d), want (2560,1440)", gw, gh)
	}

	SetSuperResTarget(SuperResTarget2K)
	if gw, gh := vsrOutputSize(1920, 1080); gw != 2560 || gh != 1440 {
		t.Fatalf("Target2K 1080P->2K: got (%d,%d), want (2560,1440)", gw, gh)
	}
	if gw, gh := vsrOutputSize(2560, 1440); gw != 2560 || gh != 1440 {
		t.Fatalf("Target2K 2K stays 2K: got (%d,%d), want (2560,1440)", gw, gh)
	}

	SetSuperResTarget(SuperResTarget4KMax)
	if gw, gh := vsrOutputSize(1280, 720); gw != 3840 || gh != 2160 {
		t.Fatalf("Target4KMax 720P->4K (3x): got (%d,%d), want (3840,2160)", gw, gh)
	}
	if gw, gh := vsrOutputSize(960, 540); gw != 3840 || gh != 2160 {
		t.Fatalf("Target4KMax 540P->4K (4x): got (%d,%d), want (3840,2160)", gw, gh)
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

	// Verify 1-slot warm VSR pipeline recycling across back-to-back videos of the same resolution.
	vdev, err := acquireVideoDevice()
	if err != nil {
		t.Skipf("acquireVideoDevice unavailable: %v", err)
	}
	defer vdev.put()
	e1 := &mfEngine{vdev: vdev}
	vdev.ctxMu.Lock()
	p1 := e1.ensureVSR(1920, 1080, 3840, 2160, SuperResAuto, SuperResMedium)
	if p1 == nil || !p1.sharedDev {
		vdev.ctxMu.Unlock()
		t.Fatalf("expected shared-device VSR pipeline, got %+v", p1)
	}
	origSrcTex, origUpTex := p1.srcTex, p1.upTex
	vdev.ctxMu.Unlock()
	vdev.recycleVSR(p1)
	e1.vsr = nil

	e2 := &mfEngine{vdev: vdev}
	defer func() {
		if e2.vsr != nil {
			vdev.recycleVSR(e2.vsr)
			e2.vsr = nil
		}
	}()
	vdev.ctxMu.Lock()
	p2 := e2.ensureVSR(1920, 1080, 3840, 2160, SuperResAuto, SuperResStrong)
	vdev.ctxMu.Unlock()
	if p2 != p1 || p2.srcTex != origSrcTex || p2.upTex != origUpTex || p2.strength != SuperResStrong {
		t.Fatalf("expected 0ms warm VSR recycle + in-place strength update: p1=%p p2=%p strength=%v", p1, p2, p2.strength)
	}
	t.Logf("Warm VSR recycle verified: reused srcTex=0x%x upTex=0x%x with in-place strength=%v", p2.srcTex, p2.upTex, p2.strength)
}

func TestVSRUltrawideStrideIntegrity(t *testing.T) {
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

	resolutions := [][2]int{
		{2560, 1440},
		{2400, 1080},
		{2340, 1080},
		{2412, 1080},
		{2532, 1170},
		{2376, 1080},
		{2280, 1080},
		{2560, 1180},
		{2772, 1240},
		{1920, 886},
		{2408, 1080},
		{2388, 1080},
		{1080, 2340},
		{1080, 2400},
	}

	const (
		formatBGRA    = 87
		usageStaging  = 3
		cpuAccessRead = 0x20000
	)
	for _, res := range resolutions {
		inW, inH := res[0], res[1]
		outW, outH := vsrOutputSize(inW, inH)
		if outW%16 != 0 || outH%16 != 0 {
			t.Fatalf("vsrOutputSize(%d,%d) = (%d,%d) not 16-aligned", inW, inH, outW, outH)
		}
		for _, mode := range []SuperResMode{SuperResAuto, SuperResHQ} {
			v := eng.ensureVSR(inW, inH, outW, outH, mode, SuperResMedium)
			if v == nil || !v.upscaled || v.upTex == 0 {
				t.Logf("skip %dx%d mode=%d", inW, inH, mode)
				continue
			}
			if v.srcTexW%16 != 0 || v.srcTexH%16 != 0 {
				t.Fatalf("srcTex %dx%d not 16-aligned for %dx%d", v.srcTexW, v.srcTexH, inW, inH)
			}
			// Fill v.srcTex (padded to srcTexW x srcTexH) with vertical color stripes in active [0..inW, 0..inH].
			srcBuf := make([]byte, v.srcTexW*v.srcTexH*4)
			for y := range inH {
				rowOff := y * v.srcTexW * 4
				for x := range inW {
					r := byte((x * 255) / inW)
					g := byte(((x / 32) % 2) * 200)
					b := byte(255 - r)
					off := rowOff + x*4
					srcBuf[off], srcBuf[off+1], srcBuf[off+2], srcBuf[off+3] = b, g, r, 255
				}
			}
			call(ctx, ctxUpdateSubresource, v.srcTex, 0, 0, uintptr(unsafe.Pointer(&srcBuf[0])), uintptr(v.srcTexW*4), 0)

			// Run 2 consecutive frames through VideoProcessorBlt + runCASPass + ctxClearState
			// to ensure immediate-context state reset never corrupts subsequent frames.
			var casOut, casRTV uintptr
			cd := texture2DDesc{Width: uint32(outW), Height: uint32(outH), MipLevels: 1, ArraySize: 1, Format: formatBGRA, SampleCount: 1, BindFlags: 0x20}
			if failed(call(dev, devCreateTexture2D, uintptr(unsafe.Pointer(&cd)), 0, uintptr(unsafe.Pointer(&casOut)))) ||
				failed(call(dev, devCreateRenderTargetView, casOut, 0, uintptr(unsafe.Pointer(&casRTV)))) {
				free(&casRTV)
				free(&casOut)
				t.Fatal("create casOut failed")
			}
			for frame := 0; frame < 2; frame++ {
				stream := vpStream{Enable: 1, pInputSurface: v.srcIV}
				hr := call(v.vctx, vctxVideoProcessorBlt, v.proc, v.upOV, 0, 1, uintptr(unsafe.Pointer(&stream)))
				if failed(hr) {
					free(&casRTV)
					free(&casOut)
					t.Fatalf("FAIL BLT %dx%d->%dx%d mode=%d frame=%d hr=0x%x", inW, inH, outW, outH, mode, frame, uint32(hr))
				}
				v.runCASPass(ctx, v.upSRV, v.srcSRV, casRTV, inW, inH, outW, outH, v.srcTexW, v.srcTexH, outW, outH, SuperResMedium, false)
			}
			var stg uintptr
			sd := texture2DDesc{Width: uint32(outW), Height: uint32(outH), MipLevels: 1, ArraySize: 1, Format: formatBGRA, SampleCount: 1, Usage: usageStaging, CPUAccessFlags: cpuAccessRead}
			if failed(call(dev, devCreateTexture2D, uintptr(unsafe.Pointer(&sd)), 0, uintptr(unsafe.Pointer(&stg)))) {
				free(&casRTV)
				free(&casOut)
				t.Fatal("create staging failed")
			}
			call(ctx, ctxCopyResource, stg, casOut)
			var mapped struct {
				data               uintptr
				rowPitch, depthPit uint32
			}
			if failed(call(ctx, ctxMap, stg, 0, 1, 0, uintptr(unsafe.Pointer(&mapped)))) {
				free(&stg)
				free(&casRTV)
				free(&casOut)
				t.Fatal("map staging failed")
			}
			raw := unsafe.Slice((*byte)(cptr(mapped.data)), int(mapped.rowPitch)*outH)
			y1, y2 := outH/4, (3*outH)/4
			maxDiff := 0
			badCols := 0
			for x := 8; x < outW-8; x += 4 {
				p1 := y1*int(mapped.rowPitch) + x*4
				p2 := y2*int(mapped.rowPitch) + x*4
				for c := range 3 {
					d := int(raw[p1+c]) - int(raw[p2+c])
					if d < 0 {
						d = -d
					}
					if d > maxDiff {
						maxDiff = d
					}
					if d > 15 {
						badCols++
						break
					}
				}
			}
			call(ctx, ctxUnmap, stg, 0)
			free(&stg)
			free(&casRTV)
			free(&casOut)
			t.Logf("res=%dx%d (src=%dx%d) -> %dx%d mode=%d (%s): maxRowDiff=%d badCols=%d", inW, inH, v.srcTexW, v.srcTexH, outW, outH, mode, v.vendorName, maxDiff, badCols)
			if badCols > 0 {
				t.Fatalf("stride corruption on %dx%d->%dx%d: badCols=%d maxRowDiff=%d", inW, inH, outW, outH, badCols, maxDiff)
			}
		}
	}
}
