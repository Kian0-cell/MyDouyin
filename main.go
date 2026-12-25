package main

import (
	"fmt"
	"log"
	"os"
	"runtime/debug"

	"douyin/internal/app"
	"douyin/internal/media"
)

func main() {
	// SetMemoryLimit bounds peak footprint and nudges the scavenger after bursty
	// cover or JSON decodes, while GOGC=60 balances low idle memory with smooth
	// playback (avoiding parallel GC mark storms on multi-tab/moejs live heaps).
	debug.SetGCPercent(60)
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(256 << 20)
	}
	app.InitRuntimePaths()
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
