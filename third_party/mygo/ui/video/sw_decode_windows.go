//go:build windows && (amd64 || arm64)

package video

import (
	"fmt"
	"log"
	"runtime"
	"unsafe"

	"github.com/egoist/mygo/internal/media"
)

// Windows Imaging Component (WIC) COM GUIDs & vtable indices (wincodec.h)
// plus Media Foundation high-performance playback attributes (mfmediaengine.h).
var (
	clsidWICImagingFactory            = guid{0xcacaf262, 0x9370, 0x4615, [8]byte{0xa1, 0x3b, 0x9f, 0x55, 0x39, 0xda, 0x4c, 0x0a}}
	iidIWICImagingFactory             = guid{0xec5ec8a9, 0xc395, 0x4314, [8]byte{0x9c, 0x77, 0x54, 0xd7, 0xa9, 0x35, 0xff, 0x70}}
	guidWICPixelFormat32BGRA          = guid{0x6fddc324, 0x4e03, 0x4bfe, [8]byte{0xb1, 0x85, 0x3d, 0x77, 0x76, 0x8d, 0xc9, 0x0f}}
	mfMediaEngineAudioCategory        = guid{0xc8d4c51d, 0x350e, 0x41f2, [8]byte{0xba, 0x46, 0xfa, 0xeb, 0xbb, 0x08, 0x57, 0xf6}}
	mfMediaEngineAudioEndpointRole    = guid{0xd2cb93d1, 0x116a, 0x44f2, [8]byte{0x93, 0x85, 0xf7, 0xd0, 0xfd, 0xa2, 0xfb, 0x46}}
	mfMediaEngineStreamContainsAlpha  = guid{0x5cbfaf44, 0xd2b2, 0x4cfb, [8]byte{0x80, 0xa7, 0xd4, 0x29, 0xc7, 0x4c, 0x78, 0x9d}}
	mfMediaEngineContinueOnCodecError = guid{0xdbcdb7f9, 0x48e4, 0x4295, [8]byte{0xb7, 0x0d, 0xd5, 0x18, 0x23, 0x4e, 0xeb, 0x38}}
	iidIDXGIDevice                    = guid{0x54ec77fa, 0x1377, 0x44e6, [8]byte{0x8c, 0x32, 0x88, 0xfd, 0x5f, 0x44, 0xc8, 0x4c}}
	iidIDXGIDevice1                   = guid{0x77db970f, 0x6276, 0x48ba, [8]byte{0xba, 0x28, 0x07, 0x01, 0x43, 0xb4, 0x39, 0x2c}}
)

const (
	dxgiDeviceSetGPUThreadPriority = 10
	dxgiDevice1SetMaxFrameLatency  = 12
)

// boostDXGIVideoDevice raises the WDDM GPU scheduling priority for video
// decode/VSR (+2) and caps DXGI frame latency to 2 frames so high-fps 2K/4K
// playback maintains tight frame pacing under load.
func boostDXGIVideoDevice(dev uintptr) {
	if dev == 0 {
		return
	}
	var dxgiDev uintptr
	if !failed(call(dev, comQueryInterface, uintptr(unsafe.Pointer(&iidIDXGIDevice)), uintptr(unsafe.Pointer(&dxgiDev)))) && dxgiDev != 0 {
		call(dxgiDev, dxgiDeviceSetGPUThreadPriority, 2)
		free(&dxgiDev)
	}
	var dxgiDev1 uintptr
	if !failed(call(dev, comQueryInterface, uintptr(unsafe.Pointer(&iidIDXGIDevice1)), uintptr(unsafe.Pointer(&dxgiDev1)))) && dxgiDev1 != 0 {
		call(dxgiDev1, dxgiDevice1SetMaxFrameLatency, 2)
		free(&dxgiDev1)
	}
}

const (
	wicFactoryCreateBitmap = 17
	wicBitmapLock          = 8
	wicLockGetStride       = 4
	wicLockGetDataPointer  = 5

	wicBitmapCacheOnDemand = 1
	wicBitmapLockRead      = 1
)

type wicRect struct {
	X, Y, Width, Height int32
}

type d3dBox struct {
	Left, Top, Front, Right, Bottom, Back uint32
}

func (e *mfEngine) ensureWICBitmap(w, h int) bool {
	if e.wicBmp != 0 && e.wicW == w && e.wicH == h {
		return true
	}
	free(&e.wicBmp)
	e.wicW, e.wicH = 0, 0
	if e.wicFactory == 0 {
		const clsctxInprocServer = 1
		hr, _, _ := procCoCreateInstance.Call(
			uintptr(unsafe.Pointer(&clsidWICImagingFactory)),
			0,
			clsctxInprocServer,
			uintptr(unsafe.Pointer(&iidIWICImagingFactory)),
			uintptr(unsafe.Pointer(&e.wicFactory)),
		)
		if failed(hr) || e.wicFactory == 0 {
			return false
		}
	}
	hr := call(
		e.wicFactory,
		wicFactoryCreateBitmap,
		uintptr(uint32(w)),
		uintptr(uint32(h)),
		uintptr(unsafe.Pointer(&guidWICPixelFormat32BGRA)),
		wicBitmapCacheOnDemand,
		uintptr(unsafe.Pointer(&e.wicBmp)),
	)
	if failed(hr) || e.wicBmp == 0 {
		e.wicBmp = 0
		return false
	}
	e.wicW, e.wicH = w, h
	return true
}

