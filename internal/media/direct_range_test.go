package media

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestDirectRangeCachePrefetchesAndServesFromRAM(t *testing.T) {
	t.Parallel()
	const total = 10 << 20 // 10 MiB (2.5 blocks of 4 MiB)
	payload := make([]byte, total)
	for i := range payload {
		payload[i] = byte(i % 251)
	}

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.ServeContent(w, r, "4k.mp4", time.Time{}, bytes.NewReader(payload))
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	route := &proxyRoute{
		source:     srv.URL,
		client:     srv.Client(),
		ctx:        ctx,
		cancel:     cancel,
		headTotal:  total,
		headType:   "video/mp4",
		headRanges: true,
	}
	cache := newDirectRangeCache(route)

	// Read 2.5 MiB inside block 0 (past halfway -> triggers background prefetch of block 1).
	req0 := httptest.NewRequest(http.MethodGet, "/s/tok/stream.mp4", nil)
	req0.Header.Set("Range", "bytes=0-2621439")
	w0 := httptest.NewRecorder()
	if !cache.serve(ctx, w0, req0) || w0.Code != http.StatusPartialContent {
		t.Fatalf("req0 served=%v HTTP=%d", true, w0.Code)
	}
	if !bytes.Equal(w0.Body.Bytes(), payload[:2621440]) {
		t.Fatal("req0 payload mismatch")
	}

	// Wait briefly for block 1 prefetch to complete.
	deadline := time.Now().Add(2 * time.Second)
	for hits.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	beforeBlock1 := hits.Load()

	// Read start of block 1 (4 MiB .. 5 MiB) -> must hit RAM without extra upstream request.
	req1 := httptest.NewRequest(http.MethodGet, "/s/tok/stream.mp4", nil)
	req1.Header.Set("Range", "bytes=4194304-5242879")
	w1 := httptest.NewRecorder()
	if !cache.serve(ctx, w1, req1) || w1.Code != http.StatusPartialContent {
		t.Fatalf("req1 HTTP=%d", w1.Code)
	}
	if !bytes.Equal(w1.Body.Bytes(), payload[4194304:5242880]) {
		t.Fatal("req1 payload mismatch")
	}
	if hits.Load() != beforeBlock1 {
		t.Fatalf("block 1 caused extra upstream fetch: before=%d after=%d", beforeBlock1, hits.Load())
	}
}
