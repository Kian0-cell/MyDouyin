package app

import (
	"path/filepath"
	"testing"
)

func TestDownloadRoot(t *testing.T) {
	custom := filepath.Join(t.TempDir(), "moved-downloads")
	a := &app{downloadDir: custom}
	got, err := a.downloadRoot()
	if err != nil || got != filepath.Clean(custom) {
		t.Fatalf("custom download root = %q, %v", got, err)
	}

	a.downloadDir = ""
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	got, err = a.downloadRoot()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(got) != "Downloads" {
		t.Fatalf("default download root = %q", got)
	}
}

func TestDownloadProgressText(t *testing.T) {
	for _, tc := range []struct {
		done, total int64
		want        string
	}{
		{512 << 10, 2 << 20, "下载中 25% · 512 KB / 2.0 MB"},
		{512 << 10, -1, "下载中 512 KB"},
		{3 << 20, 2 << 20, "下载中 100% · 3.0 MB / 2.0 MB"},
	} {
		if got := downloadProgressText(tc.done, tc.total); got != tc.want {
			t.Errorf("downloadProgressText(%d, %d) = %q, want %q", tc.done, tc.total, got, tc.want)
		}
	}
}
