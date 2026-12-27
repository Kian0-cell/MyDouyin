//go:build windows && (amd64 || arm64)

package ocr

import (
	"errors"
	"fmt"
	"image"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

// Native Windows 10/11 WinRT OCR engine (Windows.Media.Ocr.OcrEngine).
// Zero AI models, zero Python/FFmpeg dependencies, 100% offline & free.

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	combase = syscall.NewLazyDLL("combase.dll")
	ole32   = syscall.NewLazyDLL("ole32.dll")

	procRoInitialize           = combase.NewProc("RoInitialize")
	procRoGetActivationFactory = combase.NewProc("RoGetActivationFactory")
	procWindowsCreateString    = combase.NewProc("WindowsCreateString")
	procWindowsDeleteString    = combase.NewProc("WindowsDeleteString")
	procWindowsGetStringRawBuf = combase.NewProc("WindowsGetStringRawBuffer")
	procCoInitializeEx         = ole32.NewProc("CoInitializeEx")

	// WinRT Interface IIDs (Windows SDK windows.media.ocr.h / windows.graphics.imaging.h / windows.storage.streams.h)
	iidIOcrEngineStatics     = guid{0x5bffa85a, 0x3384, 0x3540, [8]byte{0x99, 0x40, 0x69, 0x91, 0x20, 0xd4, 0x28, 0xa8}}
	iidISoftwareBitmapStatic = guid{0xdf0385db, 0x672f, 0x4a9d, [8]byte{0x80, 0x6e, 0xc2, 0x44, 0x2f, 0x34, 0x3e, 0x86}}
	iidIBufferFactory        = guid{0x71af914d, 0xc10f, 0x484b, [8]byte{0xbc, 0x50, 0x14, 0xbc, 0x62, 0x3b, 0x3a, 0x27}}
	iidIBufferByteAccess     = guid{0x905a0fef, 0xbc53, 0x11df, [8]byte{0x8c, 0x49, 0x00, 0x1e, 0x4f, 0xc6, 0x86, 0xda}}
	iidIAsyncInfo            = guid{0x00000036, 0x0000, 0x0000, [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIClosable             = guid{0x30d5a829, 0x7fa4, 0x4026, [8]byte{0x83, 0xbb, 0xd7, 0x5b, 0xae, 0x4e, 0xa9, 0x9e}}
)

const (
	roInitMultithreaded = 1
	bitmapPixelRgba8    = 30

	// Vtable indices
	vtQueryInterface = 0
	vtRelease        = 2

	vtBufferFactoryCreate   = 6
	vtBufferPutLength       = 8
	vtBufferByteAccessBuf   = 3 // inherits IUnknown only
	vtSoftBmpCreateFromBuf  = 9
	vtOcrTryCreateUserProf  = 10
	vtOcrRecognizeAsync     = 6
	vtOcrResultGetText      = 8
	vtAsyncInfoGetStatus    = 7
	vtAsyncInfoGetErrorCode = 8
	vtAsyncOpGetResults     = 8
	vtClosableClose         = 6
)

func failedHR(hr uintptr) bool { return int32(hr) < 0 }

func comCall(obj uintptr, idx uintptr, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + idx*unsafe.Sizeof(uintptr(0))))
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, obj)
	all = append(all, args...)
	r, _, _ := syscall.SyscallN(fn, all...)
	return r
}

func releaseCOM(obj uintptr) {
	if obj != 0 {
		comCall(obj, vtRelease)
	}
}

func closeCOM(obj uintptr) {
	if obj == 0 {
		return
	}
	var closable uintptr
	if !failedHR(comCall(obj, vtQueryInterface, uintptr(unsafe.Pointer(&iidIClosable)), uintptr(unsafe.Pointer(&closable)))) && closable != 0 {
		comCall(closable, vtClosableClose)
		releaseCOM(closable)
	}
}

func queryCOM(obj uintptr, iid *guid) uintptr {
	if obj == 0 {
		return 0
	}
	var out uintptr
	if failedHR(comCall(obj, vtQueryInterface, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))) {
		return 0
	}
	return out
}

func makeHString(s string) uintptr {
	u := utf16.Encode([]rune(s))
	if len(u) == 0 {
		return 0
	}
	var h uintptr
	if r, _, _ := procWindowsCreateString.Call(uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)), uintptr(unsafe.Pointer(&h))); failedHR(r) {
		return 0
	}
	return h
}

