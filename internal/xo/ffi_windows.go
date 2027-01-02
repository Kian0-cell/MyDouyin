//go:build windows

package xo

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"
)

var (
	dllMu       sync.Mutex
	dllLoaded   *syscall.LazyDLL
	procStart   *syscall.LazyProc
	procStop    *syscall.LazyProc
	procTrim    *syscall.LazyProc
	procFreeStr    *syscall.LazyProc
	procVersion    *syscall.LazyProc
	procSignDouyin      *syscall.LazyProc
	procSignBiliWBI     *syscall.LazyProc
	procPlayerSetEnable   *syscall.LazyProc
	procPlayerProbe       *syscall.LazyProc
	procSessionOpen       *syscall.LazyProc
	procSessionOpenDual   *syscall.LazyProc
	procSessionOpenMem    *syscall.LazyProc
	procSessionClose      *syscall.LazyProc
	procSessionPlay       *syscall.LazyProc
	procSessionPause      *syscall.LazyProc
	procSessionSeek       *syscall.LazyProc
	procSessionSetRate    *syscall.LazyProc
	procSessionSetVol     *syscall.LazyProc
	procSessionSetMuted   *syscall.LazyProc
	procSessionSetLoop    *syscall.LazyProc
	procSessionPoll       *syscall.LazyProc
	procSessionWait       *syscall.LazyProc
	procSessionReadBack   *syscall.LazyProc
	procSessionError      *syscall.LazyProc
	procPlayerSetWarp     *syscall.LazyProc
	procPlayerSetSrLive   *syscall.LazyProc
)

func candidateDLLPaths() []string {
	var paths []string
	if env := os.Getenv("XO_CORE_DLL"); env != "" {
		paths = append(paths, env)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		paths = append(paths,
			filepath.Join(dir, "xo_core.dll"),
			filepath.Join(dir, "xo", "xo_core.dll"),
		)
	}
	if cwd, err := os.Getwd(); err == nil {
		paths = append(paths,
			filepath.Join(cwd, "xo_core.dll"),
			filepath.Join(cwd, "xo", "target", "release", "xo_core.dll"),
			filepath.Join(cwd, "xo", "target", "debug", "xo_core.dll"),
		)
	}
	return paths
}

// applyPendingDLLUpdate atomically promotes a staged xo_core.dll.new downloaded
// during hot-update BEFORE loadDLL maps xo_core.dll into memory, and cleans up
// any xo_core.dll.old left behind by an in-place swap.
func applyPendingDLLUpdate(dir string) {
	if dir == "" {
		return
	}
	oldPath := filepath.Join(dir, "xo_core.dll.old")
	_ = os.Remove(oldPath)

	stagedPath := filepath.Join(dir, "xo_core.dll.new")
	f, err := os.Open(stagedPath)
	if err != nil {
		return
	}
	var hdr [2]byte
	n, rerr := f.Read(hdr[:])
	_ = f.Close()
	if rerr != nil || n < 2 || hdr[0] != 'M' || hdr[1] != 'Z' {
		_ = os.Remove(stagedPath)
		return
	}
	livePath := filepath.Join(dir, "xo_core.dll")
	if _, err := os.Stat(livePath); err == nil {
		if err := os.Rename(livePath, oldPath); err != nil {
			return
		}
	}
	if err := os.Rename(stagedPath, livePath); err != nil {
		_ = os.Rename(oldPath, livePath)
		return
	}
	_ = os.Remove(oldPath)
}

func loadDLL() (string, error) {
	dllMu.Lock()
	defer dllMu.Unlock()
	if dllLoaded != nil {
		return dllLoaded.Name, nil
	}
	if exe, err := os.Executable(); err == nil {
		applyPendingDLLUpdate(filepath.Dir(exe))
	}
	for _, p := range candidateDLLPaths() {
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			continue
		}
		d := syscall.NewLazyDLL(p)
		if err := d.Load(); err != nil {
			continue
		}
		s := d.NewProc("XoCoreStart")
		if err := s.Find(); err != nil {
			continue
		}
		dllLoaded = d
		procStart = s
		procStop = d.NewProc("XoCoreStop")
		procTrim = d.NewProc("XoCoreTrim")
		procFreeStr = d.NewProc("XoCoreFreeString")
		procVersion = d.NewProc("XoCoreVersion")
		procSignDouyin = d.NewProc("XoCoreSignDouyin")
		procSignBiliWBI = d.NewProc("XoCoreSignBiliWbi")
		procPlayerSetEnable = d.NewProc("XoPlayerSetEnabled")
		procPlayerProbe = d.NewProc("XoPlayerProbe")
		procSessionOpen = d.NewProc("XoPlayerSessionOpen")
		procSessionOpenDual = d.NewProc("XoPlayerSessionOpenDual")
		procSessionOpenMem = d.NewProc("XoPlayerSessionOpenMemory")
		procSessionClose = d.NewProc("XoPlayerSessionClose")
		procSessionPlay = d.NewProc("XoPlayerSessionPlay")
		procSessionPause = d.NewProc("XoPlayerSessionPause")
		procSessionSeek = d.NewProc("XoPlayerSessionSeek")
		procSessionSetRate = d.NewProc("XoPlayerSessionSetRateMilli")
		procSessionSetVol = d.NewProc("XoPlayerSessionSetVolumeMilli")
		procSessionSetMuted = d.NewProc("XoPlayerSessionSetMuted")
		procSessionSetLoop = d.NewProc("XoPlayerSessionSetLoop")
		procSessionPoll = d.NewProc("XoPlayerSessionPoll")
		procSessionWait = d.NewProc("XoPlayerSessionWait")
		procSessionReadBack = d.NewProc("XoPlayerSessionReadBack")
		procSessionError = d.NewProc("XoPlayerSessionError")
		procPlayerSetWarp = d.NewProc("XoPlayerSetSmartWarp")
		procPlayerSetSrLive = d.NewProc("XoPlayerSetSrLive")
		return p, nil
	}
	return "", errors.New("xo_core.dll not found")
}

