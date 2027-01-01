//go:build windows

package app

import (
	"net/http"
	"runtime/debug"
	"syscall"

	"douyin/internal/xo"
)

var (
	kernel32TrimDLL         = syscall.NewLazyDLL("kernel32.dll")
	procGetCurrentProcess   = kernel32TrimDLL.NewProc("GetCurrentProcess")
	procSetProcessWorkSetEx = kernel32TrimDLL.NewProc("SetProcessWorkingSetSizeEx")
)

// trimOSMemory closes idle HTTP sockets, returns unused Go heap spans to
// Windows, and trims cold working-set pages ONLY when switching major modes,
// hiding to tray, or closing a WebView (never mid-playback, so active audio
// ring buffers and video frames never suffer page-fault stutters).
func trimOSMemory() {
	xo.Default().Trim(1)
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
