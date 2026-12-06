package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"

	"douyin/internal/core"
)

var (
	coreMu  sync.Mutex
	running *core.Core
)

func infoJSON(info core.Info) string {
	b, _ := json.Marshal(info)
	return string(b)
}

func startCoreJSON(dataDir, cacheDir, configJSON string) (out string) {
	defer func() {
		if r := recover(); r != nil {
			out = infoJSON(core.Info{Error: fmt.Sprint("core panic: ", r)})
		}
	}()
	coreMu.Lock()
	defer coreMu.Unlock()
	if running != nil {
		return infoJSON(running.Info())
	}
	if dataDir != "" {
		_ = os.MkdirAll(dataDir, 0o700)
		if f, err := os.OpenFile(filepath.Join(dataDir, "crash.log"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600); err == nil {
			_ = debug.SetCrashOutput(f, debug.CrashOptions{})
			f.Close()
			debug.SetTraceback("all")
		}
	}
	if cacheDir != "" {
		_ = os.MkdirAll(cacheDir, 0o700)
	}
	var cfg core.Config
	if strings.TrimSpace(configJSON) != "" {
		if err := json.Unmarshal([]byte(configJSON), &cfg); err != nil {
			return infoJSON(core.Info{Error: "configJson: " + err.Error()})
		}
	}
	// Keep Go heap tight alongside AVPlayer 4K hardware decoding on iOS.
	debug.SetGCPercent(25)
	debug.SetMemoryLimit(128 << 20)
	tuneIOSNetwork()
	c, err := core.Start(dataDir, cacheDir, cfg)
	if err != nil {
		return infoJSON(core.Info{Error: err.Error()})
	}
	running = c
	return infoJSON(c.Info())
}

func stopCore() {
	coreMu.Lock()
	c := running
	running = nil
	coreMu.Unlock()
	if c != nil {
		c.Stop()
	}
	_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
}

func trimCore(level int) {
	coreMu.Lock()
	c := running
	coreMu.Unlock()
	if c != nil && level >= 2 {
		c.Trim(level)
	}
	debug.FreeOSMemory()
}
