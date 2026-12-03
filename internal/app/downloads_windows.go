package app

import (
	"errors"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	shell32Downloads    = windows.NewLazySystemDLL("shell32.dll")
	procKnownFolderPath = shell32Downloads.NewProc("SHGetKnownFolderPath")
)

var folderIDDownloads = windows.GUID{
	Data1: 0x374DE290,
	Data2: 0x123F,
	Data3: 0x4565,
	Data4: [8]byte{0x91, 0x64, 0x39, 0xC4, 0x92, 0x5E, 0x46, 0x7B},
}

func windowsDownloadsDir() (string, error) {
	var raw *uint16
	hr, _, callErr := procKnownFolderPath.Call(
		uintptr(unsafe.Pointer(&folderIDDownloads)),
		0,
		0,
		uintptr(unsafe.Pointer(&raw)),
	)
	if hr != 0 {
		if callErr != syscall.Errno(0) {
			return "", callErr
		}
		return "", syscall.Errno(hr)
	}
	if raw == nil {
		return "", errors.New("empty Windows Downloads path")
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(raw))
	return windows.UTF16PtrToString(raw), nil
}
