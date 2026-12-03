package tiktok

import (
	"io"
	"strings"
	"testing"
)

func TestDownloadProgressReader(t *testing.T) {
	var gotDone, gotTotal int64
	r := &downloadProgressReader{
		r:     strings.NewReader("video-data"),
		total: 10,
		progress: func(done, total int64) {
			gotDone, gotTotal = done, total
		},
	}
	b, err := io.ReadAll(r)
	if err != nil || string(b) != "video-data" {
		t.Fatalf("read %q, %v", b, err)
	}
	if gotDone != 10 || gotTotal != 10 {
		t.Fatalf("progress %d/%d", gotDone, gotTotal)
	}
}