// transferToD3DTexture transfers the current video frame from Media Foundation
// into dstTex (at [0..w, 0..h]). In normal DXVA mode it calls TransferVideoFrame
// directly on dstTex; in software-decode mode (automatically used for non-8-aligned
// videos whose DXVA NV12 Y-plane stride shears on Windows) it transfers into an
// IWICBitmap and uploads the clean BGRA pixels to dstTex via UpdateSubresource.
func (e *mfEngine) transferToD3DTexture(dstTex uintptr, w, h, texW, texH int) bool {
	rect := [4]int32{0, 0, int32(w), int32(h)}
	border := uint32(0xff000000)
	if !e.swDecode {
		return !failed(call(e.engine, engineTransferVideoFrame, dstTex, 0, uintptr(unsafe.Pointer(&rect)), uintptr(unsafe.Pointer(&border))))
	}
	if !e.ensureWICBitmap(w, h) {
		return false
	}
	if failed(call(e.engine, engineTransferVideoFrame, e.wicBmp, 0, uintptr(unsafe.Pointer(&rect)), uintptr(unsafe.Pointer(&border)))) {
		return false
	}
	var lock uintptr
	lr := wicRect{X: 0, Y: 0, Width: int32(w), Height: int32(h)}
	if failed(call(e.wicBmp, wicBitmapLock, uintptr(unsafe.Pointer(&lr)), wicBitmapLockRead, uintptr(unsafe.Pointer(&lock)))) || lock == 0 {
		return false
	}
	defer free(&lock)
	var stride, bufSize uint32
	var ptr uintptr
	if failed(call(lock, wicLockGetStride, uintptr(unsafe.Pointer(&stride)))) ||
		failed(call(lock, wicLockGetDataPointer, uintptr(unsafe.Pointer(&bufSize)), uintptr(unsafe.Pointer(&ptr)))) ||
		ptr == 0 || stride == 0 {
		return false
	}
	if texW == w && texH == h {
		call(e.vdev.ctx, ctxUpdateSubresource, dstTex, 0, 0, ptr, uintptr(stride), 0)
	} else {
		box := d3dBox{Left: 0, Top: 0, Front: 0, Right: uint32(w), Bottom: uint32(h), Back: 1}
		call(e.vdev.ctx, ctxUpdateSubresource, dstTex, 0, uintptr(unsafe.Pointer(&box)), ptr, uintptr(stride), 0)
	}
	return true
}

// switchToSWDecode recreates the IMFMediaEngine WITHOUT MF_MEDIA_ENGINE_DXGI_MANAGER
// so Media Foundation uses its built-in CPU H.264/HEVC MFT decoder instead of DXVA.
// This eliminates the Windows/NVIDIA DXVA NV12 Y-plane diagonal stride shear bug on
// non-8-aligned video dimensions (e.g. 1918x1080, 1920x818, 2340x1080).
func (e *mfEngine) switchToSWDecode(w, h int) bool {
	if e.swDecode || e.swTried || e.src.empty() {
		return false
	}
	e.swTried = true

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	procCoInitializeEx.Call(0, 2)

	e.mu.Lock()
	closed := e.closed
	curEng := e.engine
	e.mu.Unlock()
	if closed || curEng == 0 {
		return false
	}
	curTime := callGetDouble(curEng, engineGetCurrentTime)

	newEng, newEx, err := e.buildEngineInstance(e.src, true)
	if err != nil {
		log.Printf("mygo: software decode fallback failed for %dx%d: %v", w, h, err)
		return false
	}

	e.life.Lock()
	e.tickMu.Lock()
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		e.tickMu.Unlock()
		e.life.Unlock()
		call(newEng, engineShutdown)
		free(&newEx)
		free(&newEng)
		return false
	}
	// Read the latest playback state AFTER swapping so any Play()/SetRate()/SetVolume()
	// call that raced with buildEngineInstance is never lost on the new engine.
	playing, rate, vol, muted, wake := e.playing, e.rate, e.vol, e.muted, e.wake
	oldEng, oldEx := e.engine, e.ex
	e.engine, e.ex = newEng, newEx
	e.swDecode = true
	e.pictured = false
	e.lastPTS = 0
	e.lastPresentedPTS = 0
	e.state = media.Loading
	e.loaded = false
	e.mu.Unlock()
	e.tickMu.Unlock()
	e.life.Unlock()

	if oldEng != 0 {
		call(oldEng, engineShutdown)
	}
	free(&oldEx)
	free(&oldEng)

	callSetDouble(e.engine, engineSetVolume, vol)
	call(e.engine, engineSetMuted, boolArg(muted))
	if rate > 0 {
		callSetDouble(e.engine, engineSetDefaultRate, rate)
		callSetDouble(e.engine, engineSetPlaybackRate, rate)
	}
	if curTime > 0.05 {
		callSetDouble(e.engine, engineSetCurrentTime, curTime)
	}
	if playing {
		call(e.engine, enginePlay)
	}
	if wake != nil {
		wake()
	}
	log.Printf("mygo: non-8-aligned video %dx%d detected; switched to software MFT decode (WIC) to avoid DXVA NV12 stride shear", w, h)
	return true
}

