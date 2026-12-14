//go:build ios

// The CA store an app may read on iOS varies by sandbox: Go's HTTPS clients
// verify against the bundled roots when the system ones fail.
//go:debug x509usefallbackroots=1

// Command ioscore compiles internal/core into a static archive
// (libmydouyincore.a + libmydouyincore.h) linked directly into the native
// SwiftUI iOS app.
package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"unsafe"

	_ "golang.org/x/crypto/x509roots/fallback"
)

//export MyDouyinStartCore
func MyDouyinStartCore(dataDir, cacheDir, configJSON *C.char) *C.char {
	var d, c, cfg string
	if dataDir != nil {
		d = C.GoString(dataDir)
	}
	if cacheDir != nil {
		c = C.GoString(cacheDir)
	}
	if configJSON != nil {
		cfg = C.GoString(configJSON)
	}
	return C.CString(startCoreJSON(d, c, cfg))
}

//export MyDouyinCoreStart
func MyDouyinCoreStart(dataDir, cacheDir, configJSON *C.char) *C.char {
	return MyDouyinStartCore(dataDir, cacheDir, configJSON)
}

//export MyDouyinStopCore
func MyDouyinStopCore() {
	stopCore()
}

//export MyDouyinCoreStop
func MyDouyinCoreStop() {
	stopCore()
}

//export MyDouyinTrimMemory
func MyDouyinTrimMemory(level C.int) {
	trimCore(int(level))
}

//export MyDouyinCoreTrim
func MyDouyinCoreTrim(level C.int) {
	trimCore(int(level))
}

//export MyDouyinFreeString
func MyDouyinFreeString(s *C.char) {
	if s != nil {
		C.free(unsafe.Pointer(s))
	}
}

//export MyDouyinCoreFreeString
func MyDouyinCoreFreeString(s *C.char) {
	MyDouyinFreeString(s)
}

func main() {}