func cstr(s string) []byte {
	b := make([]byte, len(s)+1)
	copy(b, s)
	return b
}

func takeRustString(ptr uintptr) string {
	if ptr == 0 {
		return ""
	}
	defer func() {
		if procFreeStr != nil {
			_, _, _ = procFreeStr.Call(ptr)
		}
	}()
	var buf []byte
	for i := uintptr(0); i < 1<<20; i++ {
		ch := *(*byte)(unsafe.Pointer(ptr + i))
		if ch == 0 {
			break
		}
		buf = append(buf, ch)
	}
	return string(buf)
}

func nativeStart(dataDir, cacheDir, cfgJSON string) (infoJSON, version, libPath string, err error) {
	libPath, err = loadDLL()
	if err != nil {
		return "", "", "", err
	}
	d := cstr(dataDir)
	c := cstr(cacheDir)
	cfg := cstr(cfgJSON)
	ptr, _, _ := procStart.Call(
		uintptr(unsafe.Pointer(&d[0])),
		uintptr(unsafe.Pointer(&c[0])),
		uintptr(unsafe.Pointer(&cfg[0])),
	)
	infoJSON = takeRustString(ptr)
	if procVersion != nil && procVersion.Find() == nil {
		vptr, _, _ := procVersion.Call()
		version = takeRustString(vptr)
	}
	if infoJSON == "" {
		return "", version, libPath, errors.New("xo: XoCoreStart returned empty info")
	}
	return infoJSON, version, libPath, nil
}

func nativeStop() {
	if procStop != nil {
		_, _, _ = procStop.Call()
	}
}

func nativeTrim(level int) {
	if procTrim != nil {
		_, _, _ = procTrim.Call(uintptr(level))
	}
}

func nativeSignDouyin(query, body, userAgent string) (string, bool) {
	if procSignDouyin == nil || procSignDouyin.Find() != nil {
		return "", false
	}
	q := cstr(query)
	b := cstr(body)
	ua := cstr(userAgent)
	ptr, _, _ := procSignDouyin.Call(
		uintptr(unsafe.Pointer(&q[0])),
		uintptr(unsafe.Pointer(&b[0])),
		uintptr(unsafe.Pointer(&ua[0])),
	)
	sig := takeRustString(ptr)
	if sig == "" {
		return "", false
	}
	return sig, true
}

func nativeSignBiliWBI(paramsJSON, mixinKey string, wts int64) (string, bool) {
	if procSignBiliWBI == nil || procSignBiliWBI.Find() != nil {
		return "", false
	}
	p := cstr(paramsJSON)
	m := cstr(mixinKey)
	ptr, _, _ := procSignBiliWBI.Call(
		uintptr(unsafe.Pointer(&p[0])),
		uintptr(unsafe.Pointer(&m[0])),
		uintptr(wts),
	)
	rid := takeRustString(ptr)
	if len(rid) != 32 {
		return "", false
	}
	return rid, true
}

func nativePlayerSetEnabled(on bool) {
	if procPlayerSetEnable == nil || procPlayerSetEnable.Find() != nil {
		return
	}
	var v uintptr
	if on {
		v = 1
	}
	_, _, _ = procPlayerSetEnable.Call(v)
}

func nativePlayerProbe() string {
	if procPlayerProbe == nil || procPlayerProbe.Find() != nil {
		return ""
	}
	ptr, _, _ := procPlayerProbe.Call()
	return takeRustString(ptr)
}

func nativePlayerSessionOpen(url string) uint64 {
	if procSessionOpen == nil || procSessionOpen.Find() != nil {
		return 0
	}
	u := cstr(url)
	id, _, _ := procSessionOpen.Call(uintptr(unsafe.Pointer(&u[0])))
	return uint64(id)
}

func nativePlayerSessionOpenDual(videoURL, audioURL string) uint64 {
	if procSessionOpenDual == nil || procSessionOpenDual.Find() != nil {
		return 0
	}
	v := cstr(videoURL)
	a := cstr(audioURL)
	id, _, _ := procSessionOpenDual.Call(
		uintptr(unsafe.Pointer(&v[0])),
		uintptr(unsafe.Pointer(&a[0])),
	)
	return uint64(id)
}

