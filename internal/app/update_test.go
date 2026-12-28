package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"douyin/internal/media"
)

// A newer version shows as a compact pill in the top-right bar (never over the
// video controls), opens a release-notes dialog on click, tracks download
// progress in both dialog and pill, allows retry on failure, and can be
// dismissed with 稍后再说.
func TestUpdatePillAndDialog(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 8)})
	tt := newTester(a)
	pump := func(what string) {
		select {
		case fn := <-a.posted:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: nothing came back", what)
		}
		tt.Frame()
	}

	a.upd.check = func(context.Context) (*release, error) { return nil, nil }
	a.checkUpdate(false)
	pump("the check, up to date")
	if tt.HasText("新版本 v9.9.9") || !a.upd.latest || a.upd.checking {
		t.Fatalf("up to date: latest %v, checking %v", a.upd.latest, a.upd.checking)
	}

	halfway := make(chan bool)
	a.upd.check = func(context.Context) (*release, error) {
		return &release{
			Version: "9.9.9",
			Notes:   "- 评论图片支持点击查看大图\n- 评论区底部新增发评论、表情和图片",
			install: func(_ context.Context, progress func(done, total int64)) error {
				progress(50, 100)
				<-halfway
				return errors.New("boom")
			},
		}, nil
	}
	a.checkUpdate(false)
	pump("the check")

	pillRect, ok := tt.Find("有新版本 v9.9.9")
	if !ok {
		t.Fatalf("missing top-right update pill: %q", tt.Texts())
	}
	if pillRect.Y+pillRect.H > topBarHeight {
		t.Fatalf("update pill must stay in top bar (<= %d), got %+v", topBarHeight, pillRect)
	}
	if searchRect, ok := tt.Find("搜索"); ok && searchRect.X+searchRect.W > pillRect.X {
		t.Fatalf("update pill overlaps search box: search=%+v pill=%+v", searchRect, pillRect)
	}

	if err := tt.Click("有新版本 v9.9.9"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.upd.dialogOpen || !a.mainVideo.off {
		t.Fatalf("dialog did not open or hide native video: open=%v videoOff=%v", a.upd.dialogOpen, a.mainVideo.off)
	}
	if !tt.HasText("发现新版本 v9.9.9") || !tt.HasText("评论图片支持点击查看大图") {
		t.Fatalf("dialog missing version or notes: %q", tt.Texts())
	}

	if err := tt.Click("更新并重启"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	pump("the progress")
	if !tt.HasText("正在下载更新，可以放到后台继续看视频") || !tt.HasText("50%") || !tt.HasText("下载 50%") {
		t.Fatalf("downloading progress missing: %q", tt.Texts())
	}
	a.checkUpdate(false) // a check while it installs does nothing
	if a.upd.checking {
		t.Fatal("a check while installing")
	}

	close(halfway)
	pump("the failure")
	if !tt.HasText("更新没装上：boom") || !tt.HasText("重试更新") || a.upd.busy {
		t.Fatalf("failed state wrong: busy=%v texts=%q", a.upd.busy, tt.Texts())
	}

	if err := tt.Click("稍后再说"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.upd.dialogOpen || !a.upd.dismissed {
		t.Fatalf("later did not dismiss dialog: open=%v dismissed=%v", a.upd.dialogOpen, a.upd.dismissed)
	}
	// Clear error to confirm a dismissed clean update hides the top-right pill.
	a.upd.err = ""
	tt.Frame()
	if _, ok := tt.Find("有新版本 v9.9.9"); ok {
		t.Fatal("dismissed update pill should hide until next check")
	}

	tt.SetTitleBar(ui.TitleBar{Height: 56, Right: 138, Bottom: 56})
	tt.Frame()
	a.upd.dismissed = false
	tt.Frame()
	pillRect, ok = tt.Find("有新版本 v9.9.9")
	if !ok {
		t.Fatalf("missing top-right update pill with right caption buttons: %q", tt.Texts())
	}
	if searchRect, ok := tt.Find("搜索"); ok && searchRect.X+searchRect.W > pillRect.X {
		t.Fatalf("update pill overlaps search box with right caption buttons: search=%+v pill=%+v", searchRect, pillRect)
	}
}

// A download on a slow network is never cut off by a deadline over the whole
// install, which ended a 12 MB update as context deadline exceeded (#286).
func TestUpdateInstallHasNoTotalDeadline(t *testing.T) {
	t.Parallel()
	a := &app{posted: make(chan func(), 8)}
	deadline := make(chan bool, 1)
	a.upd.found = &release{Version: "9.9.9", install: func(ctx context.Context, _ func(done, total int64)) error {
		_, ok := ctx.Deadline()
		deadline <- ok
		return nil
	}}
	a.installUpdate()
	select {
	case ok := <-deadline:
		if ok {
			t.Fatal("installing has a deadline: a slow download that keeps arriving gets cut off")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("install never ran")
	}
}

// 后台下载 puts the dialog away while the download goes on in the pill; once
// installed the app waits to be relaunched instead of cutting the video off
// (#131).
func TestUpdateDownloadsBehindTheVideo(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 8)})
	tt := newTester(a)
	pump := func(what string) {
		select {
		case fn := <-a.posted:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: nothing came back", what)
		}
		tt.Frame()
	}
	halfway := make(chan bool)
	a.upd.check = func(context.Context) (*release, error) {
		return &release{Version: "9.9.9", install: func(_ context.Context, progress func(done, total int64)) error {
			progress(50, 100)
			<-halfway
			return nil
		}}, nil
	}
	a.checkUpdate(false)
	pump("the check")
	a.upd.dialogOpen = true
	tt.Frame()
	if err := tt.Click("更新并重启"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	pump("the progress")
	if err := tt.Click("后台下载"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.upd.dialogOpen || !tt.HasText("下载 50%") {
		t.Fatalf("后台下载 should close the dialog and keep the progress in the pill: open %v, texts %q", a.upd.dialogOpen, tt.Texts())
	}

	close(halfway)
	pump("the install")
	if !a.upd.ready || a.upd.dialogOpen || !tt.HasText("重启更新") {
		t.Fatalf("installed behind the video, it should wait for a relaunch: ready %v, texts %q", a.upd.ready, tt.Texts())
	}
	if err := tt.Click("有新版本 v9.9.9"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("v9.9.9 已下载好") || !tt.HasText("立即重启") || !tt.HasText("稍后重启") {
		t.Fatalf("the dialog should offer the relaunch: %q", tt.Texts())
	}
}

func TestGitHubReleaseInAppDownloadAndReplace(t *testing.T) {
	t.Parallel()
	newBin := []byte("MZ-new-mydouyin-binary-0.2.90")
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{
				"tag_name":"v0.2.90",
				"body":"- 客户端内直连下载更新",
				"html_url":"%s/releases/v0.2.90",
				"assets":[{"name":"MyDouyin.exe","browser_download_url":"%s/MyDouyin.exe","size":%d}]
			}`, srv.URL, srv.URL, len(newBin))
		case "/MyDouyin.exe":
			w.Header().Set("Content-Length", fmt.Sprint(len(newBin)))
			_, _ = w.Write(newBin)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	rel, err := checkGitHubLatestRelease(context.Background(), srv.Client(), srv.URL+"/latest", "0.2.89")
	if err != nil || rel == nil || rel.Version != "0.2.90" {
		t.Fatalf("checkGitHubLatestRelease = %+v, %v", rel, err)
	}

	target := filepath.Join(t.TempDir(), "MyDouyin.exe")
	if err := os.WriteFile(target, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	var lastDone, lastTotal int64
	if err := downloadAndReplaceFile(context.Background(), srv.Client(), srv.URL+"/MyDouyin.exe", int64(len(newBin)), target, func(done, total int64) {
		lastDone, lastTotal = done, total
	}); err != nil {
		t.Fatalf("downloadAndReplaceFile: %v", err)
	}
	if lastDone != int64(len(newBin)) || lastTotal != int64(len(newBin)) {
		t.Fatalf("progress = (%d, %d), want (%d, %d)", lastDone, lastTotal, len(newBin), len(newBin))
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != string(newBin) {
		t.Fatalf("replaced binary = %q, %v", got, err)
	}
	if old, err := os.ReadFile(target + ".old"); err != nil || string(old) != "old-binary" {
		t.Fatalf("backup .old = %q, %v", old, err)
	}
}

// Older builds relaunch short feeds without a resume argument. The main
// window can still come back fullscreen from mygo's saved window state.
func TestWindowsRelaunchRestoresCaption(t *testing.T) {
	for _, goos := range []string{"windows", "darwin", "linux"} {
		a := withRoots(&app{pages: []*page{stub("推荐", 1)}, winFS: true})
		a.restoreLaunchWindow(goos)
		a.resumeLaunch(nil)
		tt := newTester(a)
		tt.Frame()
		if goos == "windows" {
			if a.fullScreen() || a.theater || a.buttonsHide {
				t.Fatal("relaunch left Windows caption buttons hidden")
			}
		} else if !a.fullScreen() {
			t.Fatalf("%s lost native fullscreen restoration", goos)
		}
	}
}

// #504: relaunchUpdated and hideToTray must synchronously flush debounced
// settings before the updated process starts or an installer terminates a
// tray-hidden app.
func TestRelaunchUpdatedAndHideToTrayFlushPendingSettings(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	factory, _ := fakeTrayFactory()
	a := withRoots(&app{
		pages:   []*page{stub("推荐", 1)},
		newTray: factory,
	})
	a.loadSettings(file)

	// Queue a debounced setting change without calling flushSettings manually.
	a.autoNext = true
	a.setVolume(0.65, false)
	a.saveSettings()

	origRelaunch := relaunchApp
	t.Cleanup(func() { relaunchApp = origRelaunch })

	var sawFlushed bool
	relaunchApp = func(_ ...string) {
		raw, err := os.ReadFile(file)
		if err != nil {
			return
		}
		var s settings
		if json.Unmarshal(raw, &s) == nil && s.AutoNext && s.Volume == 0.65 {
			sawFlushed = true
		}
	}
	a.relaunchUpdated()
	if !sawFlushed {
		t.Fatal("relaunchUpdated did not flush pending debounced settings before relaunching")
	}

	// Queue another debounced setting change and hide to tray.
	a.closeToTray = true
	a.setVolume(0.45, false)
	a.saveSettings()
	if !a.hideToTray() {
		t.Fatal("hideToTray returned false")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read settings after hideToTray: %v", err)
	}
	var s settings
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("unmarshal settings after hideToTray: %v", err)
	}
	if !s.CloseToTray || s.Volume != 0.45 {
		t.Fatalf("hideToTray did not flush pending settings: closeToTray=%v volume=%v", s.CloseToTray, s.Volume)
	}
}

func TestEdgeTurboReleaseParallelRangeAndFailover(t *testing.T) {
	// 2.5 MiB fake Windows binary starting with "MZ" to trigger 4-way Range download.
	const payloadSize = 2*1024*1024 + 512*1024
	payload := make([]byte, payloadSize)
	payload[0], payload[1] = 'M', 'Z'
	for i := 2; i < len(payload); i++ {
		payload[i] = byte((i * 31) & 0xff)
	}

	var rangeCalls, headCalls int
	var edgeTokenSeen string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/gh/latest":
			edgeTokenSeen = r.Header.Get("X-Edge-Token")
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{
				"tag_name":"v0.3.20",
				"body":"- Edge parallel update",
				"assets":[{"name":"XoDouyin.exe","browser_download_url":"https://github.com/Kian0-cell/MyDouyin/releases/download/v0.3.20/XoDouyin.exe","size":%d}]
			}`, payloadSize)
		case "/gh/dl/v0.3.20/XoDouyin.exe":
			w.Header().Set("Accept-Ranges", "bytes")
			if r.Method == http.MethodHead {
				headCalls++
				w.Header().Set("Content-Length", fmt.Sprint(payloadSize))
				return
			}
			rng := r.Header.Get("Range")
			if rng == "" {
				w.Header().Set("Content-Length", fmt.Sprint(payloadSize))
				_, _ = w.Write(payload)
				return
			}
			rangeCalls++
			var s, e int
			if _, err := fmt.Sscanf(rng, "bytes=%d-%d", &s, &e); err != nil || s < 0 || e >= payloadSize || e < s {
				http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, payloadSize))
			w.Header().Set("Content-Length", fmt.Sprint(e-s+1))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[s : e+1])
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	orig := media.GetEdgeConfig()
	defer func() {
		media.SetEdgeConfig(orig.Enabled, orig.BaseURL, orig.Token, orig.VideoMode)
	}()
	media.SetEdgeConfig(true, srv.URL, "test-tok", "smart")

	latestOK, edgeLatest, _ := media.EdgeReleaseEndpoints("", "")
	if !latestOK || edgeLatest != srv.URL+"/gh/latest" {
		t.Fatalf("EdgeReleaseEndpoints = (%v, %q)", latestOK, edgeLatest)
	}
	p, st, err := fetchGitHubReleasePayload(context.Background(), media.EdgeHTTPClient(), edgeLatest, true)
	if err != nil || st != http.StatusOK || p.TagName != "v0.3.20" || edgeTokenSeen != "test-tok" {
		t.Fatalf("fetchGitHubReleasePayload = (%+v, %d, %v), tok=%q", p, st, err, edgeTokenSeen)
	}

	target := filepath.Join(t.TempDir(), "XoDouyin.exe")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	var lastDone, lastTotal int64
	if err := downloadAndReplaceRelease(context.Background(), srv.Client(), "v0.3.20", "XoDouyin.exe", "", payloadSize, target, func(done, total int64) {
		lastDone, lastTotal = done, total
	}); err != nil {
		t.Fatalf("downloadAndReplaceRelease: %v", err)
	}
	if rangeCalls < 3 {
		t.Fatalf("expected Range bandwidth probe + parallel Range downloads via Edge: headCalls=%d rangeCalls=%d", headCalls, rangeCalls)
	}
	if lastDone != payloadSize || lastTotal != payloadSize {
		t.Fatalf("progress = (%d, %d), want %d", lastDone, lastTotal, payloadSize)
	}
	got, err := os.ReadFile(target)
	if err != nil || len(got) != payloadSize || got[0] != 'M' || got[1] != 'Z' || string(got[payloadSize-32:]) != string(payload[payloadSize-32:]) {
		t.Fatalf("downloaded binary corrupted: len=%d err=%v", len(got), err)
	}

	// Verify reject non-MZ payload before overwriting .exe.
	badTarget := filepath.Join(t.TempDir(), "Bad.exe")
	_ = os.WriteFile(badTarget, []byte("keep-original"), 0o755)
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "<html>403 error</html>")
	}))
	defer badSrv.Close()
	if err := downloadAndReplaceFile(context.Background(), badSrv.Client(), badSrv.URL+"/x.exe", 0, badTarget, nil); err == nil {
		t.Fatal("expected non-MZ payload to be rejected")
	}
	if origData, _ := os.ReadFile(badTarget); string(origData) != "keep-original" {
		t.Fatalf("failed download modified existing exe: %q", origData)
	}
}

