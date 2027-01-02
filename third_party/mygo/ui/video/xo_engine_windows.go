//go:build windows && (amd64 || arm64)

package video

import (
	"errors"
	"fmt"
	"image"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/egoist/mygo/internal/media"
	"github.com/egoist/mygo/internal/scene"
	"github.com/egoist/mygo/ui"
)

// Pure-Rust Windows video/audio playback engine (xo-player 0.9.0).
// Classic Go mfEngine has been completely removed on Windows: 100% of local
// files, HTTP/HTTPS VOD, loopback proxy streams, HLS (.m3u8) live/VOD, HTTP-FLV
// live streams, Dual-Track DASH (Bilibili/YouTube), and in-memory OpenData run
// natively on Rust xo-player (DXVA hardware decode + custom Rust IMFByteStream +
// D3D11 10/14-Tap 4K Super-Resolution onto zero-copy NT shared surfaces + WASAPI
// 10-band EQ / WSOLA pitch-preserving tempo + Audio-Master A/V sync).

const unseenIdleThreshold = 2 * time.Second

type xoEngine struct {
	bridge XoPlayerBridge
	src    source
	id     uint64

	mu       sync.Mutex
	wake     func()
	player   *ui.VideoPlayer
	onUnseen func()
	closed   bool
	playing  bool
	loop     bool
	muted    bool
	rate     float64
	vol      float64

	hadFrame    bool
	lastSeq     uint64
	lastPkt     XoFramePacket
	// High-resolution monotonic interpolated playhead clock so 60/120/144/240Hz
	// danmaku animation glides smoothly at native monitor refresh rate instead of
	// stepping in 33ms/41ms video-frame jumps.
	clockPos       time.Duration
	clockAt        time.Time
	clockInit      bool
	lastReportedUs int64
	seekHoldSeq    uint64
	seekHoldUntil  time.Time
	surfaces       map[uint64]*scene.Surface // keyed by NativeID; holds duplicated NT handles owned by Go GC
	stopTicker     chan struct{}
	lastFrameAt    atomic.Int64
	unseen         atomic.Bool
}

func newEngine(s source) (media.Engine, error) {
	b := activeXoBridge()
	if b == nil {
		return nil, fmt.Errorf("%w: xo-player Rust engine (xo_core.dll) not loaded", ErrUnsupported)
	}
	var id uint64
	switch {
	case len(s.data) > 0:
		id = b.OpenMemory(s.data)
	case s.url != "" && s.audioURL != "":
		id = b.OpenDual(s.url, s.audioURL)
	case s.url != "":
		id = b.Open(s.url)
	default:
		return nil, errors.New("video: empty media source")
	}
	if id == 0 {
		return nil, errors.New("video: xo-player failed to open media session")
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
	e.lastFrameAt.Store(time.Now().UnixNano())
	go e.wakePump()
	return e, nil
}

type waitXoBridge interface {
	Wait(id, lastSeq uint64, lastState, timeoutMs uint32) (pkt XoFramePacket, ok bool, supported bool)
}

func (e *xoEngine) wakePump() {
	var seenSeq uint64
	var seenState uint32

	handlePacket := func(pkt XoFramePacket, wake func()) {
		now := time.Now()
		e.mu.Lock()
		if !e.closed {
			e.lastPkt = pkt
			e.syncClockLocked(pkt, now)
		}
		e.mu.Unlock()
		if pkt.FrameSeq != seenSeq || pkt.State != seenState {
			seenSeq = pkt.FrameSeq
			seenState = pkt.State
			if wake != nil {
				wake()
			}
		}
	}

	checkUnseen := func(playing bool, onUnseen func()) {
		if playing {
			lastNs := e.lastFrameAt.Load()
			if lastNs > 0 && time.Since(time.Unix(0, lastNs)) > unseenIdleThreshold {
				if e.unseen.CompareAndSwap(false, true) && onUnseen != nil {
					go onUnseen()
				}
			}
		}
	}

	// #4 Event-driven zero-polling wakeup: block on Rust Condvar until a new
	// video frame or state transition arrives (with 200ms heartbeat for unseen check).
	if wb, hasWait := e.bridge.(waitXoBridge); hasWait {
		for {
			select {
			case <-e.stopTicker:
				return
			default:
			}
			e.mu.Lock()
			if e.closed {
				e.mu.Unlock()
				return
			}
			id := e.id
			wake := e.wake
			playing := e.playing
			onUnseen := e.onUnseen
			e.mu.Unlock()

			checkUnseen(playing, onUnseen)

			pkt, ok, supported := wb.Wait(id, seenSeq, seenState, 200)
			if !supported {
				break
			}
			if !ok {
				// Session closed or removed on Rust side; exit cleanly if Go closed too.
				e.mu.Lock()
				closed := e.closed
				e.mu.Unlock()
				if closed {
					return
				}
				select {
				case <-e.stopTicker:
					return
				case <-time.After(10 * time.Millisecond):
				}
				continue
			}
			// Refresh wake callback in case SetWake was called while Wait blocked.
			e.mu.Lock()
			if e.closed {
				e.mu.Unlock()
				return
			}
			wake = e.wake
			e.mu.Unlock()
			handlePacket(pkt, wake)
		}
	}

	// Fallback 4ms ticker only for unit-test stub bridges that don't implement Wait().
	ticker := time.NewTicker(4 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-e.stopTicker:
			return
		case <-ticker.C:
			e.mu.Lock()
			if e.closed {
				e.mu.Unlock()
				return
			}
			id := e.id
			wake := e.wake
			playing := e.playing
			onUnseen := e.onUnseen
			e.mu.Unlock()

			checkUnseen(playing, onUnseen)

			pkt, ok := e.bridge.Poll(id)
			if !ok {
				continue
			}
			handlePacket(pkt, wake)
		}
	}
}

