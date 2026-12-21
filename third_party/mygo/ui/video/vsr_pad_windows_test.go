//go:build windows && (amd64 || arm64)

package video

import (
	"testing"
	"unsafe"
)

// TestVSRPaddedUltrawideRTXNoShear runs the real D3D11 RTX VSR + CAS pipeline
// on the host GPU across standard and non-8-aligned ultrawide resolutions
// (1920x818, 1920x812, 2340x1080, 2412x1080, 1920x1080, 1080x1920) using a
// vertical-stripe test frame so any diagonal row-stride shear immediately fails.
func TestVSRPaddedUltrawideRTXNoShear(t *testing.T) {
	vdev, err := acquireVideoDevice()
	if err != nil || vdev == nil {
		t.Skipf("D3D11 video device unavailable: %v", err)
	}
	defer vdev.put()

	cases := []struct {
		name string
		w, h int
	}{
		{"cinema_1920x818", 1920, 818},
		{"cinema_1920x812", 1920, 812},
		{"mobile_2340x1080", 2340, 1080},
		{"mobile_2412x1080", 2412, 1080},
		{"std_1920x1080", 1920, 1080},
		{"vert_1080x1920", 1080, 1920},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := &mfEngine{vdev: vdev}
			defer func() {
				vdev.ctxMu.Lock()
				if e.vsr != nil {
					e.vsr.close()
				}
				vdev.ctxMu.Unlock()
			}()

			outW, outH := vsrOutputSize(tc.w, tc.h)
			vdev.ctxMu.Lock()
			v := e.ensureVSR(tc.w, tc.h, outW, outH, SuperResAuto, SuperResMedium)
			if v == nil || !v.upscaled || v.upSRV == 0 || v.cas == nil || v.cas.failed {
				vdev.ctxMu.Unlock()
				t.Fatalf("ensureVSR(%dx%d -> %dx%d) failed or did not upscale: v=%+v", tc.w, tc.h, outW, outH, v)
			}

			// Upload a vertical-stripe BGRA image into [0..inW, 0..inH] with black padding outside.
			srcBytes := make([]byte, v.srcTexW*v.srcTexH*4)
			for y := 0; y < tc.h; y++ {
				for x := 0; x < tc.w; x++ {
					off := (y*v.srcTexW + x) * 4
					val := byte(60)
					if (x/64)%2 == 1 {
						val = 200
					}
					srcBytes[off+0] = val
					srcBytes[off+1] = val
					srcBytes[off+2] = val
					srcBytes[off+3] = 255
				}
			}
			call(vdev.ctx, ctxUpdateSubresource, v.srcTex, 0, 0, uintptr(unsafe.Pointer(&srcBytes[0])), uintptr(v.srcTexW*4), 0)

			// Run VideoProcessorBlt (RTX VSR) -> v.upOV
			stream := vpStream{Enable: 1, pInputSurface: v.srcIV}
			if hr := call(v.vctx, vctxVideoProcessorBlt, v.proc, v.upOV, 0, 1, uintptr(unsafe.Pointer(&stream))); failed(hr) {
				vdev.ctxMu.Unlock()
				t.Fatalf("VideoProcessorBlt failed: hr=0x%x", hr)
			}

			// Create output RT + staging texture for readback.
			const (
				formatBGRA       = 87
				usageDefault     = 0
				usageStaging     = 3
				bindRenderTarget = 0x20
				cpuAccessRead    = 0x20000
			)
			var outTex, outRTV, stgTex uintptr
			defer func() {
				free(&outRTV)
				free(&outTex)
				free(&stgTex)
			}()
			odesc := texture2DDesc{Width: uint32(outW), Height: uint32(outH), MipLevels: 1, ArraySize: 1, Format: formatBGRA, SampleCount: 1, Usage: usageDefault, BindFlags: bindRenderTarget}
			if hr := call(vdev.dev, devCreateTexture2D, uintptr(unsafe.Pointer(&odesc)), 0, uintptr(unsafe.Pointer(&outTex))); failed(hr) {
				vdev.ctxMu.Unlock()
				t.Fatalf("create outTex failed: 0x%x", hr)
			}
			if hr := call(vdev.dev, devCreateRenderTargetView, outTex, 0, uintptr(unsafe.Pointer(&outRTV))); failed(hr) {
				vdev.ctxMu.Unlock()
				t.Fatalf("create outRTV failed: 0x%x", hr)
			}
			v.runCASPass(vdev.ctx, v.upSRV, v.srcSRV, outRTV, tc.w, tc.h, v.upTexW, v.upTexH, v.srcTexW, v.srcTexH, outW, outH, SuperResMedium, false)

			sdesc := texture2DDesc{Width: uint32(outW), Height: uint32(outH), MipLevels: 1, ArraySize: 1, Format: formatBGRA, SampleCount: 1, Usage: usageStaging, CPUAccessFlags: cpuAccessRead}
			if hr := call(vdev.dev, devCreateTexture2D, uintptr(unsafe.Pointer(&sdesc)), 0, uintptr(unsafe.Pointer(&stgTex))); failed(hr) {
				vdev.ctxMu.Unlock()
				t.Fatalf("create stgTex failed: 0x%x", hr)
			}
			call(vdev.ctx, ctxCopyResource, stgTex, outTex)

			var mapped struct {
				data       uintptr
				rowPitch   uint32
				depthPitch uint32
			}
			if hr := call(vdev.ctx, ctxMap, stgTex, 0, 1, 0, uintptr(unsafe.Pointer(&mapped))); failed(hr) {
				vdev.ctxMu.Unlock()
				t.Fatalf("map stgTex failed: 0x%x", hr)
			}
			data := unsafe.Slice((*byte)(cptr(mapped.data)), int(mapped.rowPitch)*outH)

			// For a pure vertical stripe pattern, every row must match the middle row
			// (diagonal row-stride shear would shift stripes horizontally on every row!).
			midY := outH / 2
			maxRowDiff := 0
			for _, y := range []int{outH / 8, outH / 4, outH * 3 / 4, outH - 4} {
				for x := 32; x < outW-32; x += 16 {
					a := int(data[midY*int(mapped.rowPitch)+x*4])
					b := int(data[y*int(mapped.rowPitch)+x*4])
					d := a - b
					if d < 0 {
						d = -d
					}
					if d > maxRowDiff {
						maxRowDiff = d
					}
				}
			}
			// Check bottom-most row isn't black-padded bleed (bright stripe should stay >= 120).
			bottomMax := byte(0)
			for x := 32; x < outW-32; x += 8 {
				if px := data[(outH-2)*int(mapped.rowPitch)+x*4]; px > bottomMax {
					bottomMax = px
				}
			}
			call(vdev.ctx, ctxUnmap, stgTex, 0)
			vendor := v.vendorName
			vdev.ctxMu.Unlock()

			t.Logf("%s: vendor=%s src=%dx%d pad=%dx%d up=%dx%d out=%dx%d maxRowDiff=%d bottomMax=%d",
				tc.name, vendor, tc.w, tc.h, v.srcTexW, v.srcTexH, v.upTexW, v.upTexH, outW, outH, maxRowDiff, bottomMax)
			if maxRowDiff > 12 {
				t.Fatalf("%s DIAGONAL SHEAR DETECTED: maxRowDiff=%d (vendor=%s)", tc.name, maxRowDiff, vendor)
			}
			if bottomMax < 120 {
				t.Fatalf("%s BLACK BORDER BLEED DETECTED: bottomMax=%d", tc.name, bottomMax)
			}
		})
	}
}
