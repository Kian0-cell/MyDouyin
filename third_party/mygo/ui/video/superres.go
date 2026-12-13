package video

import "sync/atomic"

// SuperResMode selects built-in hardware GPU super-resolution inside the native
// video player (no external mpv window required).
type SuperResMode int32

const (
	// SuperResOff keeps native 1x decoding with zero extra GPU work.
	SuperResOff SuperResMode = iota
	// SuperResAuto probes the host GPU automatically: NVIDIA RTX VSR -> Intel VSR
	// -> AMD / generic D3D11 2x Optimal-Quality VideoProcessor + edge enhancement.
	SuperResAuto
	// SuperResRTX requests NVIDIA RTX Video Super Resolution (Windows D3D11VPP).
	SuperResRTX
	// SuperResIntel requests Intel Video Super Resolution (Windows D3D11VPP).
	SuperResIntel
	// SuperResHQ requests universal D3D11 2x Optimal-Quality + hardware edge sharpening.
	SuperResHQ
)

var (
	superResMode    atomic.Int32
	superResBackend atomic.Value // string
)

func init() {
	superResBackend.Store("未启用")
}

// SetSuperResMode changes the live built-in GPU super-resolution mode.
// Changes apply seamlessly on the next rendered video frame.
func SetSuperResMode(m SuperResMode) {
	superResMode.Store(int32(m))
	if m == SuperResOff {
		superResBackend.Store("未启用")
	}
}

// GetSuperResMode returns the current built-in GPU super-resolution mode.
func GetSuperResMode() SuperResMode {
	return SuperResMode(superResMode.Load())
}

// ActiveSuperResBackend returns a human-readable description of the active
// hardware super-resolution backend currently running on the host GPU.
func ActiveSuperResBackend() string {
	if v, ok := superResBackend.Load().(string); ok && v != "" {
		return v
	}
	return "未启用"
}

func setActiveSuperResBackend(label string) {
	superResBackend.Store(label)
}

// vsrOutputSize computes a 2x upscaled output size for <=1080p sources capped
// at 4K (3840x2160) while keeping even dimensions and aspect ratio.
// Native 2K (1440p) and 4K (2160p) sources bypass VSR and play at native 1x so
// high-bitrate 2K/4K playback stays silky smooth with zero extra GPU load.
func vsrOutputSize(w, h int) (int, int) {
	if w <= 0 || h <= 0 {
		return w, h
	}
	maxLong := 3840
	maxShort := 2160
	long, short := w, h
	if h > w {
		long, short = h, w
	}
	// Already 2K (1440p) or 4K (2160p): keep native resolution for zero-stutter playback.
	if long >= 2200 || short >= 1200 {
		return w, h
	}
	scale := 2.0
	if float64(long)*scale > float64(maxLong) {
		scale = float64(maxLong) / float64(long)
	}
	if float64(short)*scale > float64(maxShort) {
		scale = float64(maxShort) / float64(short)
	}
	if scale <= 1.05 {
		return w, h
	}
	outW := (int(float64(w)*scale+0.5) + 1) &^ 1
	outH := (int(float64(h)*scale+0.5) + 1) &^ 1
	return outW, outH
}
