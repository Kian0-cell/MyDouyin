//go:build windows && (amd64 || arm64)

package video

import (
	"sync"
	"testing"
	"time"
)

type stubXoBridge struct {
	mu       sync.Mutex
	nextID   uint64
	lastURL  string
	lastDual [2]string
	lastMem  []byte
	closed   []uint64
	volMilli uint32
}

func (b *stubXoBridge) Enabled() bool { return true }
func (b *stubXoBridge) Open(url string) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	b.lastURL = url
	return b.nextID
}
func (b *stubXoBridge) OpenDual(videoURL, audioURL string) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	b.lastDual = [2]string{videoURL, audioURL}
	return b.nextID
}
func (b *stubXoBridge) OpenMemory(data []byte) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	b.lastMem = append([]byte(nil), data...)
	return b.nextID
}
func (b *stubXoBridge) Close(id uint64) {
	b.mu.Lock()
	b.closed = append(b.closed, id)
	b.mu.Unlock()
}
func (b *stubXoBridge) Play(uint64)                  {}
func (b *stubXoBridge) Pause(uint64)                 {}
func (b *stubXoBridge) Seek(uint64, int64)           {}
func (b *stubXoBridge) SetRateMilli(uint64, uint32)  {}
func (b *stubXoBridge) SetVolumeMilli(_ uint64, v uint32) {
	b.mu.Lock()
	b.volMilli = v
	b.mu.Unlock()
}
func (b *stubXoBridge) SetMuted(uint64, bool) {}
func (b *stubXoBridge) SetLoop(uint64, bool)  {}
func (b *stubXoBridge) Poll(uint64) (XoFramePacket, bool) {
	return XoFramePacket{State: 1, Width: 1920, Height: 1080, DurationUs: 60_000_000, IntervalUs: 16_667}, true
}
func (b *stubXoBridge) ReadBack(uint64, []byte) (int, int, int, bool) { return 0, 0, 0, false }

func TestPureRustXoEngineHandlesHLSFLVDualDASHAndMemory(t *testing.T) {
	stub := &stubXoBridge{}
	SetXoPlayerBridge(stub)
	defer SetXoPlayerBridge(nil)

	// 1. HLS (.m3u8) live stream routes directly to Rust xo-player (no Go mfEngine!)
	vpHLS, err := OpenURL("https://live.example.com/room/index.m3u8")
	if err != nil {
		t.Fatalf("OpenURL HLS failed: %v", err)
	}
	if stub.lastURL != "https://live.example.com/room/index.m3u8" {
		t.Fatalf("expected HLS URL routed to xo-player, got %q", stub.lastURL)
	}
	SetVolumeBoost(vpHLS, 2.5)
	if stub.volMilli != 2500 {
		t.Fatalf("expected 2500milli boost, got %d", stub.volMilli)
	}
	vpHLS.Close()

	// 2. HTTP-FLV live stream routes directly to Rust xo-player
	vpFLV, err := OpenURL("http://127.0.0.1:9999/live/stream.flv")
	if err != nil {
		t.Fatalf("OpenURL FLV failed: %v", err)
	}
	if stub.lastURL != "http://127.0.0.1:9999/live/stream.flv" {
		t.Fatalf("expected FLV URL routed to xo-player, got %q", stub.lastURL)
	}
	vpFLV.Close()

	// 3. Synchronized Dual-Track DASH routes directly to Rust xo-player
	vpDual, err := OpenDualURL("https://bili.example/video.m4s", "https://bili.example/audio.m4s")
	if err != nil {
		t.Fatalf("OpenDualURL failed: %v", err)
	}
	if stub.lastDual[0] != "https://bili.example/video.m4s" || stub.lastDual[1] != "https://bili.example/audio.m4s" {
		t.Fatalf("unexpected Dual DASH URLs: %+v", stub.lastDual)
	}
	vpDual.Close()

	// 4. In-memory OpenData routes directly to Rust xo-player
	vpMem, err := OpenData([]byte{0, 0, 0, 16, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0})
	if err != nil {
		t.Fatalf("OpenData failed: %v", err)
	}
	if len(stub.lastMem) != 16 {
		t.Fatalf("expected 16-byte memory payload, got %d", len(stub.lastMem))
	}
	vpMem.Close()
	time.Sleep(15 * time.Millisecond)
}
