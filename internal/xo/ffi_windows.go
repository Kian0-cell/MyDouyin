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
	procPlayerSetEnable *syscall.LazyProc
	procPlayerProbe     *syscall.LazyProc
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
