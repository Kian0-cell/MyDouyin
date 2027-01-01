package video

import (
	"math"
	"sync/atomic"
	"time"
)

// SupportedFPSPresets lists the selectable target frame rates (0 = auto/native).
var SupportedFPSPresets = []int{0, 25, 30, 50, 60, 90, 120}

var (
	targetFPS      atomic.Int32  // 0 = adaptive native (24/25/30/50/60/90/120/144fps)
	activeVideoFPS atomic.Uint64 // math.Float64bits of the currently playing video's detected FPS
)

// NormalizeTargetFPS clamps an arbitrary integer to a supported preset (0, 25, 30, 50, 60, 90, 120).
func NormalizeTargetFPS(fps int) int {
	if fps <= 0 {
		return 0
	}
	best := 60
	bestDist := 1 << 30
	for _, p := range SupportedFPSPresets[1:] {
		d := fps - p
		if d < 0 {
			d = -d
		}
		if d < bestDist {
			bestDist = d
			best = p
		}
	}
	return best
}

// SetTargetFPS configures the video presentation frame rate target:
// 0 = adaptive native (automatically locks to 24/25/30/50/60/90/120/144fps),
// or an explicit cap/target such as 25, 30, 50, 60, 90, or 120 FPS.
func SetTargetFPS(fps int) {
	targetFPS.Store(int32(NormalizeTargetFPS(fps)))
}

// GetTargetFPS returns the configured target FPS (0 = adaptive native).
func GetTargetFPS() int {
	return int(targetFPS.Load())
}

// ActiveVideoFPS returns the live detected frame rate of the active video player (0 if unknown).
func ActiveVideoFPS() float64 {
	return math.Float64frombits(activeVideoFPS.Load())
}

func setActiveVideoFPS(fps float64) {
	if fps < 1 || fps > 240 || math.IsNaN(fps) || math.IsInf(fps, 0) {
		return
	}
	activeVideoFPS.Store(math.Float64bits(fps))
}

var standardFrameRates = [...]float64{24, 25, 30, 48, 50, 60, 90, 120, 144}

// snapStandardFPS snaps a measured frame rate to standard broadcast/web rates
// (24, 25, 30, 48, 50, 60, 90, 120, 144) when within 8% so 24.98->25,
// 29.97->30, 59.94->60, 119.88->120 without jitter.
func snapStandardFPS(raw float64) float64 {
	if raw < 5 || raw > 240 || math.IsNaN(raw) || math.IsInf(raw, 0) {
		return 60
	}
	best := 0.0
	bestRel := 0.081
	for _, std := range standardFrameRates {
		if rel := math.Abs(raw-std) / std; rel < bestRel {
			bestRel = rel
			best = std
		}
	}
	if best > 0 {
		return best
	}
	return math.Round(raw)
}

// pacingInterval computes the optimal Nyquist half-frame polling interval for
// Media Foundation / frame-server engines so 24/25/30fps videos avoid wasteful
// wakeups and 2-3 pulldown judder while 60/90/120fps videos never drop frames.
func pacingInterval(detectedFPS float64, target int) time.Duration {
	fps := detectedFPS
	if fps < 10 || fps > 240 || math.IsNaN(fps) {
		fps = 60
	}
	if target > 0 {
		if float64(target) < fps {
			fps = float64(target)
		} else if detectedFPS <= 0 {
			fps = float64(target)
		}
	}
	// Poll at 3x for >=45fps (50/60/90/120fps) and 2x for 24/25/30fps so
	// 2K/4K 60fps frames present within <=5ms of PTS with zero beat judder.
	mult := 2.0
	if fps >= 45 {
		mult = 3.0
	}
	d := time.Duration(float64(time.Second) / (fps * mult))
	const (
		minInterval = 2500 * time.Microsecond
		maxInterval = 20 * time.Millisecond
	)
	if d < minInterval {
		return minInterval
	}
	if d > maxInterval {
		return maxInterval
	}
	return d
}
