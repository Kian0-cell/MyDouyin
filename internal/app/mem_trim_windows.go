//go:build windows

package app

import (
	"net/http"
	"runtime/debug"
	"syscall"
)

var (
	kernel32TrimDLL         = syscall.NewLazyDLL("kernel32.dll")
	procGetCurrentProcess   = kernel32TrimDLL.NewProc("GetCurrentProcess")
	procSetProcessWorkSetEx = kernel32TrimDLL.NewProc("SetProcessWorkingSetSizeEx")
)

// trimOSMemory closes idle HTTP sockets, returns unused Go heap spans to
// Windows, and asks the OS memory manager to trim cold working-set pages (such
// as idle D3D11/Media Foundation and decoded bitmap pages) after mode switches,
// tray hides, or WebView close.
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