func (e *xoEngine) SetWake(wake func()) {
	e.mu.Lock()
	e.wake = wake
	e.mu.Unlock()
}

func (e *xoEngine) bindPlayer(p *ui.VideoPlayer) {
	e.mu.Lock()
	e.player = p
	e.mu.Unlock()
}

func (e *xoEngine) unseenNow() bool {
	return e.unseen.Load()
}

func (e *xoEngine) setOnUnseen(fn func()) {
	e.mu.Lock()
	e.onUnseen = fn
	e.mu.Unlock()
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
	e.mu.Unlock()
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
	if len(e.surfaces) > 8 {
		clear(e.surfaces)
	}
	e.surfaces[nativeID] = surf
	return surf
}

func (e *xoEngine) publishLiveStats(pkt XoFramePacket) {
	if pkt.IntervalUs > 0 {
		fps := snapStandardFPS(1_000_000.0 / float64(pkt.IntervalUs))
		setActiveVideoFPS(fps)
	}
	if pkt.Width > 0 && pkt.Height > 0 {
		mode := GetSuperResMode()
		strength := GetSuperResStrength()
		w, h := int(pkt.Width), int(pkt.Height)
		tag := formatResTag(w, h)
		if mode != SuperResOff {
			badge := fmt.Sprintf("Xo Rust 10-Tap %s", tag)
			backend := fmt.Sprintf("Xo Rust D3D11 10-Tap 极速 (%s)", strengthLabel(strength))
			if GetSuperResTap14() || strength == SuperResUltra {
				badge = fmt.Sprintf("Xo Rust 14-Tap 旗舰 %s", tag)
				backend = "Xo Rust D3D11 14-Tap 旗舰 4K (双轴 Lanczos3 + HDR10)"
			}
			setActiveSuperResStats(SuperResStats{
				Active:    true,
				Mode:      mode,
				Strength:  strength,
				InW:       w,
				InH:       h,
				OutW:      w,
				OutH:      h,
				CASActive: true,
				Badge:     badge,
				Backend:   backend,
			})
		} else {
			setActiveSuperResStats(SuperResStats{
				Active:   false,
				Mode:     SuperResOff,
				Strength: strength,
				InW:      w,
				InH:      h,
				OutW:     w,
				OutH:     h,
				Backend:  "Xo Rust 原生直出",
			})
		}
	}
}

