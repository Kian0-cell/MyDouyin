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

// SuperResTarget controls the hardware upscaling output resolution ceiling.
type SuperResTarget int32

const (
	// SuperResTargetAuto (default): <720P upscales up to 4x->2K, 720P->2K (2x),
	// 1080P->4K (2x), and 2K->4K (1.5x when 2K upscale is enabled).
	SuperResTargetAuto SuperResTarget = iota
	// SuperResTarget2K caps output at 2K (2560x1440): <1K upscales up to 4x->2K,
	// 1080P->2K (1.33x crisp 1:1 on 2K monitors), >=2K stays native + 1x RCAS.
	SuperResTarget2K
	// SuperResTarget4KMax pushes every <4K source (including 480P/540P/720P/1K/2K)
	// up to 4x capped at 4K (3840x2160).
	SuperResTarget4KMax
)

// VideoColorPreset selects lightweight GPU color & eye-care grading applied
// in the same zero-overhead shader pass as D3D11 super-resolution.
type VideoColorPreset int32

const (
	VideoColorStandard VideoColorPreset = iota // 标准原色
	VideoColorVivid                            // 鲜艳通透
	VideoColorCinema                           // 电影质感
	VideoColorEyeCare                          // 深夜护眼（暖色滤蓝光）
)

var (
	superResMode     atomic.Int32
	superResStrength atomic.Int32
	superResTarget   atomic.Int32
	videoColorPreset atomic.Int32
	superRes2K       atomic.Bool
	superResTap14    atomic.Bool
	superResSplit    atomic.Bool
	superResGen      atomic.Uint64
	superResStats    atomic.Value // SuperResStats
)

// SetVideoColorPreset changes the live GPU video color & eye-care preset.
func SetVideoColorPreset(p VideoColorPreset) {
	if p < VideoColorStandard || p > VideoColorEyeCare {
		p = VideoColorStandard
	}
	if VideoColorPreset(videoColorPreset.Swap(int32(p))) != p {
		bumpSuperResGen()
	}
}

// GetVideoColorPreset returns the active GPU video color preset.
func GetVideoColorPreset() VideoColorPreset {
	return VideoColorPreset(videoColorPreset.Load())
}

func init() {
	superResStrength.Store(int32(SuperResMedium))
	superResTarget.Store(int32(SuperResTargetAuto))
	superRes2K.Store(true) // Default ON: upscale 1K/1080P AND 2K (1440P) all the way to 4K!
	superResGen.Store(1)
	superResStats.Store(SuperResStats{Backend: "未启用"})
}

// SetSuperResTarget changes the live output resolution target (Auto 4K / 2K / 4K Max).
func SetSuperResTarget(t SuperResTarget) {
	if t < SuperResTargetAuto || t > SuperResTarget4KMax {
		t = SuperResTargetAuto
	}
	if SuperResTarget(superResTarget.Swap(int32(t))) != t {
		bumpSuperResGen()
	}
}

// GetSuperResTarget returns the current super-resolution target ceiling.
func GetSuperResTarget() SuperResTarget {
	return SuperResTarget(superResTarget.Load())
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

// SetSuperResTap14 selects whether the active Rust xo-player D3D11 super-resolution
// pipeline runs the 14-Tap Dual-Axis Lanczos3 flagship 4K shader instead of 10-Tap,
// and immediately updates the live badge metadata even while paused.
func SetSuperResTap14(on bool) {
	changed := superResTap14.Swap(on) != on
	if changed {
		bumpSuperResGen()
	}
	st := ActiveSuperResStats()
	if st.Active && st.OutW > 0 && st.OutH > 0 {
		tag := formatResTag(st.OutW, st.OutH)
		if on {
			st.Badge = "Xo Rust 14-Tap 旗舰 " + tag
			st.Backend = "Xo Rust D3D11 14-Tap 旗舰 4K (双轴 Lanczos3 + HDR10)"
		} else {
			st.Badge = "Xo Rust 10-Tap " + tag
			st.Backend = "Xo Rust D3D11 10-Tap 极速 (" + strengthLabel(st.Strength) + ")"
		}
		setActiveSuperResStats(st)
	}
}

// GetSuperResTap14 reports whether 14-Tap Flagship 4K super-resolution is active.
func GetSuperResTap14() bool {
	return superResTap14.Load()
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

// vsrOutputSize computes a hardware-upscaled output size honoring the active
// SuperResTarget (Auto 4K / 2K / 4K Max), supporting up to 4x upscaling for
// <720P low-res sources (360P/480P/540P -> 2K/4K), 1K->2K or 1K->4K, and
// 2K->4K while maintaining 16-pixel macroblock alignment and exact aspect ratio.
func vsrOutputSize(w, h int) (int, int) {
	if w <= 0 || h <= 0 {
		return w, h
	}
	target := GetSuperResTarget()
	maxLong, maxShort := 3840, 2160
	if target == SuperResTarget2K {
		maxLong, maxShort = 2560, 1440
	}
	long, short := w, h
	if h > w {
		long, short = h, w
	}
	// Already at or above target resolution: keep native + 1x GPU RCAS sharpening.
	if long >= maxLong || short >= maxShort {
		return w, h
	}
	// Optional 1080P-only cap for low-power integrated GPUs when user disables 2K->4K in Auto mode.
	if target == SuperResTargetAuto && !superRes2K.Load() && (long >= 2200 || short >= 1200) {
		return w, h
	}

	var scale float64
	switch target {
	case SuperResTarget2K:
		// Scale any <2K source (360P/480P/540P/720P/1080P) up to 4x capped at 2K (2560x1440).
		scale = 4.0
	case SuperResTarget4KMax:
		// Scale every <4K source (including 480P/540P/720P/1K/2K) up to 4x capped at 4K.
		scale = 4.0
	default:
		// Smart Auto 4K:
		// - Low-res (<720P: 360P/480P/540P): up to 4x capped at 2K (2560x1440) so
		//   blurry SD/mobile clips jump straight to crisp 1080P/2K!
		// - 720P: 2x -> 2K (2560x1440); 1080P: 2x -> 4K; 2K: 1.5x -> 4K.
		if long < 1100 && short < 680 {
			maxLong, maxShort = 2560, 1440
			scale = 4.0
		} else {
			scale = 2.0
		}
	}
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