func freeHString(h uintptr) {
	if h != 0 {
		procWindowsDeleteString.Call(h)
	}
}

func readHString(h uintptr) string {
	if h == 0 {
		return ""
	}
	var n uint32
	ptr, _, _ := procWindowsGetStringRawBuf.Call(h, uintptr(unsafe.Pointer(&n)))
	if ptr == 0 || n == 0 {
		return ""
	}
	u := unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), n)
	return string(utf16.Decode(u))
}

func getFactory(className string, iid *guid) (uintptr, error) {
	h := makeHString(className)
	defer freeHString(h)
	var f uintptr
	hr, _, _ := procRoGetActivationFactory.Call(h, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&f)))
	if failedHR(hr) || f == 0 {
		return 0, fmt.Errorf("RoGetActivationFactory(%s) failed: 0x%08x", className, uint32(hr))
	}
	return f, nil
}

// Engine wraps a thread-safe Windows WinRT OcrEngine running on a dedicated MTA worker.
type Engine struct {
	mu      sync.Mutex
	closed  bool
	reqCh   chan ocrReq
	readyCh chan error
}

type ocrReq struct {
	img  *image.RGBA
	resp chan ocrResp
}

type ocrResp struct {
	text string
	err  error
}

var (
	sharedOnce   sync.Once
	sharedEngine *Engine
	sharedErr    error
)

// Available reports whether zero-AI native OS OCR is supported on this host.
func Available() bool { return true }

// Default returns the process-wide native Windows WinRT OCR engine.
func Default() (*Engine, error) {
	sharedOnce.Do(func() {
		sharedEngine, sharedErr = newEngine()
	})
	return sharedEngine, sharedErr
}

func newEngine() (*Engine, error) {
	e := &Engine{
		reqCh:   make(chan ocrReq, 2),
		readyCh: make(chan error, 1),
	}
	go e.worker()
	if err := <-e.readyCh; err != nil {
		return nil, err
	}
	return e, nil
}

func (e *Engine) worker() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// Initialize WinRT MTA on this dedicated background thread.
	procRoInitialize.Call(roInitMultithreaded)

	ocrStatics, err := getFactory("Windows.Media.Ocr.OcrEngine", &iidIOcrEngineStatics)
	if err != nil {
		e.readyCh <- err
		return
	}
	defer releaseCOM(ocrStatics)

	var engine uintptr
	hr := comCall(ocrStatics, vtOcrTryCreateUserProf, uintptr(unsafe.Pointer(&engine)))
	if failedHR(hr) || engine == 0 {
		e.readyCh <- fmt.Errorf("Windows OCR 初始化失败 (0x%08x)：请确认系统已安装语言包", uint32(hr))
		return
	}
	defer releaseCOM(engine)

	bufFactory, err := getFactory("Windows.Storage.Streams.Buffer", &iidIBufferFactory)
	if err != nil {
		e.readyCh <- err
		return
	}
	defer releaseCOM(bufFactory)

	sbStatics, err := getFactory("Windows.Graphics.Imaging.SoftwareBitmap", &iidISoftwareBitmapStatic)
	if err != nil {
		e.readyCh <- err
		return
	}
	defer releaseCOM(sbStatics)

	e.readyCh <- nil

	for req := range e.reqCh {
		txt, rErr := recognizeOnThread(engine, bufFactory, sbStatics, req.img)
		req.resp <- ocrResp{text: txt, err: rErr}
	}
}

