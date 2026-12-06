package main

import (
	"sync"

	"douyin/internal/media"
)

var netTuneOnce sync.Once

// tuneIOSNetwork upgrades http.DefaultTransport with the shared 5-minute
// IPv4-first DNS cache, larger HTTP/2 connection pools, and 64 KiB socket
// buffers, and pre-warms core API & CDN domains asynchronously at cold start.
func tuneIOSNetwork() {
	netTuneOnce.Do(func() {
		media.TuneDefaultTransport()
		media.PrewarmFromEdgeAsync()
		media.PrewarmDNS(
			"www.douyin.com",
			"live.douyin.com",
			"api.bilibili.com",
			"p3-pc-sign.douyinpic.com",
			"i0.hdslb.com",
		)
	})
}
