//go:build !windows

package app

import (
	"runtime/debug"
	"sync/atomic"
	"time"
)

var lastWorkingSetTrimNanos atomic.Int64

func trimOSMemory() {
	debug.FreeOSMemory()
}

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
