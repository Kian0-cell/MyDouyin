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

	sig, ok := rt.SignDouyin("device_platform=webapp&aid=6383&count=12", "", "Mozilla/5.0 Chrome/134.0.0.0")
	if !ok || len(sig) < 100 {
		t.Fatalf("XoCoreSignDouyin failed: ok=%v len=%d", ok, len(sig))
	}

	rt.SyncVerifyState("douyin", VerifyState{
		SessionHash:        "sess_hash_12h",
		ReplyPageUntilUnix: 1999999999,
		VerifyFp:           "verify_fp_12h",
		MsToken:            "ms_token_12h",
	})
	time.Sleep(120 * time.Millisecond)

	loaded, found := rt.LoadVerifyState(ctx, "douyin")
	if !found || loaded.VerifyFp != "verify_fp_12h" || loaded.MsToken != "ms_token_12h" || loaded.ReplyPageUntilUnix != 1999999999 {
		t.Fatalf("LoadVerifyState mismatch: found=%v got=%+v", found, loaded)
	}

	rt.SyncBookmark(ProgressPayload{Source: "bili", ID: "BV1xoFav", Title: "Xo Rust Bookmark"}, true)
	rt.SyncSearch("XoRustRouteA")
	time.Sleep(120 * time.Millisecond)

	h2, err := rt.Health(ctx)
	if err != nil {
		t.Fatalf("second Health failed: %v", err)
	}
	if h2.SignsServed == 0 {
		t.Fatalf("expected SignsServed >= 1 after SignDouyin, got %+v", h2)
	}
}

func TestApplyPendingDLLUpdatePromotesValidMZAndCleansOld(t *testing.T) {
	dir := t.TempDir()
	live := filepath.Join(dir, "xo_core.dll")
	staged := filepath.Join(dir, "xo_core.dll.new")
	old := filepath.Join(dir, "xo_core.dll.old")

	if err := os.WriteFile(live, []byte("MZold-version"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("MZancient"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("MZnew-version-v0366"), 0o644); err != nil {
		t.Fatal(err)
	}

	applyPendingDLLUpdate(dir)

	got, err := os.ReadFile(live)
	if err != nil {
		t.Fatalf("live xo_core.dll missing after promote: %v", err)
	}
	if string(got) != "MZnew-version-v0366" {
		t.Fatalf("unexpected live dll content: %q", string(got))
	}
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Fatalf("expected staged file removed, err=%v", err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("expected old file cleaned, err=%v", err)
	}
}
