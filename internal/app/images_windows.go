//go:build windows

package app

import (
	"errors"
	"fmt"
	"image"
	"runtime"
	"syscall"
	"unsafe"
)

type wicGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	wicOle32            = syscall.NewLazyDLL("ole32.dll")
	wicCoInitializeEx   = wicOle32.NewProc("CoInitializeEx")
	wicCoUninitialize   = wicOle32.NewProc("CoUninitialize")
	wicCoCreateInstance = wicOle32.NewProc("CoCreateInstance")

	clsidWICImagingFactory = wicGUID{0xcacaf262, 0x9370, 0x4615, [8]byte{0xa1, 0x3b, 0x9f, 0x55, 0x39, 0xda, 0x4c, 0x0a}}
	iidWICImagingFactory   = wicGUID{0xec5ec8a9, 0xc395, 0x4314, [8]byte{0x9c, 0x77, 0x54, 0xd7, 0xa9, 0x35, 0xff, 0x70}}
	guidWICPixel32bppPRGBA = wicGUID{0x3cc4a650, 0xa527, 0x4d37, [8]byte{0xa9, 0x16, 0x31, 0x42, 0xc7, 0xeb, 0xed, 0xba}}
)

const (
	wicCOINITMultithreaded  = 0x0
	wicCLSCTXInprocServer   = 0x1
	wicDecodeMetadataDemand = 0x0
	wicInterpolationFant    = 0x3
	wicDitherTypeNone       = 0x0
	wicPaletteTypeCustom    = 0x0

	wicVTRelease = 2

	// IWICImagingFactory vtable slots
	wicFactoryCreateDecoderFromStream = 4
	wicFactoryCreateFormatConverter   = 10
	wicFactoryCreateBitmapScaler      = 11
	wicFactoryCreateStream            = 14

	// IWICStream vtable slots (inherits IStream -> ISequentialStream -> IUnknown)
	wicStreamInitializeFromMemory = 16

	// IWICBitmapDecoder vtable slots
	wicDecoderGetFrame = 13

	// IWICBitmapSource vtable slots
	wicSourceGetSize    = 3
	wicSourceCopyPixels = 7

	// IWICBitmapScaler & IWICFormatConverter vtable slots
	wicScalerInitialize    = 8
	wicConverterInitialize = 8
)

func wicCPtr(addr uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&addr))
}

//go:uintptrescapes
func wicCall(obj uintptr, slot uintptr, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(wicCPtr(obj))
	fn := *(*uintptr)(unsafe.Add(wicCPtr(vtbl), slot*unsafe.Sizeof(uintptr(0))))
	var call [8]uintptr
	call[0] = obj
	copy(call[1:], args)
	hr, _, _ := syscall.SyscallN(fn, call[:1+len(args)]...)
	return hr
}

func wicRelease(p *uintptr) {
	if *p != 0 {
		wicCall(*p, wicVTRelease)
		*p = 0
	}
}

func wicOK(hr uintptr) bool {
	return int32(hr) >= 0
}