func nativePlayerSessionOpenMemory(data []byte) uint64 {
	if len(data) == 0 || procSessionOpenMem == nil || procSessionOpenMem.Find() != nil {
		return 0
	}
	id, _, _ := procSessionOpenMem.Call(
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
	)
	return uint64(id)
}

func nativePlayerSessionClose(id uint64) {
	if procSessionClose != nil && procSessionClose.Find() == nil {
		_, _, _ = procSessionClose.Call(uintptr(id))
	}
}

func nativePlayerSessionPlay(id uint64) {
	if procSessionPlay != nil && procSessionPlay.Find() == nil {
		_, _, _ = procSessionPlay.Call(uintptr(id))
	}
}

func nativePlayerSessionPause(id uint64) {
	if procSessionPause != nil && procSessionPause.Find() == nil {
		_, _, _ = procSessionPause.Call(uintptr(id))
	}
}

func nativePlayerSessionSeek(id uint64, posUs int64) {
	if procSessionSeek != nil && procSessionSeek.Find() == nil {
		_, _, _ = procSessionSeek.Call(uintptr(id), uintptr(posUs))
	}
}

func nativePlayerSessionSetRateMilli(id uint64, rateMilli uint32) {
	if procSessionSetRate != nil && procSessionSetRate.Find() == nil {
		_, _, _ = procSessionSetRate.Call(uintptr(id), uintptr(rateMilli))
	}
}

func nativePlayerSessionSetVolumeMilli(id uint64, volMilli uint32) {
	if procSessionSetVol != nil && procSessionSetVol.Find() == nil {
		_, _, _ = procSessionSetVol.Call(uintptr(id), uintptr(volMilli))
	}
}

func nativePlayerSessionSetMuted(id uint64, muted bool) {
	if procSessionSetMuted != nil && procSessionSetMuted.Find() == nil {
		var m uintptr
		if muted {
			m = 1
		}
		_, _, _ = procSessionSetMuted.Call(uintptr(id), m)
	}
}

func nativePlayerSessionSetLoop(id uint64, loop bool) {
	if procSessionSetLoop != nil && procSessionSetLoop.Find() == nil {
		var l uintptr
		if loop {
			l = 1
		}
		_, _, _ = procSessionSetLoop.Call(uintptr(id), l)
	}
}

func nativePlayerSessionPoll(id uint64, out *FramePacket) bool {
	if out == nil || procSessionPoll == nil || procSessionPoll.Find() != nil {
		return false
	}
	ok, _, _ := procSessionPoll.Call(uintptr(id), uintptr(unsafe.Pointer(out)))
	return ok != 0
}

func nativePlayerSessionWait(id, lastSeq uint64, lastState, timeoutMs uint32, out *FramePacket) (pktOK bool, supported bool) {
	if out == nil || procSessionWait == nil || procSessionWait.Find() != nil {
		return false, false
	}
	ok, _, _ := procSessionWait.Call(
		uintptr(id),
		uintptr(lastSeq),
		uintptr(lastState),
		uintptr(timeoutMs),
		uintptr(unsafe.Pointer(out)),
	)
	return ok != 0, true
}

func nativePlayerSessionReadBack(id uint64, dst []byte) (w, h, n int, ok bool) {
	if len(dst) == 0 || procSessionReadBack == nil || procSessionReadBack.Find() != nil {
		return 0, 0, 0, false
	}
	var outW, outH uint32
	got, _, _ := procSessionReadBack.Call(
		uintptr(id),
		uintptr(unsafe.Pointer(&dst[0])),
		uintptr(len(dst)),
		uintptr(unsafe.Pointer(&outW)),
		uintptr(unsafe.Pointer(&outH)),
	)
	if got == 0 {
		return 0, 0, 0, false
	}
	return int(outW), int(outH), int(got), true
}

func nativePlayerSessionError(id uint64) string {
	if procSessionError == nil || procSessionError.Find() != nil {
		return ""
	}
	ptr, _, _ := procSessionError.Call(uintptr(id))
	return takeRustString(ptr)
}

func nativePlayerSetSmartWarp(wxMilli, wyMilli uint32) {
	if procPlayerSetWarp != nil && procPlayerSetWarp.Find() == nil {
		_, _, _ = procPlayerSetWarp.Call(uintptr(wxMilli), uintptr(wyMilli))
	}
}

func nativePlayerSetSrLive(mode, sharpMilli, colorMode, splitMilli, targetMode, upscale2K uint32) {
	if procPlayerSetSrLive != nil && procPlayerSetSrLive.Find() == nil {
		_, _, _ = procPlayerSetSrLive.Call(
			uintptr(mode),
			uintptr(sharpMilli),
			uintptr(colorMode),
			uintptr(splitMilli),
			uintptr(targetMode),
			uintptr(upscale2K),
		)
	}
}
