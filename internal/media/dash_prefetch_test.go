package media

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func BenchmarkDASHSequentialNextSegment(b *testing.B) {
	videoFile, audioFile, vInitR, vIdxR, aInitR, aIdxR := buildSynthDASHFiles()
	var requests atomic.Int64
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		time.Sleep(25 * time.Millisecond)
		switch r.URL.Path {
		case "/video.m4s":
			http.ServeContent(w, r, "video.m4s", time.Time{}, bytes.NewReader(videoFile))
		case "/audio.m4s":
			http.ServeContent(w, r, "audio.m4s", time.Time{}, bytes.NewReader(audioFile))
		default:
			http.NotFound(w, r)
		}
	}))
	defer cdn.Close()

	makeSrc := func() *DASHSource {
		return &DASHSource{
			Video: DASHTrack{
				URLs:       []string{cdn.URL + "/video.m4s"},
				InitRange:  vInitR,
				IndexRange: vIdxR,
				Width:      1920,
				Height:     1080,
				Bandwidth:  8000000,
				Codecs:     "avc1.640028",
			},
			Audio: &DASHTrack{
				URLs:       []string{cdn.URL + "/audio.m4s"},
				InitRange:  aInitR,
				IndexRange: aIdxR,
				Bandwidth:  128000,
				Codecs:     "mp4a.40.2",
			},
			ForceMuxedFMP4: true,
		}
	}

	var seg1WaitNS atomic.Int64
	b.ReportAllocs()
	for range b.N {
		b.StopTimer()
		proxy := &streamProxy{routes: map[string]*proxyRoute{}, client: cdn.Client()}
		m3u8URL, release, err := proxy.registerOptions(context.Background(), "", StreamOptions{
			Client: cdn.Client(),
			DASH:   makeSrc(),
		}, true)
		if err != nil {
			b.Fatal(err)
		}
		base := strings.TrimSuffix(m3u8URL, "stream.m3u8")
		r0, err := http.Get(base + "seg_0.m4s")
		if err != nil {
			release()
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, r0.Body)
		r0.Body.Close()
		// Simulate player decoding segment 0 for 40 ms before requesting segment 1.
		time.Sleep(40 * time.Millisecond)

		b.StartTimer()
		t0 := time.Now()
		r1, err := http.Get(base + "seg_1.m4s")
		if err != nil {
			b.StopTimer()
			release()
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, r1.Body)
		r1.Body.Close()
		seg1WaitNS.Add(time.Since(t0).Nanoseconds())
		b.StopTimer()
		release()
	}
	b.ReportMetric(float64(seg1WaitNS.Load())/(1000*float64(b.N)), "us/seg1-wait")
}

func TestDASHPrefetchesNextMuxedSegment(t *testing.T) {
	videoFile, audioFile, vInitR, vIdxR, aInitR, aIdxR := buildSynthDASHFiles()
	var seg1Hits atomic.Int64
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/video.m4s" {
			seg1Hits.Add(1)
			http.ServeContent(w, r, "video.m4s", time.Time{}, bytes.NewReader(videoFile))
			return
		}
		if r.URL.Path == "/audio.m4s" {
			http.ServeContent(w, r, "audio.m4s", time.Time{}, bytes.NewReader(audioFile))
			return
		}
		http.NotFound(w, r)
	}))
	defer cdn.Close()

	proxy := &streamProxy{routes: map[string]*proxyRoute{}, client: cdn.Client()}
	m3u8URL, release, err := proxy.registerOptions(context.Background(), "", StreamOptions{
		Client: cdn.Client(),
		DASH: &DASHSource{
			Video: DASHTrack{
				URLs:       []string{cdn.URL + "/video.m4s"},
				InitRange:  vInitR,
				IndexRange: vIdxR,
				Width:      1920,
				Height:     1080,
				Bandwidth:  8000000,
				Codecs:     "avc1.640028",
			},
			Audio: &DASHTrack{
				URLs:       []string{cdn.URL + "/audio.m4s"},
				InitRange:  aInitR,
				IndexRange: aIdxR,
				Bandwidth:  128000,
				Codecs:     "mp4a.40.2",
			},
			ForceMuxedFMP4: true,
		},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	base := strings.TrimSuffix(m3u8URL, "stream.m3u8")
	r0, err := http.Get(base + "seg_0.m4s")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, r0.Body)
	r0.Body.Close()

	// Wait briefly for background prefetch of seg_1.m4s to finish.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && seg1Hits.Load() < 3 {
		time.Sleep(5 * time.Millisecond)
	}
	beforeSeg1 := seg1Hits.Load()
	r1, err := http.Get(base + "seg_1.m4s")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(r1.Body)
	r1.Body.Close()
	if err != nil || r1.StatusCode != http.StatusOK || len(body) == 0 {
		t.Fatalf("seg_1.m4s failed: status=%d len=%d err=%v", r1.StatusCode, len(body), err)
	}
	if seg1Hits.Load() != beforeSeg1 {
		t.Fatalf("seg_1.m4s fetched video upstream again instead of hitting prefetch cache: before=%d after=%d", beforeSeg1, seg1Hits.Load())
	}
}
