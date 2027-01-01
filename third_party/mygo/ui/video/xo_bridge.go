package video

import "sync/atomic"

// XoFramePacket mirrors xo_player::session::XoFramePacket (C-ABI flat struct).
type XoFramePacket struct {
	State      uint32
	Width      uint32
	Height     uint32
	DurationUs int64
	PositionUs int64
	IntervalUs int64
	NTHandle   uintptr
	NativeID   uint64
	FrameSeq   uint64
}

// XoPlayerBridge lets our embedded native Rust xo-player DLL (xo_core.dll 0.8.0+)
// power 100% of Windows video/audio playback: Media Foundation DXVA decode,
// HLS (.m3u8) & HTTP-FLV live streaming via custom Rust IMFByteStream,
// synchronized Dual-Track DASH, D3D11 10/14-Tap 4K Super-Resolution onto
// zero-copy NT shared surfaces, and WASAPI 10-band EQ / WSOLA tempo A/V sync.
type XoPlayerBridge interface {
	Enabled() bool
	Open(url string) uint64
	OpenDual(videoURL, audioURL string) uint64
	OpenMemory(data []byte) uint64
	Close(id uint64)
	Play(id uint64)
	Pause(id uint64)
	Seek(id uint64, posUs int64)
	SetRateMilli(id uint64, rateMilli uint32)
	SetVolumeMilli(id uint64, volMilli uint32)
	SetMuted(id uint64, muted bool)
	SetLoop(id uint64, loop bool)
	Poll(id uint64) (XoFramePacket, bool)
	ReadBack(id uint64, dst []byte) (w, h, n int, ok bool)
}

var xoBridge atomic.Pointer[xoBridgeHolder]

type xoBridgeHolder struct {
	b XoPlayerBridge
}

// SetXoPlayerBridge registers the native Rust xo-player session bridge used by
// video.Open / video.OpenURL on Windows when enabled.
func SetXoPlayerBridge(b XoPlayerBridge) {
	if b == nil {
		xoBridge.Store(nil)
		return
	}
	xoBridge.Store(&xoBridgeHolder{b: b})
}

func activeXoBridge() XoPlayerBridge {
	h := xoBridge.Load()
	if h == nil || h.b == nil || !h.b.Enabled() {
		return nil
	}
	return h.b
}
