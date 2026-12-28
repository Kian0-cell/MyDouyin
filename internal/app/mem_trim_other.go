//go:build !windows

package app

import "runtime/debug"

func trimOSMemory() {
	debug.FreeOSMemory()
}
