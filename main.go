package main

import (
	"log"
	"os"
	"runtime/debug"

	"douyin/internal/app"
	"douyin/internal/media"
)

func main() {
	// The heap is mostly reused video frames, so GC is rare (0.02% CPU measured
	// at 25); the default 100 let idle garbage add ~50 MB to the footprint.
	debug.SetGCPercent(25)
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(512 << 20)
	}
	media.TuneDefaultTransport()
	media.PrewarmFromEdgeAsync()
	media.PrewarmDNS("www.douyin.com", "api.bilibili.com", "live.douyin.com", "p3-pc-sign.douyinpic.com", "i0.hdslb.com")
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
