package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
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
