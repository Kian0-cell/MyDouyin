package video

import (
	"fmt"
	"sync/atomic"
)

// SuperResMode selects built-in hardware GPU super-resolution inside the native
// video player (no external mpv window required).
type SuperResMode int32

const (
	// SuperResOff keeps native 1x decoding with zero extra GPU work.
	SuperResOff SuperResMode = iota
	// SuperResAuto probes the host GPU automatically: NVIDIA RTX VSR -> Intel VSR
	// -> AMD / generic D3D11 2x Optimal-Quality VideoProcessor, followed by GPU
	// FidelityFX CAS adaptive sharpening & micro-contrast detail recovery.
	SuperResAuto
	// SuperResRTX requests NVIDIA RTX Video Super Resolution + GPU CAS (Windows D3D11).
	SuperResRTX
	// SuperResIntel requests Intel Video Super Resolution + GPU CAS (Windows D3D11).
	SuperResIntel
	// SuperResHQ requests universal D3D11 2x Optimal-Quality + GPU CAS sharpening.
	SuperResHQ
)

// SuperResStrength controls the GPU FidelityFX CAS & detail enhancement intensity.
type SuperResStrength int32

const (
	SuperResLight SuperResStrength = iota
	SuperResMedium
	SuperResStrong
)

// SuperResStats describes the live hardware super-resolution pipeline currently
// processing frames on the host GPU, surfaced as a real-time badge in the player UI.
type SuperResStats struct {
	Active    bool
	Mode      SuperResMode
	Strength  SuperResStrength
	InW, InH  int
	OutW, OutH int
	CASActive bool
	Badge     string
	Backend   string
}

var (
	superResMode     atomic.Int32
	superResStrength atomic.Int32
	superResStats    atomic.Value // SuperResStats
)

func init() {
	superResStrength.Store(int32(SuperResMedium))
	superResStats.Store(SuperResStats{Backend: "未启用"})
}

// SetSuperResMode changes the live built-in GPU super-resolution mode.
// Changes apply seamlessly on the next rendered video frame.
func SetSuperResMode(m SuperResMode) {
	superResMode.Store(int32(m))
	if m == SuperResOff {
		superResStats.Store(SuperResStats{
			Mode:     SuperResOff,
			Strength: GetSuperResStrength(),
			Backend:  "未启用",
		})
	}
}

// GetSuperResMode returns the current built-in GPU super-resolution mode.
func GetSuperResMode() SuperResMode {
	return SuperResMode(superResMode.Load())
}

// SetSuperResStrength changes the live GPU CAS sharpening & detail recovery intensity.
func SetSuperResStrength(s SuperResStrength) {
	if s < SuperResLight || s > SuperResStrong {
		s = SuperResMedium
	}
	superResStrength.Store(int32(s))
}

// GetSuperResStrength returns the current GPU CAS sharpening strength.
func GetSuperResStrength() SuperResStrength {
	return SuperResStrength(superResStrength.Load())
}

// ActiveSuperResStats returns a snapshot of the active GPU super-resolution state.
func ActiveSuperResStats() SuperResStats {
	if v, ok := superResStats.Load().(SuperResStats); ok {
		return v
	}
	return SuperResStats{Backend: "未启用"}
}

// ActiveSuperResBackend returns a human-readable description of the active
// hardware super-resolution backend currently running on the host GPU.
func ActiveSuperResBackend() string {
	st := ActiveSuperResStats()
	if st.Backend != "" {
		return st.Backend
	}
	return "未启用"
}

func setActiveSuperResStats(st SuperResStats) {
	superResStats.Store(st)
}

func strengthLabel(s SuperResStrength) string {
	switch s {
	case SuperResLight:
		return "轻度"
	case SuperResStrong:
		return "强效"
	default:
		return "标准"
	}
}

func strengthCASParams(s SuperResStrength) (sharpness, contrast float32) {
	switch s {
	case SuperResLight:
		return 0.48, 0.05
	case SuperResStrong:
		return 1.00, 0.14
	default:
		return 0.80, 0.09
	}
}

func formatResTag(w, h int) string {
	long := max(w, h)
	switch {
	case long >= 3400:
		return "4K"
	case long >= 2200:
		return "2K"
	case long >= 1600:
		return "1080P"
	default:
		return fmt.Sprintf("%dp", min(w, h))
	}
}

// vsrOutputSize computes a 2x upscaled output size for <=1080p sources capped
// at 4K (3840x2160) while keeping even dimensions and aspect ratio.
// Native 2K (1440p) and 4K (2160p) sources stay at native 1x resolution and
// receive lightweight 1x GPU CAS detail sharpening without 2x upscale overhead.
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
