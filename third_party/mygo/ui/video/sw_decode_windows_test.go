//go:build windows && (amd64 || arm64)

package video

import (
	"runtime"
	"testing"
	"unsafe"
)

// TestWICBitmapCreationAndLock verifies WIC COM factory/bitmap/lock vtable
// calls on this Windows host so software MFT fallback works reliably.
func TestWICBitmapCreationAndLock(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	procCoInitializeEx.Call(0, 2)

	e := &mfEngine{}
	defer func() {
		free(&e.wicBmp)
		free(&e.wicFactory)
	}()
	if !e.ensureWICBitmap(1920, 818) {
		t.Fatal("ensureWICBitmap(1920, 818) failed")
	}
	var lock uintptr
	lr := wicRect{X: 0, Y: 0, Width: 1920, Height: 818}
	if hr := call(e.wicBmp, wicBitmapLock, uintptr(unsafe.Pointer(&lr)), wicBitmapLockRead, uintptr(unsafe.Pointer(&lock))); failed(hr) || lock == 0 {
		t.Fatalf("IWICBitmap::Lock failed: 0x%x", hr)
	}
	defer free(&lock)
	var stride, bufSize uint32
	var ptr uintptr
	if hr := call(lock, wicLockGetStride, uintptr(unsafe.Pointer(&stride))); failed(hr) || stride != 1920*4 {
		t.Fatalf("IWICBitmapLock::GetStride = %d (hr=0x%x), want %d", stride, hr, 1920*4)
	}
	if hr := call(lock, wicLockGetDataPointer, uintptr(unsafe.Pointer(&bufSize)), uintptr(unsafe.Pointer(&ptr))); failed(hr) || ptr == 0 || bufSize < 1920*818*4 {
		t.Fatalf("IWICBitmapLock::GetDataPointer = (ptr=0x%x, size=%d, hr=0x%x)", ptr, bufSize, hr)
	}
}