func (e *xoEngine) Frame(t time.Time) (media.Picture, bool, bool) {
	e.lastFrameAt.Store(time.Now().UnixNano())
	e.unseen.Store(false)

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return media.Picture{}, false, false
	}
	id := e.id
	e.mu.Unlock()

	pkt, ok := e.bridge.Poll(id)
	if !ok {
		return media.Picture{}, false, false
	}

	now := time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return media.Picture{}, false, false
	}
	e.lastPkt = pkt
	e.syncClockLocked(pkt, now)

	if pkt.NTHandle == 0 || pkt.Width == 0 || pkt.Height == 0 || pkt.NativeID == 0 {
		return media.Picture{}, false, false
	}

	surf := e.dupSurfaceLocked(pkt.NTHandle, pkt.NativeID)
	if surf == nil {
		return media.Picture{}, false, false
	}

	changed := pkt.FrameSeq != e.lastSeq
	if changed || !e.hadFrame {
		e.publishLiveStats(pkt)
	}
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
	id := e.id
	closed := e.closed
	curW, curH := int(e.lastPkt.Width), int(e.lastPkt.Height)
	e.mu.Unlock()
	if closed || id == 0 {
		return nil
	}
	need := curW * curH * 4
	if need <= 0 || need > 3840*2160*4 {
		need = 3840 * 2160 * 4
	}
	buf := make([]byte, need)
	w, h, n, ok := e.bridge.ReadBack(id, buf)
	if !ok || w <= 0 || h <= 0 || n < w*h*4 {
		return nil
	}
	y0 := max(0, min(h-1, int(math.Floor(y0Frac*float64(h)))))
	y1 := max(y0+1, min(h, int(math.Ceil(y1Frac*float64(h)))))
	bh := y1 - y0
	if maxW > 0 && w > maxW {
		dstW := maxW
		dstH := max(1, (bh*dstW+w/2)/w)
		out := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
		for dy := range dstH {
			sy := y0 + (dy*bh)/dstH
			srow := sy * w * 4
			drow := dy * out.Stride
			for dx := range dstW {
				sx := (dx * w) / dstW
				si := srow + sx*4
				di := drow + dx*4
				out.Pix[di] = buf[si]
				out.Pix[di+1] = buf[si+1]
				out.Pix[di+2] = buf[si+2]
				out.Pix[di+3] = buf[si+3]
			}
		}
		return out
	}
	out := image.NewRGBA(image.Rect(0, 0, w, bh))
	srcStart := y0 * w * 4
	srcEnd := y1 * w * 4
	copy(out.Pix, buf[srcStart:srcEnd])
	return out
}

func (e *xoEngine) Interval() time.Duration {
	e.mu.Lock()
	us := e.lastPkt.IntervalUs
	e.mu.Unlock()
	if us <= 0 {
		return 16667 * time.Microsecond
	}
	return time.Duration(us) * time.Microsecond
}

type sessionErrorBridge interface {
	SessionError(id uint64) string
}

func (e *xoEngine) State() (media.State, error) {
	e.mu.Lock()
	pkt := e.lastPkt
	id := e.id
	e.mu.Unlock()
	switch pkt.State {
	case 1:
		return media.Ready, nil
	case 2:
		return media.Buffering, nil
	case 3:
		return media.Ended, nil
	case 4:
		if id != 0 {
			if eb, ok := e.bridge.(sessionErrorBridge); ok {
				if msg := eb.SessionError(id); msg != "" {
					return media.Failed, fmt.Errorf("xo-player: %s", msg)
				}
			}
		}
		return media.Failed, errors.New("xo-player: playback failed")
	default:
		return media.Loading, nil
	}
}

func (e *xoEngine) Size() (int, int) {
	e.mu.Lock()
	w, h := int(e.lastPkt.Width), int(e.lastPkt.Height)
	e.mu.Unlock()
	return w, h
}

func (e *xoEngine) Duration() time.Duration {
	e.mu.Lock()
	us := e.lastPkt.DurationUs
	e.mu.Unlock()
	if us <= 0 {
		return 0
	}
	return time.Duration(us) * time.Microsecond
}

func (e *xoEngine) extrapolatedLocked(now time.Time) time.Duration {
	if !e.clockInit {
		if e.lastPkt.PositionUs <= 0 {
			return 0
		}
		return time.Duration(e.lastPkt.PositionUs) * time.Microsecond
	}
	pos := e.clockPos
	if e.playing && e.lastPkt.State == 1 && !e.clockAt.IsZero() {
		dt := now.Sub(e.clockAt)
		if dt > 0 {
			// Cap unrefreshed extrapolation so a temporary stall doesn't run away far ahead.
			if dt > 250*time.Millisecond {
				dt = 250 * time.Millisecond
			}
			rate := e.rate
			if rate <= 0 {
				rate = 1.0
			}
			pos += time.Duration(float64(dt) * rate)
		}
	}
	if e.lastPkt.DurationUs > 0 {
		dur := time.Duration(e.lastPkt.DurationUs) * time.Microsecond
		if pos > dur {
			pos = dur
		}
	}
	if pos < 0 {
		pos = 0
	}
	return pos
}

