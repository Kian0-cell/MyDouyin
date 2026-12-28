//go:build windows

package app

import (
	"net/http"
	"runtime/debug"
	"sync/atomic"
	"syscall"
	"time"
)

var (
	kernel32TrimDLL         = syscall.NewLazyDLL("kernel32.dll")
	procGetCurrentProcess   = kernel32TrimDLL.NewProc("GetCurrentProcess")
	procSetProcessWorkSetEx = kernel32TrimDLL.NewProc("SetProcessWorkingSetSizeEx")
	lastWorkingSetTrimNanos atomic.Int64
)

// trimOSMemory closes idle HTTP sockets, returns unused Go heap spans to
// Windows, and asks the OS memory manager to trim cold working-set pages (such
// as idle D3D11/Media Foundation and decoded bitmap pages) after mode switches,
// tray hides, WebView close, or video switches.
func trimOSMemory() {
	if dt, ok := http.DefaultTransport.(*http.Transport); ok && dt != nil {
		dt.CloseIdleConnections()
	}
	debug.FreeOSMemory()
	h, _, _ := procGetCurrentProcess.Call()
	if h != 0 {
		// Passing -1, -1 trims the process working set without imposing a hard cap.
		const trimAll = ^uintptr(0)
		_, _, _ = procSetProcessWorkSetEx.Call(h, trimAll, trimAll, 0)
	}
}

// trimWorkingSet runs trimOSMemory asynchronously with a 25s cooldown (unless
// force is true) so Task Manager Working Set stays near ~100 MB during playback.
func trimWorkingSet(force bool) {
	now := time.Now().UnixNano()
	prev := lastWorkingSetTrimNanos.Load()
	if !force && now-prev < int64(25*time.Second) {
		return
	}
	if !lastWorkingSetTrimNanos.CompareAndSwap(prev, now) {
		return
	}
	go trimOSMemory()
}
