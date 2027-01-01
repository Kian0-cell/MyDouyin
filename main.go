package main

import (
	"fmt"
	"log"
	"os"
	"runtime/debug"

	"github.com/egoist/mygo/audio"

	"douyin/internal/app"
	"douyin/internal/media"
)

func main() {
	// Keep GC overhead tiny during 2K/4K playback + audio mixing (avoid the
	// GC thrashing spiral that happens if GOMEMLIMIT is set below live heap)
	// while still bounding peak Go memory cleanly.
	debug.SetGCPercent(80)
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(240 << 20)
	}
	// Use 250ms playback audio buffer instead of 40ms interactive game latency
	// so music & video audio never chop during GPU/VSR/decode bursts.
	audio.SetLatency(audio.LatencyPlayback)
	app.InitRuntimePaths()
	app.ProtectLogins()
	if code, handled := app.RunCLI(os.Args[1:], os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	media.TuneDefaultTransport()
	media.PrewarmFromEdgeAsync()
	media.PrewarmDNS("www.douyin.com", "api.bilibili.com", "live.douyin.com", "p3-pc-sign.douyinpic.com", "i0.hdslb.com")
	if err := app.Run(); err != nil {
		log.Printf("douyin: fatal: %v", err)
		showStartupError(formatStartupError(err, app.LogFile()))
		log.Print("douyin: exit process-ending")
		exit(1)
	}
	log.Print("douyin: exit process-ending")
	exit(0)
}

func formatStartupError(err error, logPath string) string {
	if logPath == "" {
		return fmt.Sprintf("XoDouyin 启动失败：\n%v", err)
	}
	return fmt.Sprintf("XoDouyin 启动失败：\n%v\n\n日志文件：%s", err, logPath)
}
