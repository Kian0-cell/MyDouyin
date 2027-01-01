package media

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCanDirectAndTransportXoRelayGuards(t *testing.T) {
	pubMP4 := "https://cdn.example.com/video/demo.mp4"
	if !canTransportXoRelay(pubMP4, StreamOptions{SplitMP4Audio: true}, true, false) {
		t.Fatal("expected public progressive MP4 VOD with SplitMP4Audio to use Xo transport relay")
	}
	if canTransportXoRelay(pubMP4, StreamOptions{Client: http.DefaultClient}, true, false) {
		t.Fatal("custom opts.Client must stay on Go transport")
	}
	if canTransportXoRelay("https://cdn.example.com/live.m3u8", StreamOptions{}, true, false) {
		t.Fatal("HLS playlist with Go-side transforms should not use transport relay")
	}
	if canTransportXoRelay("http://127.0.0.1:8080/a.mp4", StreamOptions{}, true, true) {
		t.Fatal("private/loopback stream must not use Xo SSRF-guarded relay")
	}
	if canDirectXoRelay(pubMP4, StreamOptions{DecryptKey: make([]byte, 16)}, true) {
		t.Fatal("CENC encrypted stream must stay on Go decryptor")
	}
	if canDirectXoRelay("https://cdn.example.com/stream.flv", StreamOptions{}, true) {
		t.Fatal("FLV stream must stay on Go FLV remuxer")
	}
	if !canDirectXoRelay("https://cdn.example.com/audio/track.m4a", StreamOptions{}, true) {
		t.Fatal("clean public audio VOD should use direct Xo relay")
	}
}

func TestXoRelayRoundTripperForwardsRangeAndFallsBack(t *testing.T) {
	var gotRange string
	xoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRange = r.Header.Get("Range")
		if r.URL.Path == "/fail" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Range", "bytes 0-3/10")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("RUST"))
	}))
	defer xoSrv.Close()

	baseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("GO-FALLBACK"))
	}))
	defer baseSrv.Close()

	origURL := baseSrv.URL + "/video.mp4"
	rt := &xoRelayRoundTripper{
		matchURL: origURL,
		xoURL:    xoSrv.URL + "/media/s1",
		base:     baseSrv.Client().Transport,
	}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, origURL, nil)
	req.Header.Set("Range", "bytes=0-3")
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip via Xo failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "RUST" || gotRange != "bytes=0-3" {
		t.Fatalf("unexpected Xo relay result: body=%q range=%q", string(body), gotRange)
	}
	if resp.Request == nil || resp.Request.URL.String() != origURL {
		t.Fatalf("expected preserved original Request URL %q, got %v", origURL, resp.Request)
	}

	// Verify 502 from Xo transparently falls back to Go base transport.
	rtFail := &xoRelayRoundTripper{
		matchURL: origURL,
		xoURL:    xoSrv.URL + "/fail",
		base:     baseSrv.Client().Transport,
	}
	req2, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, origURL, nil)
	resp2, err := rtFail.RoundTrip(req2)
	if err != nil {
		t.Fatalf("RoundTrip fallback failed: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if !strings.EqualFold(string(body2), "GO-FALLBACK") {
		t.Fatalf("expected GO-FALLBACK on 502, got %q", string(body2))
	}
}