func (e *xoEngine) syncClockLocked(pkt XoFramePacket, now time.Time) {
	if pkt.PositionUs < 0 {
		return
	}
	if !e.seekHoldUntil.IsZero() {
		if pkt.FrameSeq == e.seekHoldSeq && now.Before(e.seekHoldUntil) {
			// Ignore stale pre-seek packets while Rust is executing SetCurrentPosition + fast-skip.
			return
		}
		e.seekHoldUntil = time.Time{}
	}
	reported := time.Duration(pkt.PositionUs) * time.Microsecond
	if !e.clockInit {
		if pkt.State == 1 || pkt.PositionUs > 0 {
			e.clockPos = reported
			e.clockAt = now
			e.clockInit = true
			e.lastReportedUs = pkt.PositionUs
		}
		return
	}
	if pkt.State == 3 {
		// Ended: freeze cleanly at reported end position
		e.clockPos = reported
		e.clockAt = now
		e.lastReportedUs = pkt.PositionUs
		return
	}
	if pkt.PositionUs == e.lastReportedUs {
		return
	}
	e.lastReportedUs = pkt.PositionUs
	if !e.playing || pkt.State != 1 {
		e.clockPos = reported
		e.clockAt = now
		return
	}
	est := e.extrapolatedLocked(now)
	diff := reported - est
	if diff > 120*time.Millisecond || diff < -120*time.Millisecond {
		// Seek, loop wrap, or live discontinuity: snap cleanly.
		e.clockPos = reported
		e.clockAt = now
		return
	}
	// Smooth phase-lock without ever stepping backwards (eliminates danmaku micro-jitter!).
	next := est + diff/4
	if next < est {
		next = est
	}
	e.clockPos = next
	e.clockAt = now
}

func (e *xoEngine) Position() time.Duration {
	now := time.Now()
	e.mu.Lock()
	pos := e.extrapolatedLocked(now)
	e.mu.Unlock()
	return pos
}

func (e *xoEngine) Play() {
	now := time.Now()
	e.mu.Lock()
	if !e.playing {
		e.clockAt = now
	}
	e.playing = true
	id := e.id
	e.mu.Unlock()
	if id != 0 {
		e.bridge.Play(id)
	}
}

func (e *xoEngine) Pause() {
	now := time.Now()
	e.mu.Lock()
	if e.playing && e.clockInit {
		e.clockPos = e.extrapolatedLocked(now)
		e.clockAt = now
	}
	e.playing = false
	id := e.id
	e.mu.Unlock()
	if id != 0 {
		e.bridge.Pause(id)
	}
}

func (e *xoEngine) Seek(d time.Duration) {
	if d < 0 {
		d = 0
	}
	now := time.Now()
	e.mu.Lock()
	e.clockPos = d
	e.clockAt = now
	e.clockInit = true
	e.lastReportedUs = d.Microseconds()
	e.seekHoldSeq = e.lastPkt.FrameSeq
	e.seekHoldUntil = now.Add(800 * time.Millisecond)
	id := e.id
	e.mu.Unlock()
	if id != 0 {
		e.bridge.Seek(id, d.Microseconds())
	}
}

func (e *xoEngine) SetLoop(loop bool) {
	e.mu.Lock()
	e.loop = loop
	id := e.id
	e.mu.Unlock()
	if id != 0 {
		e.bridge.SetLoop(id, loop)
	}
}

func (e *xoEngine) SetRate(r float64) {
	if math.IsNaN(r) || math.IsInf(r, 0) || r <= 0 {
		return
	}
	now := time.Now()
	e.mu.Lock()
	if e.clockInit {
		e.clockPos = e.extrapolatedLocked(now)
		e.clockAt = now
	}
	e.rate = r
	id := e.id
	e.mu.Unlock()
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
	e.mu.Unlock()
	if id != 0 {
		e.bridge.SetVolumeMilli(id, uint32(math.Round(v*1000)))
	}
}

func (e *xoEngine) SetMuted(m bool) {
	e.mu.Lock()
	e.muted = m
	id := e.id
	e.mu.Unlock()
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
	clear(e.surfaces)
	close(e.stopTicker)
	e.mu.Unlock()

	if id != 0 {
		e.bridge.Close(id)
	}
	return nil
}