func TestInstallUpdateJumpsDirectlyToLatestVersion(t *testing.T) {
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
	tt := newTester(a)
	drain := func(until func() bool, what string) {
		deadline := time.After(2 * time.Second)
		for !until() {
			select {
			case fn := <-a.posted:
				fn()
				tt.Frame()
			case <-deadline:
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}

	origRelaunch := relaunchApp
	t.Cleanup(func() { relaunchApp = origRelaunch })
	var relaunched bool
	relaunchApp = func(_ ...string) { relaunched = true }

	var installed []string
	var serverVer = "0.3.11"
	a.upd.check = func(context.Context) (*release, error) {
		v := serverVer
		return &release{
			Version: v,
			Notes:   "- 发布 " + v,
			install: func(_ context.Context, progress func(done, total int64)) error {
				installed = append(installed, v)
				progress(100, 100)
				return nil
			},
		}, nil
	}

	// Earlier check cached 0.3.11, then 0.3.12 was published before the user clicked update.
	a.checkUpdate(false)
	drain(func() bool { return a.upd.found != nil && a.upd.found.Version == "0.3.11" }, "cached 0.3.11")
	serverVer = "0.3.12"

	a.upd.dialogOpen = true
	tt.Frame()
	if err := tt.Click("更新并重启"); err != nil {
		t.Fatal(err)
	}
	drain(func() bool { return relaunched }, "relaunch into 0.3.12")

	if len(installed) != 1 || installed[0] != "0.3.12" {
		t.Fatalf("installed versions = %v, want [0.3.12] directly without hopping through 0.3.11", installed)
	}
	if a.upd.found == nil || a.upd.found.Version != "0.3.12" || !a.upd.ready {
		t.Fatalf("unexpected final update state: found=%+v ready=%v", a.upd.found, a.upd.ready)
	}
}

func TestUpdateRecheckSupersedesReadyAndDialogRefresh(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
	tt := newTester(a)
	drain := func(until func() bool, what string) {
		deadline := time.After(2 * time.Second)
		for !until() {
			select {
			case fn := <-a.posted:
				fn()
				tt.Frame()
			case <-deadline:
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}

	serverVer := "0.3.11"
	a.upd.check = func(context.Context) (*release, error) {
		v := serverVer
		return &release{Version: v, Notes: "- " + v}, nil
	}
	a.upd.found = &release{Version: "0.3.11", Notes: "- 0.3.11"}
	a.upd.ready = true
	a.upd.checkedAt = time.Now().Add(-updateStaleAfter - time.Minute)
	tt.Frame()

	// Opening the update dialog after the cache goes stale should refresh to 0.3.12 and clear ready.
	serverVer = "0.3.12"
	if err := tt.Click("有新版本 v0.3.11"); err != nil {
		t.Fatal(err)
	}
	drain(func() bool { return a.upd.found != nil && a.upd.found.Version == "0.3.12" && !a.upd.checking }, "stale dialog refresh to 0.3.12")
	if a.upd.ready {
		t.Fatal("ready flag should clear when a newer release supersedes the staged one")
	}
	if !tt.HasText("发现新版本 v0.3.12") || !tt.HasText("更新并重启") {
		t.Fatalf("dialog did not switch to 0.3.12: %q", tt.Texts())
	}
}

func TestReleaseDownloadSourcesH2AndDistinctHosts(t *testing.T) {
	t.Parallel()
	directURL := "https://xo.976896.xyz/mydouyin/releases/v0.3.54/XoDouyin.exe"
	sources := buildReleaseDownloadSources(&http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone()}, "v0.3.54", "XoDouyin.exe", directURL)
	if len(sources) < 3 {
		t.Fatalf("expected R2 + mainland H2 accelerators, got %d sources", len(sources))
	}
	var sawR2, sawGhProxy bool
	for _, s := range sources {
		if tr, ok := s.client.Transport.(*http.Transport); ok {
			h2Disabled := !tr.ForceAttemptHTTP2 || (tr.TLSNextProto != nil && len(tr.TLSNextProto) == 0)
			if h2Disabled {
				t.Fatalf("source %s has HTTP/2 disabled: ForceAttemptHTTP2=%v TLSNextProto=%v", s.url, tr.ForceAttemptHTTP2, tr.TLSNextProto)
			}
		}
		switch sourceHostKey(s.url) {
		case "xo.976896.xyz":
			sawR2 = true
		case "gh-proxy.org":
			sawGhProxy = true
		}
	}
	if !sawR2 || !sawGhProxy {
		t.Fatalf("expected both xo.976896.xyz and gh-proxy.org in swarm sources: sawR2=%v sawGhProxy=%v", sawR2, sawGhProxy)
	}
}

func TestInstallerNameUsesXoDouyin(t *testing.T) {
	t.Parallel()
	if got := installerName("windows", "amd64", "0.3.55"); got != "xodouyin-setup-0.3.55-amd64.exe" {
		t.Fatalf("windows installerName = %q", got)
	}
	if got := installerName("darwin", "arm64", "0.3.55"); got != "xodouyin-0.3.55-arm64.dmg" {
		t.Fatalf("darwin installerName = %q", got)
	}
	if got := installerName("linux", "amd64", "0.3.55"); got != "xodouyin_0.3.55_amd64.deb" {
		t.Fatalf("linux installerName = %q", got)
	}
}

func TestProbeReleaseDownloadRejectsStaleSizeMismatch(t *testing.T) {
	t.Parallel()
	const staleSize = 62852096
	const freshSize = 64457728
	staleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-511/%d", staleSize))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(make([]byte, 512))
	}))
	defer staleSrv.Close()
	freshSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-511/%d", freshSize))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(make([]byte, 512))
	}))
	defer freshSrv.Close()

	sources := []releaseDownloadSource{
		{url: staleSrv.URL + "/XoDouyin.exe", client: staleSrv.Client()},
		{url: freshSrv.URL + "/XoDouyin.exe", client: freshSrv.Client()},
	}
	tot, ar, ranked := probeReleaseDownload(context.Background(), sources, freshSize)
	if tot != freshSize || !ar || len(ranked) != 1 || ranked[0] != 1 {
		t.Fatalf("probeReleaseDownload = (tot=%d ar=%v ranked=%v), want fresh source idx 1 only", tot, ar, ranked)
	}
}