func (s source) empty() bool {
	return s.url == "" && s.path == "" && len(s.data) == 0
}

func (e *mfEngine) buildEngineInstance(s source, swDecode bool) (engine, ex uintptr, err error) {
	var attrs, factory uintptr
	if hr, _, _ := procMFCreateAttributes.Call(uintptr(unsafe.Pointer(&attrs)), 8); failed(hr) {
		return 0, 0, fmt.Errorf("video: MFCreateAttributes: %#x", uint32(hr))
	}
	defer free(&attrs)
	call(attrs, attrSetUnknown, uintptr(unsafe.Pointer(&mfMediaEngineCallback)), e.notify)
	if !swDecode {
		call(attrs, attrSetUnknown, uintptr(unsafe.Pointer(&mfMediaEngineDXGIManager)), e.vdev.manager)
	}
	const (
		formatB8G8R8A8Unorm    = 87
		audioCategoryMedia     = 11 // AudioCategory_Media -> MMCSS high-precision multimedia scheduling
		eMultimediaRole        = 1  // ERole::eMultimedia
		mfMediaEnginePreloadAuto = 3 // MF_MEDIA_ENGINE_PRELOAD_AUTOMATIC -> pre-buffer & pre-decode opening GOP
	)
	call(attrs, attrSetUINT32, uintptr(unsafe.Pointer(&mfMediaEngineVideoOutputFormat)), formatB8G8R8A8Unorm)
	call(attrs, attrSetUINT32, uintptr(unsafe.Pointer(&mfMediaEngineAudioCategory)), audioCategoryMedia)
	call(attrs, attrSetUINT32, uintptr(unsafe.Pointer(&mfMediaEngineAudioEndpointRole)), eMultimediaRole)
	call(attrs, attrSetUINT32, uintptr(unsafe.Pointer(&mfMediaEngineStreamContainsAlpha)), 0)
	call(attrs, attrSetUINT32, uintptr(unsafe.Pointer(&mfMediaEngineContinueOnCodecError)), 1)
	if s.data == nil && s.path == "" && isLoopback(s.url) {
		if store := directResolverStore(); store != 0 {
			call(attrs, attrSetUnknown, uintptr(unsafe.Pointer(&mfMediaEngineSourceResolverConfigStore)), store)
			free(&store)
		}
	}
	const clsctxInprocServer = 1
	if hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidMFMediaEngineClassFactory)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIMFMediaEngineClassFactory)), uintptr(unsafe.Pointer(&factory))); failed(hr) {
		return 0, 0, fmt.Errorf("%w: no media engine: %#x", ErrUnsupported, uint32(hr))
	}
	defer free(&factory)
	if hr := call(factory, factoryCreateInstance, 0, attrs, uintptr(unsafe.Pointer(&engine))); failed(hr) || engine == 0 {
		return 0, 0, fmt.Errorf("video: IMFMediaEngineClassFactory.CreateInstance: %#x", uint32(hr))
	}
	call(engine, engineSetPreload, mfMediaEnginePreloadAuto)
	call(engine, comQueryInterface, uintptr(unsafe.Pointer(&iidIMFMediaEngineEx)), uintptr(unsafe.Pointer(&ex)))

	// Bind source on a temporary receiver so live e.engine/e.ex are never mutated
	// without holding e.mu while Close()/tick() may run concurrently.
	tmp := &mfEngine{engine: engine, ex: ex}
	var srcErr error
	if s.data != nil {
		srcErr = tmp.setData(s.data)
	} else if rs := openRangeStream(s.url); rs != nil {
		srcErr = tmp.setStream(rs, s.url)
	} else {
		src := s.url
		if s.path != "" {
			src = s.path
		}
		u := bstr(src)
		hr := call(engine, engineSetSource, u)
		procSysFreeString.Call(u)
		if failed(hr) {
			srcErr = fmt.Errorf("video: cannot open %s: %#x", s.url, uint32(hr))
		}
	}
	if srcErr != nil {
		call(engine, engineShutdown)
		free(&ex)
		free(&engine)
		return 0, 0, srcErr
	}
	return engine, ex, nil
}