func recognizeOnThread(engine, bufFactory, sbStatics uintptr, img *image.RGBA) (string, error) {
	if img == nil {
		return "", errors.New("nil image")
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return "", errors.New("empty image")
	}
	byteLen := uint32(w * h * 4)

	var ibuf uintptr
	if hr := comCall(bufFactory, vtBufferFactoryCreate, uintptr(byteLen), uintptr(unsafe.Pointer(&ibuf))); failedHR(hr) || ibuf == 0 {
		return "", fmt.Errorf("Buffer.Create failed: 0x%08x", uint32(hr))
	}
	defer releaseCOM(ibuf)

	if hr := comCall(ibuf, vtBufferPutLength, uintptr(byteLen)); failedHR(hr) {
		return "", fmt.Errorf("Buffer.put_Length failed: 0x%08x", uint32(hr))
	}

	byteAccess := queryCOM(ibuf, &iidIBufferByteAccess)
	if byteAccess == 0 {
		return "", errors.New("QueryInterface(IBufferByteAccess) failed")
	}
	defer releaseCOM(byteAccess)

	var dstPtr uintptr
	if hr := comCall(byteAccess, vtBufferByteAccessBuf, uintptr(unsafe.Pointer(&dstPtr))); failedHR(hr) || dstPtr == 0 {
		return "", fmt.Errorf("IBufferByteAccess.Buffer failed: 0x%08x", uint32(hr))
	}
	dst := unsafe.Slice((*byte)(unsafe.Pointer(dstPtr)), int(byteLen))
	if img.Stride == w*4 {
		copy(dst, img.Pix[:byteLen])
	} else {
		for y := 0; y < h; y++ {
			copy(dst[y*w*4:(y+1)*w*4], img.Pix[y*img.Stride:y*img.Stride+w*4])
		}
	}

	var sbmp uintptr
	if hr := comCall(sbStatics, vtSoftBmpCreateFromBuf, ibuf, bitmapPixelRgba8, uintptr(w), uintptr(h), uintptr(unsafe.Pointer(&sbmp))); failedHR(hr) || sbmp == 0 {
		return "", fmt.Errorf("SoftwareBitmap.CreateCopyFromBuffer failed: 0x%08x", uint32(hr))
	}
	defer func() {
		closeCOM(sbmp)
		releaseCOM(sbmp)
	}()

	var asyncOp uintptr
	if hr := comCall(engine, vtOcrRecognizeAsync, sbmp, uintptr(unsafe.Pointer(&asyncOp))); failedHR(hr) || asyncOp == 0 {
		return "", fmt.Errorf("OcrEngine.RecognizeAsync failed: 0x%08x", uint32(hr))
	}
	defer releaseCOM(asyncOp)

	asyncInfo := queryCOM(asyncOp, &iidIAsyncInfo)
	if asyncInfo == 0 {
		return "", errors.New("QueryInterface(IAsyncInfo) failed")
	}
	defer releaseCOM(asyncInfo)

	deadline := time.Now().Add(3 * time.Second)
	for {
		var status uint32
		if hr := comCall(asyncInfo, vtAsyncInfoGetStatus, uintptr(unsafe.Pointer(&status))); failedHR(hr) {
			return "", fmt.Errorf("IAsyncInfo.Status failed: 0x%08x", uint32(hr))
		}
		if status == 1 { // Completed
			break
		}
		if status == 2 || status == 3 { // Canceled / Error
			var errHR int32
			comCall(asyncInfo, vtAsyncInfoGetErrorCode, uintptr(unsafe.Pointer(&errHR)))
			return "", fmt.Errorf("OCR async failed status=%d hr=0x%08x", status, uint32(errHR))
		}
		if time.Now().After(deadline) {
			return "", errors.New("OCR timeout")
		}
		time.Sleep(2 * time.Millisecond)
	}

	var ocrRes uintptr
	if hr := comCall(asyncOp, vtAsyncOpGetResults, uintptr(unsafe.Pointer(&ocrRes))); failedHR(hr) || ocrRes == 0 {
		return "", fmt.Errorf("OcrAsync.GetResults failed: 0x%08x", uint32(hr))
	}
	defer releaseCOM(ocrRes)

	var textHStr uintptr
	if hr := comCall(ocrRes, vtOcrResultGetText, uintptr(unsafe.Pointer(&textHStr))); failedHR(hr) {
		return "", fmt.Errorf("OcrResult.get_Text failed: 0x%08x", uint32(hr))
	}
	defer freeHString(textHStr)

	return CleanSubtitleText(readHString(textHStr)), nil
}

// RecognizeRGBA runs native Windows WinRT OCR on an RGBA image and returns cleaned text.
func (e *Engine) RecognizeRGBA(img *image.RGBA) (string, error) {
	if e == nil || img == nil {
		return "", errors.New("ocr engine unavailable")
	}
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return "", errors.New("ocr engine closed")
	}
	resp := make(chan ocrResp, 1)
	e.reqCh <- ocrReq{img: img, resp: resp}
	out := <-resp
	return out.text, out.err
}
