package dy

import (
	"io"
	"strings"
	"testing"
)

func TestDownloadProgressReader(t *testing.T) {
	var gotDone, gotTotal int64
	reads := 0
	r := &downloadProgressReader{
		r:     strings.NewReader("progress"),
		total: 8,
		progress: func(done, total int64) {
			gotDone, gotTotal = done, total
			reads++
		},
	}
	b, err := io.ReadAll(r)
	if err != nil || string(b) != "progress" {
		t.Fatalf("read %q, %v", b, err)
	}
	if reads == 0 || gotDone != 8 || gotTotal != 8 {
		t.Fatalf("progress %d/%d after %d reads", gotDone, gotTotal, reads)
	}
}
