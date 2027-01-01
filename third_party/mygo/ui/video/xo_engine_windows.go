//go:build windows && (amd64 || arm64)

package video

import (
	"errors"
	"image"
	"math"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/egoist/mygo/internal/media"
	"github.com/egoist/mygo/internal/scene"
	"github.com/egoist/mygo/ui"
)

// xoEngine implements media.Engine backed directly by our self-developed Rust
// xo-player playback loop (MF DXVA hardware decode + D3D11 10/14-Tap 4K HLSL
// super-resolution into a 3-slot NT-handle shared BGRA ring + WASAPI 10-band EQ
// & WSOLA pitch-preserving tempo + Audio-Master A/V Sync clock).
//
// If an exotic container/stream fails to initialize before the first frame, it
// transparently fails over in-place to the classic Go mfEngine so playback never
// breaks.
type xoEngine struct {
	bridge XoPlayerBridge
	src    source
	id     uint64

	mu       sync.Mutex
	fallback media.Engine // non-nil only if xo-player failed before first frame and fell back
	wake     func()
	player   *ui.VideoPlayer
	onUnseen func()
	closed   bool
	playing  bool
	loop     bool
	muted    bool
	rate     float64
	vol      float64

	hadFrame   bool
	lastSeq    uint64
	lastPkt    XoFramePacket
	surfaces   map[uint64]*scene.Surface // keyed by NativeID; holds duplicated NT handles owned by Go GC
	stopTicker chan struct{}
	unseen     atomic.Bool
}

func tryNewXoEngine(s source) (media.Engine, bool) {
	// Only take over URL/file streams when xo-player bridge is active.
	// Skip HLS (.m3u8) playlists for now so MF/HLS playlists stay on the battle-tested HLS pipeline.
	if s.url == "" || s.data != nil {
		return nil, false
	}
	lower := strings.ToLower(s.url)
	if strings.Contains(lower, ".m3u8") {
		return nil, false
	}
	b := activeXoBridge()
	if b == nil {
		return nil, false
	}
	id := b.Open(s.url)
	if id == 0 {
		return nil, false
	}
	e := &xoEngine{
		bridge:     b,
		src:        s,
		id:         id,
		playing:    true,
		rate:       1.0,
		vol:        1.0,
		surfaces:   make(map[uint64]*scene.Surface, 4),
		stopTicker: make(chan struct{}),
	}
	go e.wakePump()
	return e, true
}

func (e *xoEngine) wakePump() {
	ticker := time.NewTicker(8 * time.Millisecond)
	defer ticker.Stop()
	var seenSeq uint64
	var seenState uint32
	for {
		select {
		case <-e.stopTicker:
			return
		case <-ticker.C:
			e.mu.Lock()
			if e.closed || e.fallback != nil {
				e.mu.Unlock()
				return
			}
			id := e.id
			wake := e.wake
			e.mu.Unlock()

			pkt, ok := e.bridge.Poll(id)
			if !ok {
				continue
			}
			if pkt.FrameSeq != seenSeq || pkt.State != seenState {
				seenSeq = pkt.FrameSeq
				seenState = pkt.State
				if wake != nil {
					wake()
				}
			}
		}
	}
}

func (e *xoEngine) activateFallbackLocked() media.Engine {
	if e.fallback != nil {
		return e.fallback
	}
	if e.id != 0 {
		e.bridge.Close(e.id)
		e.id = 0
	}
	fb, err := newMFEngine(e.src)
	if err != nil {
		return nil
	}
	e.fallback = fb
	if e.wake != nil {
		fb.SetWake(e.wake)
	}
	fb.SetLoop(e.loop)
	fb.SetRate(e.rate)
	fb.SetVolume(min(1.0, e.vol))
	fb.SetMuted(e.muted)
	if e.playing {
		fb.Play()
	} else {
		fb.Pause()
	}
	if t, ok := fb.(unseenTracker); ok && e.player != nil {
		t.bindPlayer(e.player)
		if e.onUnseen != nil {
			t.setOnUnseen(e.onUnseen)
		}
	}
	if e.wake != nil {
		go e.wake()
	}
	return fb
}

func (e *xoEngine) SetWake(wake func()) {
	e.mu.Lock()
	e.wake = wake
	fb := e.fallback
	e.mu.Unlock()
	if fb != nil {
		fb.SetWake(wake)
	}
}

func (e *xoEngine) bindPlayer(p *ui.VideoPlayer) {
	e.mu.Lock()
	e.player = p
	fb := e.fallback
	e.mu.Unlock()
	if fb != nil {
		if t, ok := fb.(unseenTracker); ok {
			t.bindPlayer(p)
		}
	}
}

func (e *xoEngine) unseenNow() bool {
	e.mu.Lock()
	fb := e.fallback
	e.mu.Unlock()
	if fb != nil {
		if t, ok := fb.(unseenTracker); ok {
			return t.unseenNow()
		}
	}
	return e.unseen.Load()
}

