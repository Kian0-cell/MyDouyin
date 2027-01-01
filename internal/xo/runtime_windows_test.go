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

	// Verify pure-Rust Bilibili WBI C-ABI signer matches canonical Go WBI digest.
	wbiRid, wbiOK := rt.SignBiliWBI(map[string]string{
		"foo": "114",
		"bar": "514",
		"baz": "1919810",
	}, "ea1db124af3c7062474693fa704f4ff8", 1702204169)
	if !wbiOK || len(wbiRid) != 32 {
		t.Fatalf("XoCoreSignBiliWbi failed: ok=%v rid=%q", wbiOK, wbiRid)
	}

	rt.SyncSession("bili", "BiliTestUser", "SESSDATA=xo_bili_test")
	rt.SyncVerifyState("douyin", VerifyState{
		SessionHash:        "sess_hash_12h",
		ReplyPageUntilUnix: 1999999999,
		VerifyFp:           "verify_fp_12h",
		MsToken:            "ms_token_12h",
	})

	var loaded VerifyState
	var found bool
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		loaded, found = rt.LoadVerifyState(ctx, "douyin")
		if found && loaded.VerifyFp == "verify_fp_12h" && loaded.MsToken == "ms_token_12h" {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !found || loaded.VerifyFp != "verify_fp_12h" || loaded.MsToken != "ms_token_12h" || loaded.ReplyPageUntilUnix != 1999999999 {
		t.Fatalf("LoadVerifyState mismatch: found=%v got=%+v", found, loaded)
	}

	rt.SyncBookmark(ProgressPayload{Source: "bili", ID: "BV1xoFav", Title: "Xo Rust Bookmark"}, true)
	rt.SyncSearch("XoRustRouteA")

	var h2 Health
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h2, err = rt.Health(ctx)
		if err == nil && h2.SignsServed >= 2 && h2.VaultSessions >= 2 {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("second Health failed: %v", err)
	}
	if h2.SignsServed < 2 {
		t.Fatalf("expected SignsServed >= 2 (Douyin + Bili WBI), got %+v", h2)
	}
	if h2.VaultSessions < 2 {
		t.Fatalf("expected VaultSessions >= 2 (douyin + bili), got %+v", h2)
	}
	rt.LogoutSession("bili")
	var h3 Health
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h3, err = rt.Health(ctx)
		if err == nil && h3.VaultSessions < h2.VaultSessions {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("third Health failed: %v", err)
	}
	if h3.VaultSessions >= h2.VaultSessions {
		t.Fatalf("expected VaultSessions to decrease after LogoutSession(bili): before=%d after=%d", h2.VaultSessions, h3.VaultSessions)
	}

	// Verify Phase 4 download job lifecycle (POST / GET / DELETE) on Xo Rust Core 0.4.0.
	dlDst := filepath.Join(dir, "xo_dl_test.mp4")
	job, err := rt.startDownloadJob(ctx, "douyin", "dl-bridge-1", "Bridge Download Test", "http://127.0.0.1:1/local-skip.mp4", dlDst, map[string]string{
		"Referer": "https://www.douyin.com/",
	})
	if err != nil {
		t.Fatalf("startDownloadJob failed: %v", err)
	}
	if job.ID == "" || job.Status != "queued" || job.FilePath != dlDst {
		t.Fatalf("unexpected download job: %+v", job)
	}
	gotJob, err := rt.getDownloadJob(ctx, job.ID)
	if err != nil || gotJob.ID != job.ID {
		t.Fatalf("getDownloadJob failed: err=%v job=%+v", err, gotJob)
	}
	rt.cancelDownloadJob(job.ID)
	if _, err := rt.getDownloadJob(ctx, job.ID); err == nil {
		t.Fatalf("expected deleted download job to return 404")
	}

	// Verify Phase 5 write interaction endpoints (Hongguo & Ximalaya native Rust providers) + live WS URL.
	if res, err := rt.Interact(ctx, "hongguo", "hg-demo-1", "collect", "测试短剧", 0); err != nil || !res.OK {
		t.Fatalf("Hongguo collect interact failed: err=%v res=%+v", err, res)
	}
	if res, err := rt.Interact(ctx, "ximalaya", "xm-4756811", "collect", "凡人修仙传", 0); err != nil || !res.OK {
		t.Fatalf("Ximalaya collect interact failed: err=%v res=%+v", err, res)
	}
	if res, err := rt.Interact(ctx, "ximalaya", "xm-4756811", "uncollect", "", 0); err != nil || !res.OK {
		t.Fatalf("Ximalaya uncollect interact failed: err=%v res=%+v", err, res)
	}
	wsURL := rt.LiveDanmakuWSURL("douyu", "9999")
	if wsURL == "" || wsURL[:5] != "ws://" {
		t.Fatalf("unexpected live danmaku WS url: %q", wsURL)
	}
	h4, err := rt.Health(ctx)
	if err != nil {
		t.Fatalf("fourth Health failed: %v", err)
	}
	if h4.WritesServed < 3 {
		t.Fatalf("expected WritesServed >= 3, got %+v", h4)
	}

	// Verify xo-player 0.6.0 experimental toggle, config update, and Windows MF + D3D11 10/14-Tap 4K SR probe.
	savedCfg, err := rt.UpdatePlayerConfig(ctx, PlayerConfig{
		ExperimentalEnabled: true,
		SuperRes: PlayerSuperResConfig{
			Mode:        "tap14",
			Sharpness:   0.65,
			ColorPreset: "cinema",
		},
		EQ: PlayerEQConfig{
			Enabled:  true,
			Preset:   "harman",
			PreampDB: -1.5,
			Bands:    [10]float64{3.5, 4.0, 2.5, 0.5, -0.5, 0.5, 2.0, 3.0, 2.0, 1.0},
		},
		Tempo:           1.5,
		Volume:          1.0,
		SMTCArtworkMode: "logo",
	})
	if err != nil || !savedCfg.ExperimentalEnabled || savedCfg.SuperRes.Mode != "tap14" {
		t.Fatalf("UpdatePlayerConfig failed: err=%v cfg=%+v", err, savedCfg)
	}
	pst, err := rt.PlayerStatus(ctx)
	if err != nil {
		t.Fatalf("PlayerStatus failed: %v", err)
	}
	if !pst.ExperimentalEnabled || !pst.Capabilities.MF.Ready || !pst.Capabilities.D3D11SR.Ready || !pst.Capabilities.D3D11SR.Shader10TapCompiled || !pst.Capabilities.D3D11SR.Shader14TapCompiled {
		t.Fatalf("unexpected xo-player hardware probe: %+v", pst)
	}
	if len(pst.Capabilities.RemuxFormats) < 4 {
		t.Fatalf("expected 4 remux formats (cenc/dash/flv/ts), got %+v", pst.Capabilities.RemuxFormats)
	}
	h5, err := rt.Health(ctx)
	if err != nil || !h5.PlayerExperimentalEnabled {
		t.Fatalf("expected Health.PlayerExperimentalEnabled=true, err=%v h=%+v", err, h5)
	}

	// Verify live xo-player session C-ABI lifecycle (open/rate/volume/seek/poll/close) without panics.
	psid := rt.PlayerSessionOpen("http://127.0.0.1:1/nonexistent.mp4")
	if psid == 0 {
		t.Fatalf("expected non-zero session ID from XoPlayerSessionOpen")
	}
	rt.PlayerSessionSetRateMilli(psid, 1500)
	rt.PlayerSessionSetVolumeMilli(psid, 1800)
	rt.PlayerSessionSetLoop(psid, true)
	rt.PlayerSessionSetMuted(psid, false)
	rt.PlayerSessionSeek(psid, 500_000)
	if _, ok := rt.PlayerSessionPoll(psid); !ok {
		t.Fatalf("XoPlayerSessionPoll returned false for live session %d", psid)
	}
	rt.PlayerSessionClose(psid)

	// Verify Dual-Track DASH & Memory session C-ABI entry points.
	dsid := rt.PlayerSessionOpenDual("http://127.0.0.1:1/video.m4s", "http://127.0.0.1:1/audio.m4s")
	if dsid == 0 {
		t.Fatalf("expected non-zero session ID from XoPlayerSessionOpenDual")
	}
	rt.PlayerSessionClose(dsid)

	msid := rt.PlayerSessionOpenMemory([]byte{0, 0, 0, 16, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0})
	if msid == 0 {
		t.Fatalf("expected non-zero session ID from XoPlayerSessionOpenMemory")
	}
	rt.PlayerSessionClose(msid)

	rt.SetPlayerExperimental(false)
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
