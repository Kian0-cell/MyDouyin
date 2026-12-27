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
	SuperResUltra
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
	superRes2K       atomic.Bool
	superResSplit    atomic.Bool
	superResGen      atomic.Uint64
	superResStats    atomic.Value // SuperResStats
)

func init() {
	superResStrength.Store(int32(SuperResMedium))
	superRes2K.Store(true) // Default ON: upscale 1K/1080P AND 2K (1440P) all the way to 4K!
	superResGen.Store(1)
	superResStats.Store(SuperResStats{Backend: "未启用"})
}

func bumpSuperResGen() {
	superResGen.Add(1)
}

func superResGeneration() uint64 {
	return superResGen.Load()
}

// SetSuperResSplitCompare toggles live side-by-side split-screen comparison
// (left = original untouched video, right = enhanced super-resolution output).
func SetSuperResSplitCompare(on bool) {
	if superResSplit.Swap(on) != on {
		bumpSuperResGen()
	}
}

// GetSuperResSplitCompare reports whether split-screen comparison is enabled.
func GetSuperResSplitCompare() bool {
	return superResSplit.Load()
}

// SetSuperResUpscale2K controls whether 2K (1440p) videos are also upscaled to 4K
// via D3D11 VSR (true by default). When false, 2K videos stay at native 2K + 1x CAS.
func SetSuperResUpscale2K(on bool) {
	if superRes2K.Swap(on) != on {
		bumpSuperResGen()
	}
}

// GetSuperResUpscale2K reports whether 2K -> 4K hardware upscaling is enabled.
func GetSuperResUpscale2K() bool {
	return superRes2K.Load()
}

// SetSuperResMode changes the live built-in GPU super-resolution mode.
// Changes apply seamlessly on the next rendered video frame (even while paused).
func SetSuperResMode(m SuperResMode) {
	if SuperResMode(superResMode.Swap(int32(m))) != m {
		bumpSuperResGen()
	}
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
	if s < SuperResLight || s > SuperResUltra {
		s = SuperResMedium
	}
	if SuperResStrength(superResStrength.Swap(int32(s))) != s {
		bumpSuperResGen()
	}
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
	case SuperResUltra:
		return "极致"
	default:
		return "标准"
	}
}

func strengthCASParams(s SuperResStrength) (sharpness, detailGain, edgeWarp, vibrance float32) {
	switch s {
	case SuperResLight:
		return 0.50, 0.45, 0.65, 0.04
	case SuperResStrong:
		return 0.94, 1.25, 1.50, 0.10
	case SuperResUltra:
		return 1.08, 1.65, 1.85, 0.12
	default:
		return 0.76, 0.85, 1.12, 0.07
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
	case long >= 1100:
		return "720P"
	default:
		return fmt.Sprintf("%dP", min(w, h))
	}
}

// vsrOutputSize computes a hardware-upscaled output size capped at 4K
// (3840x2160 / 2160x3840) while keeping even dimensions and exact aspect ratio.
// Supports BOTH <=1080P (up to 2x -> 2K/4K) AND 2K/1440P (1.5x -> 4K) when
// SetSuperResUpscale2K(true) (the default). Already-4K sources stay at native
// 4K and receive lightweight 1x GPU FidelityFX CAS detail sharpening.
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
	// Already 4K or above: keep native 4K resolution (+ 1x GPU CAS sharpening).
	if long >= maxLong || short >= maxShort {
		return w, h
	}
	// Optional 1080P-only cap for low-power integrated GPUs when user disables 2K->4K.
	if !superRes2K.Load() && (long >= 2200 || short >= 1200) {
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
	// Align output dimensions to 16-pixel macroblock boundaries so D3D11
	// VideoProcessor, NVIDIA RTX VSR, and cross-device DXGI shared textures
	// never hit row-pitch / stride shearing on ultrawide mobile recordings.
	outW := ((int(float64(w)*scale+0.5) + 8) &^ 15)
	outH := ((int(float64(h)*scale+0.5) + 8) &^ 15)
	if outW < 16 {
		outW = 16
	}
	if outH < 16 {
		outH = 16
	}
	if long == w {
		if outW > maxLong {
			outW = maxLong
		}
		if outH > maxShort {
			outH = maxShort
		}
	} else {
		if outH > maxLong {
			outH = maxLong
		}
		if outW > maxShort {
			outW = maxShort
		}
	}
	return outW, outH
}