// decodeDownscaledNative decodes and scales an image to fit within maxEdge
// using Windows Imaging Component (WIC) in native C++/SIMD without allocating
// a full-resolution Go image on the heap.
func decodeDownscaledNative(data []byte, maxEdge int) (*image.RGBA, error) {
	if len(data) == 0 || maxEdge <= 0 {
		return nil, errors.New("wic: invalid input")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := wicCoInitializeEx.Call(0, wicCOINITMultithreaded)
	if wicOK(hr) {
		defer wicCoUninitialize.Call()
	} else if uint32(hr) != 0x80010106 { // RPC_E_CHANGED_MODE means COM is already initialized on this thread
		return nil, fmt.Errorf("wic: CoInitializeEx 0x%x", uint32(hr))
	}

	var factory uintptr
	hr, _, _ = wicCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidWICImagingFactory)),
		0,
		wicCLSCTXInprocServer,
		uintptr(unsafe.Pointer(&iidWICImagingFactory)),
		uintptr(unsafe.Pointer(&factory)),
	)
	if !wicOK(hr) || factory == 0 {
		return nil, fmt.Errorf("wic: CoCreateInstance 0x%x", uint32(hr))
	}
	defer wicRelease(&factory)

	var stream uintptr
	if hr = wicCall(factory, wicFactoryCreateStream, uintptr(unsafe.Pointer(&stream))); !wicOK(hr) || stream == 0 {
		return nil, fmt.Errorf("wic: CreateStream 0x%x", uint32(hr))
	}
	defer wicRelease(&stream)

	if hr = wicCall(stream, wicStreamInitializeFromMemory, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data))); !wicOK(hr) {
		return nil, fmt.Errorf("wic: InitializeFromMemory 0x%x", uint32(hr))
	}

	var decoder uintptr
	if hr = wicCall(factory, wicFactoryCreateDecoderFromStream, stream, 0, wicDecodeMetadataDemand, uintptr(unsafe.Pointer(&decoder))); !wicOK(hr) || decoder == 0 {
		return nil, fmt.Errorf("wic: CreateDecoderFromStream 0x%x", uint32(hr))
	}
	defer wicRelease(&decoder)

	var frame uintptr
	if hr = wicCall(decoder, wicDecoderGetFrame, 0, uintptr(unsafe.Pointer(&frame))); !wicOK(hr) || frame == 0 {
		return nil, fmt.Errorf("wic: GetFrame 0x%x", uint32(hr))
	}
	defer wicRelease(&frame)

	var srcW, srcH uint32
	if hr = wicCall(frame, wicSourceGetSize, uintptr(unsafe.Pointer(&srcW)), uintptr(unsafe.Pointer(&srcH))); !wicOK(hr) {
		return nil, fmt.Errorf("wic: GetSize 0x%x", uint32(hr))
	}
	if srcW == 0 || srcH == 0 || int64(srcW)*int64(srcH) > 16<<20 {
		return nil, fmt.Errorf("wic: invalid dimensions %dx%d", srcW, srcH)
	}

	dw, dh := int(srcW), int(srcH)
	if m := max(dw, dh); m > maxEdge {
		dw = max(1, dw*maxEdge/m)
		dh = max(1, dh*maxEdge/m)
	}

	src := frame
	var scaler uintptr
	if dw != int(srcW) || dh != int(srcH) {
		if hr = wicCall(factory, wicFactoryCreateBitmapScaler, uintptr(unsafe.Pointer(&scaler))); !wicOK(hr) || scaler == 0 {
			return nil, fmt.Errorf("wic: CreateBitmapScaler 0x%x", uint32(hr))
		}
		defer wicRelease(&scaler)
		if hr = wicCall(scaler, wicScalerInitialize, frame, uintptr(dw), uintptr(dh), wicInterpolationFant); !wicOK(hr) {
			return nil, fmt.Errorf("wic: Scaler.Initialize 0x%x", uint32(hr))
		}
		src = scaler
	}

	var conv uintptr
	if hr = wicCall(factory, wicFactoryCreateFormatConverter, uintptr(unsafe.Pointer(&conv))); !wicOK(hr) || conv == 0 {
		return nil, fmt.Errorf("wic: CreateFormatConverter 0x%x", uint32(hr))
	}
	defer wicRelease(&conv)

	if hr = wicCall(conv, wicConverterInitialize, src, uintptr(unsafe.Pointer(&guidWICPixel32bppPRGBA)), wicDitherTypeNone, 0, 0, wicPaletteTypeCustom); !wicOK(hr) {
		return nil, fmt.Errorf("wic: Converter.Initialize 0x%x", uint32(hr))
	}

	rgba := image.NewRGBA(image.Rect(0, 0, dw, dh))
	if hr = wicCall(conv, wicSourceCopyPixels, 0, uintptr(rgba.Stride), uintptr(len(rgba.Pix)), uintptr(unsafe.Pointer(&rgba.Pix[0]))); !wicOK(hr) {
		return nil, fmt.Errorf("wic: CopyPixels 0x%x", uint32(hr))
	}
	runtime.KeepAlive(data)
	return rgba, nil
}