func (e *xoEngine) setOnUnseen(fn func()) {
	e.mu.Lock()
	e.onUnseen = fn
	fb := e.fallback
	e.mu.Unlock()
	if fb != nil {
		if t, ok := fb.(unseenTracker); ok {
			t.setOnUnseen(fn)
		}
	}
}

func (e *xoEngine) bindBoostPlayer(_ *ui.VideoPlayer) {}

func (e *xoEngine) setVolumeBoost(v float64) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return
	}
	v = max(0, min(4.0, v))
	e.mu.Lock()
	e.vol = v
	id := e.id
	fb := e.fallback
	e.mu.Unlock()
	if fb != nil {
		if vb, ok := fb.(volumeBooster); ok {
			vb.setVolumeBoost(v)
		} else {
			fb.SetVolume(min(1.0, v))
		}
		return
	}
	if id != 0 {
		e.bridge.SetVolumeMilli(id, uint32(math.Round(v*1000)))
	}
}

func (e *xoEngine) dupSurfaceLocked(ntHandle uintptr, nativeID uint64) *scene.Surface {
	if surf, ok := e.surfaces[nativeID]; ok {
		return surf
	}
	// Duplicate the Rust-owned NT handle so Go's scene.Surface owns its own kernel
	// handle lifecycle and can safely outlive XoPlayerSessionClose while the GPU draws.
	curProc, err := syscall.GetCurrentProcess()
	if err != nil {
		return nil
	}
	var dup syscall.Handle
	const duplicateSameAccess = 0x2
	if err := syscall.DuplicateHandle(curProc, syscall.Handle(ntHandle), curProc, &dup, 0, false, duplicateSameAccess); err != nil {
		return nil
	}
	surf := &scene.Surface{
		Format:   scene.SurfaceBGRA,
		Native:   uintptr(dup),
		NativeID: nativeID,
	}
	runtime.AddCleanup(surf, func(h uintptr) {
		_ = syscall.CloseHandle(syscall.Handle(h))
	}, uintptr(dup))
	// Keep ring map bounded to at most 8 cached handles (resizes drop old ones)
	if len(e.surfaces) > 8 {
		clear(e.surfaces)
	}
	e.surfaces[nativeID] = surf
	return surf
}

func (e *xoEngine) Frame(t time.Time) (media.Picture, bool, bool) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return media.Picture{}, false, false
	}
	if fb := e.fallback; fb != nil {
		e.mu.Unlock()
		return fb.Frame(t)
	}
	id := e.id
	e.mu.Unlock()

	pkt, ok := e.bridge.Poll(id)
	if !ok {
		return media.Picture{}, false, false
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return media.Picture{}, false, false
	}
	e.lastPkt = pkt

	// Automatic failover: if Rust IMFSourceReader failed before first frame, seamlessly switch to Go mfEngine!
	if pkt.State == 4 && !e.hadFrame {
		if fb := e.activateFallbackLocked(); fb != nil {
			e.mu.Unlock()
			pic, ch, ok := fb.Frame(t)
			e.mu.Lock()
			return pic, ch, ok
		}
		return media.Picture{}, false, false
	}

	if pkt.NTHandle == 0 || pkt.Width == 0 || pkt.Height == 0 || pkt.NativeID == 0 {
		return media.Picture{}, false, false
	}

	surf := e.dupSurfaceLocked(pkt.NTHandle, pkt.NativeID)
	if surf == nil {
		return media.Picture{}, false, false
	}

	changed := pkt.FrameSeq != e.lastSeq
	e.lastSeq = pkt.FrameSeq
	e.hadFrame = true

	return media.Picture{
		Surface: surf,
		W:       int(pkt.Width),
		H:       int(pkt.Height),
		RGBA: func(dst []byte) []byte {
			return e.readBackRGBA(dst)
		},
	}, changed, true
}

func (e *xoEngine) readBackRGBA(dst []byte) []byte {
	e.mu.Lock()
	id := e.id
	w := int(e.lastPkt.Width)
	h := int(e.lastPkt.Height)
	closed := e.closed
	e.mu.Unlock()
	if closed || id == 0 || w <= 0 || h <= 0 {
		return nil
	}
	need := w * h * 4
	if cap(dst) < need {
		dst = make([]byte, need)
	}
	dst = dst[:need]
	rw, rh, n, ok := e.bridge.ReadBack(id, dst)
	if !ok || rw <= 0 || rh <= 0 || n <= 0 {
		return nil
	}
	return dst[:n]
}

func (e *xoEngine) snapshotBandRGBA(y0Frac, y1Frac float64, maxW int) *image.RGBA {
	e.mu.Lock()
	fb := e.fallback
	id := e.id
	closed := e.closed
	e.mu.Unlock()
	if fb != nil {
		if s, ok := fb.(frameSnapshotter); ok {
			return s.snapshotBandRGBA(y0Frac, y1Frac, maxW)
		}
		return nil
	}
	if closed || id == 0 {
		return nil
	}
	buf := make([]byte, 3840*2160*4)
	w, h, n, ok := e.bridge.ReadBack(id, buf)
	if !ok || w <= 0 || h <= 0 || n < w*h*4 {
		return nil
	}
	y0 := max(0, min(h-1, int(math.Floor(y0Frac*float64(h)))))
	y1 := max(y0+1, min(h, int(math.Ceil(y1Frac*float64(h)))))
	bh := y1 - y0
	out := image.NewRGBA(image.Rect(0, 0, w, bh))
	srcStart := y0 * w * 4
	srcEnd := y1 * w * 4
	copy(out.Pix, buf[srcStart:srcEnd])
	return out
}

