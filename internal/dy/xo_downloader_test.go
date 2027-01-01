package dy

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestExternalDownloaderHookAndLoopbackGuard(t *testing.T) {
	orig := ExternalDownloader
	t.Cleanup(func() { ExternalDownloader = orig })

	called := false
	ExternalDownloader = func(_ context.Context, rawURL, dst string, headers map[string]string, progress func(done, total int64)) error {
		called = true
		if rawURL != "https://cdn.example.com/demo.mp4" {
			t.Errorf("unexpected url: %q", rawURL)
		}
		if headers["Referer"] != "https://www.douyin.com/" {
			t.Errorf("missing douyin referer header: %+v", headers)
		}
		if err := os.WriteFile(dst, []byte("xo-rust-stream"), 0o644); err != nil {
			return err
		}
		if progress != nil {
			progress(14, 14)
		}
		return nil
	}

	c := &Client{}
	dst := filepath.Join(t.TempDir(), "video.mp4")
	var lastDone, lastTotal int64
	if err := c.DownloadContext(context.Background(), "https://cdn.example.com/demo.mp4", dst, func(done, total int64) {
		lastDone, lastTotal = done, total
	}); err != nil {
		t.Fatalf("DownloadContext via ExternalDownloader failed: %v", err)
	}
	if !called || lastDone != 14 || lastTotal != 14 {
		t.Fatalf("external downloader not invoked properly: called=%v progress=(%d,%d)", called, lastDone, lastTotal)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "xo-rust-stream" {
		t.Fatalf("unexpected downloaded bytes: %q err=%v", string(got), err)
	}

	// Loopback URLs (like httptest servers) must bypass ExternalDownloader and stay on Go net/http.
	called = false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("local-go-bytes"))
	}))
	defer srv.Close()

	dst2 := filepath.Join(t.TempDir(), "local.mp4")
	if err := c.DownloadContext(context.Background(), srv.URL+"/local.mp4", dst2, nil); err != nil {
		t.Fatalf("loopback DownloadContext failed: %v", err)
	}
	if called {
		t.Fatalf("ExternalDownloader must not intercept loopback URLs")
	}
	got2, err := os.ReadFile(dst2)
	if err != nil || string(got2) != "local-go-bytes" {
		t.Fatalf("unexpected loopback downloaded bytes: %q err=%v", string(got2), err)
	}

	// Context cancellation returned by ExternalDownloader must NOT fall back to Go net/http.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ExternalDownloader = func(ctx context.Context, _, _ string, _ map[string]string, _ func(done, total int64)) error {
		return errors.New("canceled")
	}
	if err := c.DownloadContext(ctx, "https://cdn.example.com/cancel.mp4", filepath.Join(t.TempDir(), "c.mp4"), nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
