//go:build windows

package xo

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestXoRustCoreWindowsDLLBridge(t *testing.T) {
	if os.Getenv("XO_CORE_DLL") == "" {
		if _, err := loadDLL(); err != nil {
			t.Skipf("xo_core.dll not present in test environment: %v", err)
		}
	}
	dir := t.TempDir()
	rt := Default()
	info, err := rt.Start(filepath.Join(dir, "data"), filepath.Join(dir, "cache"), Config{
		DeviceName: "GoBridgeTest",
		AppVersion: "0.3.65",
	})
	if err != nil {
		t.Fatalf("Xo Rust Core Start failed: %v", err)
	}
	defer rt.Stop()

	if info.Engine != "xo-rust" {
		t.Fatalf("unexpected engine %q, want xo-rust", info.Engine)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	h, err := rt.Health(ctx)
	if err != nil {
		t.Fatalf("Xo Health failed: %v", err)
	}
	if !h.OK || h.Engine != "xo-rust" || h.ModesCount < 10 {
		t.Fatalf("unexpected health payload: %+v", h)
	}
	rt.Trim(1)
	rt.ReportProgress(ProgressPayload{
		Source:      "bili",
		ID:          "BV1bridge",
		Title:       "Go->Rust Xo FFI Bridge",
		PositionSec: 33,
		DurationSec: 120,
	})
	rt.SyncSession("douyin", "XiaoxiTest", "sessionid=xo_test_cookie")

	sid, surl, err := rt.ProxyStreamURL(ctx, "https://cdn.example.com/demo.mp4", []string{"https://bak.example.com/demo.mp4"}, map[string]string{
		"Referer": "https://www.bilibili.com/",
	})
	if err != nil {
		t.Fatalf("ProxyStreamURL failed: %v", err)
	}
	if sid == "" || surl == "" {
		t.Fatalf("expected non-empty streamId and streamUrl, got (%q, %q)", sid, surl)
	}
	rt.UnregisterStream(sid)

	imgURL := rt.ImageProxyURL("https://p3-pc-sign.douyinpic.com/cover.jpg", "https://www.douyin.com/")
	if imgURL == "" || imgURL == "https://p3-pc-sign.douyinpic.com/cover.jpg" {
		t.Fatalf("expected loopback image proxy url, got %q", imgURL)
	}
	time.Sleep(120 * time.Millisecond)
}