func (e *xoEngine) Interval() time.Duration {
	e.mu.Lock()
	fb := e.fallback
	us := e.lastPkt.IntervalUs
	e.mu.Unlock()
	if fb != nil {
		return fb.Interval()
	}
	if us <= 0 {
		return 16667 * time.Microsecond
	}
	return time.Duration(us) * time.Microsecond
}

func (e *xoEngine) State() (media.State, error) {
	e.mu.Lock()
	fb := e.fallback
	pkt := e.lastPkt
	had := e.hadFrame
	e.mu.Unlock()
	if fb != nil {
		return fb.State()
	}
	switch pkt.State {
	case 1:
		return media.Ready, nil
	case 2:
		return media.Buffering, nil
	case 3:
		return media.Ended, nil
	case 4:
		if !had {
			return media.Loading, nil // pending automatic failover in Frame()
		}
		return media.Failed, errors.New("xo-player: playback failed")
	default:
		return media.Loading, nil
	}
}

func (e *xoEngine) Size() (int, int) {
	e.mu.Lock()
	fb := e.fallback
	w, h := int(e.lastPkt.Width), int(e.lastPkt.Height)
	e.mu.Unlock()
	if fb != nil {
		return fb.Size()
	}
	return w, h
}

func (e *xoEngine) Duration() time.Duration {
	e.mu.Lock()
	fb := e.fallback
	us := e.lastPkt.DurationUs
	e.mu.Unlock()
	if fb != nil {
		return fb.Duration()
	}
	if us <= 0 {
		return 0
	}
	return time.Duration(us) * time.Microsecond
}

func (e *xoEngine) Position() time.Duration {
	e.mu.Lock()
	fb := e.fallback
	us := e.lastPkt.PositionUs
	e.mu.Unlock()
	if fb != nil {
		return fb.Position()
	}
	if us < 0 {
		return 0
	}
	return time.Duration(us) * time.Microsecond
}

func (e *xoEngine) Play() {
	e.mu.Lock()
	e.playing = true
	id := e.id
	fb := e.fallback
	e.mu.Unlock()
	if fb != nil {
		fb.Play()
		return
	}
	if id != 0 {
		e.bridge.Play(id)
	}
}

func (e *xoEngine) Pause() {
	e.mu.Lock()
	e.playing = false
	id := e.id
	fb := e.fallback
	e.mu.Unlock()
	if fb != nil {
		fb.Pause()
		return
	}
	if id != 0 {
		e.bridge.Pause(id)
	}
}

func (e *xoEngine) Seek(d time.Duration) {
	e.mu.Lock()
	id := e.id
	fb := e.fallback
	e.mu.Unlock()
	if fb != nil {
		fb.Seek(d)
		return
	}
	if id != 0 {
		e.bridge.Seek(id, d.Microseconds())
	}
}

func (e *xoEngine) SetLoop(loop bool) {
	e.mu.Lock()
	e.loop = loop
	id := e.id
	fb := e.fallback
	e.mu.Unlock()
	if fb != nil {
		fb.SetLoop(loop)
		return
	}
	if id != 0 {
		e.bridge.SetLoop(id, loop)
	}
}

func (e *xoEngine) SetRate(r float64) {
	if math.IsNaN(r) || math.IsInf(r, 0) || r <= 0 {
		return
	}
	e.mu.Lock()
	e.rate = r
	id := e.id
	fb := e.fallback
	e.mu.Unlock()
	if fb != nil {
		fb.SetRate(r)
		return
	}
	if id != 0 {
		e.bridge.SetRateMilli(id, uint32(math.Round(r*1000)))
	}
}

func (e *xoEngine) SetVolume(v float64) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return
	}
	v = max(0, min(4.0, v))
	e.mu.Lock()
	e.vol = v
	id := e.id
	fb := e.fallback
	e.mu.Unlock()
	if fb != nil {
		fb.SetVolume(min(1.0, v))
		return
	}
	if id != 0 {
		e.bridge.SetVolumeMilli(id, uint32(math.Round(v*1000)))
	}
}

func (e *xoEngine) SetMuted(m bool) {
	e.mu.Lock()
	e.muted = m
	id := e.id
	fb := e.fallback
	e.mu.Unlock()
	if fb != nil {
		fb.SetMuted(m)
		return
	}
	if id != 0 {
		e.bridge.SetMuted(id, m)
	}
}

func (e *xoEngine) Close() error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	id := e.id
	e.id = 0
	fb := e.fallback
	e.fallback = nil
	close(e.stopTicker)
	e.mu.Unlock()

	if id != 0 {
		e.bridge.Close(id)
	}
	if fb != nil {
		return fb.Close()
	}
	return nil
}
