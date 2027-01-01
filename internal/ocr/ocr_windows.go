//go:build windows && (amd64 || arm64)

package ocr

import (
	"context"
	"errors"
	"fmt"
	"image"
	"runtime"
	"strings"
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

type winRect struct {
	X, Y, Width, Height float32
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

	// WinRT Interface IIDs (Windows SDK windows.media.ocr.h / windows.globalization.h / windows.graphics.imaging.h / windows.storage.streams.h)
	iidIOcrEngineStatics     = guid{0x5bffa85a, 0x3384, 0x3540, [8]byte{0x99, 0x40, 0x69, 0x91, 0x20, 0xd4, 0x28, 0xa8}}
	iidILanguageFactory      = guid{0x9b0252ac, 0x0c27, 0x44f8, [8]byte{0xb7, 0x92, 0x97, 0x93, 0xfb, 0x66, 0xc6, 0x3e}}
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

	vtLangFactoryCreate     = 6
	vtLangGetTag            = 6
	vtBufferFactoryCreate   = 6
	vtBufferPutLength       = 8
	vtBufferByteAccessBuf   = 3 // inherits IUnknown only
	vtSoftBmpCreateFromBuf  = 9
	vtOcrIsLangSupported    = 8
	vtOcrTryCreateFromLang  = 9
	vtOcrTryCreateUserProf  = 10
	vtOcrRecognizeAsync     = 6
	vtOcrGetRecognizerLang  = 7
	vtOcrResultGetLines     = 6
	vtOcrResultGetText      = 8
	vtVecViewGetAt          = 6
	vtVecViewGetSize        = 7
	vtOcrLineGetWords       = 6
	vtOcrLineGetText        = 7
	vtOcrWordGetBounding    = 6
	vtOcrWordGetText        = 7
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
	langTag string
	reqCh   chan ocrReq
	readyCh chan error
}

type ocrReq struct {
	img  *image.RGBA
	resp chan ocrResp
}

type ocrResp struct {
	text  string
	lines []Line
	err   error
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

// LanguageTag returns the active Windows OCR recognizer language tag (e.g. "zh-Hans-CN").
func (e *Engine) LanguageTag() string {
	if e == nil {
		return ""
	}
	return e.langTag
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

// createPreferredOcrEngine explicitly prefers zh-Hans-CN (which recognizes BOTH
// Chinese and English/numbers cleanly) instead of letting Windows silently pick
// en-US on bilingual systems (which turns Chinese hard subtitles into gibberish!).
func createPreferredOcrEngine(ocrStatics uintptr) (engine uintptr, langTag string) {
	if langFactory, err := getFactory("Windows.Globalization.Language", &iidILanguageFactory); err == nil && langFactory != 0 {
		defer releaseCOM(langFactory)
		preferred := []string{"zh-Hans-CN", "zh-Hans", "zh-Hant-TW", "zh-Hant-HK", "zh-Hant"}
		for _, tag := range preferred {
			hTag := makeHString(tag)
			var langObj uintptr
			hr := comCall(langFactory, vtLangFactoryCreate, hTag, uintptr(unsafe.Pointer(&langObj)))
			freeHString(hTag)
			if failedHR(hr) || langObj == 0 {
				continue
			}
			var supported byte
			if !failedHR(comCall(ocrStatics, vtOcrIsLangSupported, langObj, uintptr(unsafe.Pointer(&supported)))) && supported != 0 {
				var eng uintptr
				if !failedHR(comCall(ocrStatics, vtOcrTryCreateFromLang, langObj, uintptr(unsafe.Pointer(&eng)))) && eng != 0 {
					releaseCOM(langObj)
					return eng, tag
				}
			}
			releaseCOM(langObj)
		}
	}

	var eng uintptr
	if !failedHR(comCall(ocrStatics, vtOcrTryCreateUserProf, uintptr(unsafe.Pointer(&eng)))) && eng != 0 {
		var langObj uintptr
		if !failedHR(comCall(eng, vtOcrGetRecognizerLang, uintptr(unsafe.Pointer(&langObj)))) && langObj != 0 {
			var hTag uintptr
			if !failedHR(comCall(langObj, vtLangGetTag, uintptr(unsafe.Pointer(&hTag)))) && hTag != 0 {
				langTag = readHString(hTag)
				freeHString(hTag)
			}
			releaseCOM(langObj)
		}
		return eng, langTag
	}
	return 0, ""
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

	engine, tag := createPreferredOcrEngine(ocrStatics)
	if engine == 0 {
		e.readyCh <- errors.New("Windows OCR 初始化失败：请在 Windows 设置 → 时间和语言 → 语言中安装「中文（简体）」语言包")
		return
	}
	defer releaseCOM(engine)
	e.langTag = tag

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
		txt, lines, rErr := recognizeOnThread(engine, bufFactory, sbStatics, req.img)
		req.resp <- ocrResp{text: txt, lines: lines, err: rErr}
	}
}

func readOcrLines(ocrRes uintptr, imgW, imgH int) []Line {
	var linesVec uintptr
	if failedHR(comCall(ocrRes, vtOcrResultGetLines, uintptr(unsafe.Pointer(&linesVec)))) || linesVec == 0 {
		return nil
	}
	defer releaseCOM(linesVec)

	var lineCount uint32
	if failedHR(comCall(linesVec, vtVecViewGetSize, uintptr(unsafe.Pointer(&lineCount)))) || lineCount == 0 {
		return nil
	}
	out := make([]Line, 0, lineCount)
	fw, fh := float32(max(1, imgW)), float32(max(1, imgH))

	for i := uint32(0); i < lineCount; i++ {
		var lineObj uintptr
		if failedHR(comCall(linesVec, vtVecViewGetAt, uintptr(i), uintptr(unsafe.Pointer(&lineObj)))) || lineObj == 0 {
			continue
		}
		var textHStr uintptr
		var lineText string
		if !failedHR(comCall(lineObj, vtOcrLineGetText, uintptr(unsafe.Pointer(&textHStr)))) && textHStr != 0 {
			lineText = readHString(textHStr)
			freeHString(textHStr)
		}

		// Collect per-word geometry + text to prune floating edge reflection specks
		// (e.g. a bright floor dot read as "0" or "." far off the left/right edge of a subtitle).
		type ocrWord struct {
			text string
			rc   winRect
		}
		var words []ocrWord
		var wordsVec uintptr
		if !failedHR(comCall(lineObj, vtOcrLineGetWords, uintptr(unsafe.Pointer(&wordsVec)))) && wordsVec != 0 {
			var wc uint32
			if !failedHR(comCall(wordsVec, vtVecViewGetSize, uintptr(unsafe.Pointer(&wc)))) && wc > 0 {
				words = make([]ocrWord, 0, wc)
				for j := uint32(0); j < wc; j++ {
					var wordObj uintptr
					if failedHR(comCall(wordsVec, vtVecViewGetAt, uintptr(j), uintptr(unsafe.Pointer(&wordObj)))) || wordObj == 0 {
						continue
					}
					var rc winRect
					var wt string
					_ = comCall(wordObj, vtOcrWordGetBounding, uintptr(unsafe.Pointer(&rc)))
					var wHStr uintptr
					if !failedHR(comCall(wordObj, vtOcrWordGetText, uintptr(unsafe.Pointer(&wHStr)))) && wHStr != 0 {
						wt = strings.TrimSpace(readHString(wHStr))
						freeHString(wHStr)
					}
					releaseCOM(wordObj)
					if wt != "" {
						words = append(words, ocrWord{text: wt, rc: rc})
					}
				}
			}
			releaseCOM(wordsVec)
		}
		releaseCOM(lineObj)

		if len(words) >= 3 {
			// Compute median word height to spot tiny/detached edge specks.
			heights := make([]float32, len(words))
			for k, wd := range words {
				heights[k] = wd.rc.Height
			}
			// Simple insertion sort for small slice (typical subtitle has 4..20 words).
			for a := 1; a < len(heights); a++ {
				v := heights[a]
				b := a - 1
				for b >= 0 && heights[b] > v {
					heights[b+1] = heights[b]
					b--
				}
				heights[b+1] = v
			}
			medH := heights[len(heights)/2]
			isDetachedEdge := func(edge, neighbor ocrWord, isLeft bool) bool {
				if medH <= 0 {
					return false
				}
				var gap float32
				if isLeft {
					gap = neighbor.rc.X - (edge.rc.X + edge.rc.Width)
				} else {
					gap = edge.rc.X - (neighbor.rc.X + neighbor.rc.Width)
				}
				rLen := len([]rune(edge.text))
				tiny := edge.rc.Height < medH*0.65 && rLen <= 2
				farSpeck := gap > medH*1.25 && rLen <= 2
				return tiny || farSpeck
			}
			for len(words) >= 3 && isDetachedEdge(words[0], words[1], true) {
				words = words[1:]
			}
			for len(words) >= 3 && isDetachedEdge(words[len(words)-1], words[len(words)-2], false) {
				words = words[:len(words)-1]
			}
		}

		minX, minY := float32(1e9), float32(1e9)
		maxX, maxY := float32(0), float32(0)
		wordCount := len(words)
		if len(words) > 0 {
			parts := make([]string, 0, len(words))
			for _, wd := range words {
				parts = append(parts, wd.text)
				if wd.rc.Width > 0 && wd.rc.Height > 0 {
					if wd.rc.X < minX {
						minX = wd.rc.X
					}
					if wd.rc.Y < minY {
						minY = wd.rc.Y
					}
					if wd.rc.X+wd.rc.Width > maxX {
						maxX = wd.rc.X + wd.rc.Width
					}
					if wd.rc.Y+wd.rc.Height > maxY {
						maxY = wd.rc.Y + wd.rc.Height
					}
				}
			}
			lineText = strings.Join(parts, " ")
		}

		if lineText == "" {
			continue
		}
		ln := Line{
			Text:      lineText,
			WordCount: wordCount,
		}
		if maxX > minX && maxY > minY {
			ln.X = minX / fw
			ln.Y = minY / fh
			ln.W = (maxX - minX) / fw
			ln.H = (maxY - minY) / fh
			ln.PixelH = maxY - minY
		}
		out = append(out, ln)
	}
	return out
}

func recognizeOnThread(engine, bufFactory, sbStatics uintptr, img *image.RGBA) (string, []Line, error) {
	if img == nil {
		return "", nil, errors.New("nil image")
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return "", nil, errors.New("empty image")
	}
	byteLen := uint32(w * h * 4)

	var ibuf uintptr
	if hr := comCall(bufFactory, vtBufferFactoryCreate, uintptr(byteLen), uintptr(unsafe.Pointer(&ibuf))); failedHR(hr) || ibuf == 0 {
		return "", nil, fmt.Errorf("Buffer.Create failed: 0x%08x", uint32(hr))
	}
	defer releaseCOM(ibuf)

	if hr := comCall(ibuf, vtBufferPutLength, uintptr(byteLen)); failedHR(hr) {
		return "", nil, fmt.Errorf("Buffer.put_Length failed: 0x%08x", uint32(hr))
	}

	byteAccess := queryCOM(ibuf, &iidIBufferByteAccess)
	if byteAccess == 0 {
		return "", nil, errors.New("QueryInterface(IBufferByteAccess) failed")
	}
	defer releaseCOM(byteAccess)

	var dstPtr uintptr
	if hr := comCall(byteAccess, vtBufferByteAccessBuf, uintptr(unsafe.Pointer(&dstPtr))); failedHR(hr) || dstPtr == 0 {
		return "", nil, fmt.Errorf("IBufferByteAccess.Buffer failed: 0x%08x", uint32(hr))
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
		return "", nil, fmt.Errorf("SoftwareBitmap.CreateCopyFromBuffer failed: 0x%08x", uint32(hr))
	}
	defer func() {
		closeCOM(sbmp)
		releaseCOM(sbmp)
	}()

	var asyncOp uintptr
	if hr := comCall(engine, vtOcrRecognizeAsync, sbmp, uintptr(unsafe.Pointer(&asyncOp))); failedHR(hr) || asyncOp == 0 {
		return "", nil, fmt.Errorf("OcrEngine.RecognizeAsync failed: 0x%08x", uint32(hr))
	}
	defer releaseCOM(asyncOp)

	asyncInfo := queryCOM(asyncOp, &iidIAsyncInfo)
	if asyncInfo == 0 {
		return "", nil, errors.New("QueryInterface(IAsyncInfo) failed")
	}
	defer releaseCOM(asyncInfo)

	deadline := time.Now().Add(3 * time.Second)
	for {
		var status uint32
		if hr := comCall(asyncInfo, vtAsyncInfoGetStatus, uintptr(unsafe.Pointer(&status))); failedHR(hr) {
			return "", nil, fmt.Errorf("IAsyncInfo.Status failed: 0x%08x", uint32(hr))
		}
		if status == 1 { // Completed
			break
		}
		if status == 2 || status == 3 { // Canceled / Error
			var errHR int32
			comCall(asyncInfo, vtAsyncInfoGetErrorCode, uintptr(unsafe.Pointer(&errHR)))
			return "", nil, fmt.Errorf("OCR async failed status=%d hr=0x%08x", status, uint32(errHR))
		}
		if time.Now().After(deadline) {
			return "", nil, errors.New("OCR timeout")
		}
		time.Sleep(2 * time.Millisecond)
	}

	var ocrRes uintptr
	if hr := comCall(asyncOp, vtAsyncOpGetResults, uintptr(unsafe.Pointer(&ocrRes))); failedHR(hr) || ocrRes == 0 {
		return "", nil, fmt.Errorf("OcrAsync.GetResults failed: 0x%08x", uint32(hr))
	}
	defer releaseCOM(ocrRes)

	lines := readOcrLines(ocrRes, w, h)
	var textHStr uintptr
	if hr := comCall(ocrRes, vtOcrResultGetText, uintptr(unsafe.Pointer(&textHStr))); failedHR(hr) {
		return "", lines, fmt.Errorf("OcrResult.get_Text failed: 0x%08x", uint32(hr))
	}
	defer freeHString(textHStr)

	return CleanSubtitleText(readHString(textHStr)), lines, nil
}

// RecognizeLinesRGBA runs native Windows WinRT OCR on an RGBA image and returns
// per-line structured geometry + text.
func (e *Engine) RecognizeLinesRGBA(img *image.RGBA) ([]Line, error) {
	if e == nil || img == nil {
		return nil, errors.New("ocr engine unavailable")
	}
	if fn := ExternalRecognizer; fn != nil {
		b := img.Bounds()
		w, h := b.Dx(), b.Dy()
		if w > 0 && h > 0 && len(img.Pix) >= w*h*4 {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, rawLines, err := fn(ctx, uint32(w), uint32(h), img.Pix[:w*h*4])
			cancel()
			if err == nil && len(rawLines) > 0 {
				out := make([]Line, 0, len(rawLines))
				step := float32(1.0) / float32(len(rawLines)+1)
				for i, txt := range rawLines {
					cleaned := CleanSubtitleText(txt)
					if cleaned == "" {
						continue
					}
					out = append(out, Line{
						Text:      cleaned,
						X:         0.1,
						Y:         step * float32(i+1),
						W:         0.8,
						H:         min(float32(0.28), step*0.8),
						PixelH:    max(float32(16), float32(h)*0.18),
						WordCount: len([]rune(cleaned)),
					})
				}
				if len(out) > 0 {
					return out, nil
				}
			}
		}
	}
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return nil, errors.New("ocr engine closed")
	}
	resp := make(chan ocrResp, 1)
	e.reqCh <- ocrReq{img: img, resp: resp}
	out := <-resp
	return out.lines, out.err
}

// RecognizeRGBA runs native Windows WinRT OCR on an RGBA image and returns cleaned text.
func (e *Engine) RecognizeRGBA(img *image.RGBA) (string, error) {
	lines, err := e.RecognizeLinesRGBA(img)
	if err != nil {
		return "", err
	}
	txt, _, _ := FilterAndJoinLines(lines, img.Bounds().Dy())
	if txt != "" {
		return txt, nil
	}
	// Fallback join if geometry had no word bounds.
	var raw []string
	for _, ln := range lines {
		if c := CleanSubtitleText(ln.Text); c != "" {
			raw = append(raw, c)
		}
	}
	return strings.TrimSpace(strings.Join(raw, " ")), nil
}

// RecognizeBandSmart runs dual-pass OCR (Pass 1: sharp natural crop; Pass 2:
// stroke-isolated black-on-white mask when Pass 1 is empty or low-confidence)
// and returns the cleanest subtitle text, quality score [0..1], and normalized
// vertical center Y inside band.
func (e *Engine) RecognizeBandSmart(band *image.RGBA) (text string, score float64, centerY float64, err error) {
	if e == nil || band == nil {
		return "", 0, 0, errors.New("ocr engine unavailable")
	}
	p1Img := EnhanceHardSubContrast(band)
	lines1, err := e.RecognizeLinesRGBA(p1Img)
	if err != nil {
		return "", 0, 0, err
	}
	txt1, sc1, y1 := FilterAndJoinLines(lines1, p1Img.Bounds().Dy())
	if sc1 >= 0.78 && txt1 != "" {
		return txt1, sc1, y1, nil
	}

	// Pass 2: Isolate stroked white/yellow/cyan or dark-on-box blogger subtitles onto pure white.
	if maskImg := IsolateStrokedSubtitles(band); maskImg != nil {
		if lines2, err2 := e.RecognizeLinesRGBA(maskImg); err2 == nil {
			txt2, sc2, y2 := FilterAndJoinLines(lines2, maskImg.Bounds().Dy())
			if sc2 > sc1+0.04 || (txt1 == "" && sc2 >= 0.52) {
				return txt2, sc2, y2, nil
			}
		}
	}
	return txt1, sc1, y1, nil
}
