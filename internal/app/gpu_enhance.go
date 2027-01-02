package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"douyin/internal/xo"
	"github.com/egoist/mygo/ui"
	uivideo "github.com/egoist/mygo/ui/video"
)

type gpuVendor string

const (
	gpuNVIDIA  gpuVendor = "nvidia"
	gpuIntel   gpuVendor = "intel"
	gpuAMD     gpuVendor = "amd"
	gpuApple   gpuVendor = "apple"
	gpuUnknown gpuVendor = "unknown"
)

type gpuProfile struct {
	Adapters       []string
	PrimaryName    string
	Vendor         gpuVendor
	SupportsRTX    bool
	SupportsIntel  bool
	Recommended    string // human-readable recommendation
	PresetName     string // preset label
	RecommendedArg string // ready-to-use mpv args (may be filled after shader deploy)
	NeedsCASShader bool
}

// builtinCASShader is a real Contrast-Adaptive Sharpening (CAS-style) GLSL hook
// shader for mpv that works across NVIDIA, AMD, Intel, and Apple Silicon GPUs
// with zero external shader downloads required.
const builtinCASShader = `//!HOOK MAIN
//!BIND HOOKED
//!DESC MyDouyin Built-in CAS Super-Resolution Sharpening

#define SHARPNESS 0.55

vec4 hook() {
    vec2 pt = HOOKED_pt;
    vec3 c = HOOKED_texOff(vec2(0.0, 0.0)).rgb;
    vec3 n = HOOKED_texOff(vec2(0.0, -1.0)).rgb;
    vec3 s = HOOKED_texOff(vec2(0.0,  1.0)).rgb;
    vec3 w = HOOKED_texOff(vec2(-1.0, 0.0)).rgb;
    vec3 e = HOOKED_texOff(vec2( 1.0, 0.0)).rgb;

    vec3 mn = min(c, min(min(n, s), min(w, e)));
    vec3 mx = max(c, max(max(n, s), max(w, e)));
    vec3 amp = clamp(min(mn, 1.0 - mx) / max(mx, vec3(1e-5)), 0.0, 1.0);
    amp = sqrt(amp);
    vec3 weight = -amp * mix(0.125, 0.20, SHARPNESS);
    vec3 sharpened = (c + (n + s + w + e) * weight) / (1.0 + 4.0 * weight);
    return vec4(clamp(sharpened, 0.0, 1.0), HOOKED_texOff(vec2(0.0, 0.0)).a);
}
`

type anime4KShaderSpec struct {
	File string
	URL  string
}

var officialAnime4KShaders = []anime4KShaderSpec{
	{
		File: "Anime4K_Clamp_Highlights.glsl",
		URL:  "https://raw.githubusercontent.com/bloc97/Anime4K/v4.0.1/glsl/Clamp_Highlights/Anime4K_Clamp_Highlights.glsl",
	},
	{
		File: "Anime4K_Restore_CNN_M.glsl",
		URL:  "https://raw.githubusercontent.com/bloc97/Anime4K/v4.0.1/glsl/Restore/Anime4K_Restore_CNN_M.glsl",
	},
	{
		File: "Anime4K_Upscale_CNN_x2_M.glsl",
		URL:  "https://raw.githubusercontent.com/bloc97/Anime4K/v4.0.1/glsl/Upscale/Anime4K_Upscale_CNN_x2_M.glsl",
	},
}

// detectGPUProfile inspects the machine's graphics adapters and chooses the
// highest-quality hardware super-resolution profile supported on this host.
func detectGPUProfile(goos string, adapters []string) gpuProfile {
	p := gpuProfile{
		Adapters: adapters,
		Vendor:   gpuUnknown,
	}
	if len(adapters) > 0 {
		p.PrimaryName = adapters[0]
	}

	// Prefer discrete/capable GPUs over integrated fallbacks when multiple adapters exist.
	for _, raw := range adapters {
		low := strings.ToLower(raw)
		if strings.Contains(low, "nvidia") || strings.Contains(low, "geforce") || strings.Contains(low, "quadro") || strings.Contains(low, "rtx") {
			p.PrimaryName = raw
			p.Vendor = gpuNVIDIA
			if strings.Contains(low, "rtx") {
				p.SupportsRTX = true
			}
			break
		}
	}
	if p.Vendor == gpuUnknown {
		for _, raw := range adapters {
			low := strings.ToLower(raw)
			switch {
			case strings.Contains(low, "apple") && (strings.Contains(low, "m1") || strings.Contains(low, "m2") || strings.Contains(low, "m3") || strings.Contains(low, "m4") || strings.Contains(low, "silicon")):
				p.PrimaryName = raw
				p.Vendor = gpuApple
			case strings.Contains(low, "radeon") || strings.Contains(low, "amd"):
				p.PrimaryName = raw
				p.Vendor = gpuAMD
			case strings.Contains(low, "intel"):
				p.PrimaryName = raw
				p.Vendor = gpuIntel
				if strings.Contains(low, "arc") || strings.Contains(low, "xe") || strings.Contains(low, "ultra") || strings.Contains(low, "uhd") {
					p.SupportsIntel = true
				}
			}
			if p.Vendor != gpuUnknown {
				break
			}
		}
	}

	switch {
	case goos == "windows" && p.SupportsRTX:
		p.PresetName = "RTX 硬件超分"
		p.Recommended = "推荐启用 NVIDIA RTX 视频超分辨率（d3d11vpp 硬件 2× 升频）"
		p.RecommendedArg = "--hwdec=d3d11va --gpu-api=d3d11 --vf=d3d11vpp=scale=2:scaling-mode=nvidia"
	case goos == "windows" && p.SupportsIntel:
		p.PresetName = "Intel VSR 硬件超分"
		p.Recommended = "推荐启用 Intel VSR 硬件视频超分辨率（d3d11vpp 2× 升频）"
		p.RecommendedArg = "--hwdec=d3d11va --gpu-api=d3d11 --vf=d3d11vpp=scale=2:scaling-mode=intel"
	case p.Vendor == gpuApple:
		p.PresetName = "Metal CAS 锐化超分"
		p.Recommended = "推荐启用 Apple Silicon Metal 硬件解码 + 内置 CAS 锐化 + EWA-LanczosSharp"
		p.NeedsCASShader = true
	case p.Vendor == gpuAMD || p.Vendor == gpuNVIDIA:
		p.PresetName = "GPU CAS 锐化超分"
		p.Recommended = "推荐启用 GPU 硬件解码 + 内置 CAS 自适应锐化 + EWA-LanczosSharp 高清升频"
		p.NeedsCASShader = true
	default:
		p.PresetName = "通用 CAS 锐化超分"
		p.Recommended = "推荐启用内置轻量 CAS 锐化超分着色器（零依赖，自动部署）"
		p.NeedsCASShader = true
	}
	return p
}

func appShaderDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "MyDouyin", "shaders")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// ensureBuiltinCASShader writes the embedded CAS super-resolution GLSL shader
// to shaderDir and returns its full path.
func ensureBuiltinCASShader(shaderDir string) (string, error) {
	if err := os.MkdirAll(shaderDir, 0o755); err != nil {
		return "", err
	}
	dst := filepath.Join(shaderDir, "mydouyin_cas_sr.glsl")
	if err := os.WriteFile(dst, []byte(builtinCASShader), 0o644); err != nil {
		return "", err
	}
	return dst, nil
}

// buildCASShaderArgs returns ready-to-use mpv CLI args referencing the built-in CAS shader.
func buildCASShaderArgs(goos, shaderPath string) string {
	quoted := quoteShaderPath(shaderPath)
	if goos == "windows" {
		return "--hwdec=d3d11va --gpu-api=d3d11 --scale=ewa_lanczossharp --cscale=ewa_lanczossharp --glsl-shaders-append=" + quoted
	}
	return "--hwdec=auto-safe --scale=ewa_lanczossharp --cscale=ewa_lanczossharp --glsl-shaders-append=" + quoted
}

// installAnime4KShaders downloads the official Anime4K v4.0.1 CNN shaders into
// shaderDir and returns their absolute paths.
func installAnime4KShaders(ctx context.Context, shaderDir string) ([]string, error) {
	if err := os.MkdirAll(shaderDir, 0o755); err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 25 * time.Second}
	paths := make([]string, 0, len(officialAnime4KShaders))
	for _, spec := range officialAnime4KShaders {
		dst := filepath.Join(shaderDir, spec.File)
		if st, err := os.Stat(dst); err == nil && st.Size() > 256 {
			paths = append(paths, dst)
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.URL, nil)
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("下载 %s 失败: %w", spec.File, err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if resp.StatusCode != http.StatusOK || len(body) < 128 {
			return nil, fmt.Errorf("下载 %s 返回 HTTP %d", spec.File, resp.StatusCode)
		}
		if err := os.WriteFile(dst, body, 0o644); err != nil {
			return nil, err
		}
		paths = append(paths, dst)
	}
	return paths, nil
}

func buildAnime4KArgs(goos string, paths []string) string {
	var b strings.Builder
	if goos == "windows" {
		b.WriteString("--hwdec=d3d11va --gpu-api=d3d11")
	} else {
		b.WriteString("--hwdec=auto-safe")
	}
	for _, p := range paths {
		b.WriteString(" --glsl-shaders-append=")
		b.WriteString(quoteShaderPath(p))
	}
	return b.String()
}

func quoteShaderPath(p string) string {
	norm := filepath.ToSlash(p)
	if strings.ContainsAny(norm, " \t") {
		return `"` + norm + `"`
	}
	return norm
}

func (a *app) ensureGPUProfile() gpuProfile {
	if !a.ext.gpuScanned {
		a.ext.gpuProfile = detectGPUProfile(runtime.GOOS, gpuNames())
		a.ext.gpuScanned = true
	}
	return a.ext.gpuProfile
}

func (a *app) applySuperResMode() {
	m := strings.TrimSpace(a.superResMode)
	if m == "" {
		if runtime.GOOS == "windows" {
			m = "auto"
		} else {
			m = "off"
		}
		a.superResMode = m
	}
	switch m {
	case "auto":
		uivideo.SetSuperResMode(uivideo.SuperResAuto)
	case "rtx":
		uivideo.SetSuperResMode(uivideo.SuperResRTX)
	case "intel":
		uivideo.SetSuperResMode(uivideo.SuperResIntel)
	case "hq":
		uivideo.SetSuperResMode(uivideo.SuperResHQ)
	default:
		uivideo.SetSuperResMode(uivideo.SuperResOff)
	}
	st := strings.TrimSpace(a.superResStrength)
	if st == "" {
		st = "medium"
		a.superResStrength = st
	}
	switch st {
	case "light":
		uivideo.SetSuperResStrength(uivideo.SuperResLight)
	case "strong":
		uivideo.SetSuperResStrength(uivideo.SuperResStrong)
	case "ultra":
		uivideo.SetSuperResStrength(uivideo.SuperResUltra)
	default:
		uivideo.SetSuperResStrength(uivideo.SuperResMedium)
	}
	tg := strings.TrimSpace(a.superResTarget)
	if tg == "" {
		tg = "auto"
		a.superResTarget = tg
	}
	switch tg {
	case "2k":
		uivideo.SetSuperResTarget(uivideo.SuperResTarget2K)
	case "4kmax":
		uivideo.SetSuperResTarget(uivideo.SuperResTarget4KMax)
	default:
		uivideo.SetSuperResTarget(uivideo.SuperResTargetAuto)
	}
	uivideo.SetSuperResUpscale2K(!a.superResSkip2K)
	if m == "off" {
		a.xoPlayerSRMode = "off"
		uivideo.SetSuperResTap14(false)
	} else if normalizeXoPlayerSRMode(a.xoPlayerSRMode) == "tap14" || st == "ultra" {
		a.xoPlayerSRMode = "tap14"
		uivideo.SetSuperResTap14(true)
	} else {
		a.xoPlayerSRMode = "tap10"
		uivideo.SetSuperResTap14(false)
	}
	a.syncXoRustPlayer()
}

const defaultSuperResBadgeOpacity = 0.85

func eqBadgeOpacityPtr(a, b *float64) bool {
	va, vb := defaultSuperResBadgeOpacity, defaultSuperResBadgeOpacity
	if a != nil {
		va = *a
	}
	if b != nil {
		vb = *b
	}
	return int(va*100+0.5) == int(vb*100+0.5)
}

func (a *app) badgeOpacity() float64 {
	if !a.superResBadgeOpacitySet {
		return defaultSuperResBadgeOpacity
	}
	if a.superResBadgeOpacity < 0 {
		return 0
	}
	if a.superResBadgeOpacity > 1 {
		return 1
	}
	return a.superResBadgeOpacity
}

func (a *app) setBadgeOpacity(v float64) {
	if v < 0 {
		v = 0
	} else if v > 1 {
		v = 1
	}
	a.superResBadgeOpacity = v
	a.superResBadgeOpacitySet = true
}

func (a *app) builtinSuperResSettings(c *ui.Context, group func(string, func()), row func(string, string, func())) {
	if runtime.GOOS != "windows" {
		return
	}
	gp := a.ensureGPUProfile()
	if a.superResMode == "" {
		a.applySuperResMode()
	}
	group("内置显卡超分（RTX/D3D11 硬件升频 + 10/14-Tap 边缘收细·RCAS 精修）", func() {
		options := []struct{ id, label string }{
			{"auto", "自动识别显卡（推荐）"},
			{"rtx", "NVIDIA RTX VSR + RCAS"},
			{"intel", "Intel VSR + RCAS"},
			{"hq", "通用 D3D11 + RCAS"},
			{"off", "关闭"},
		}
		labels := make([]string, len(options))
		curLabel := options[0].label
		for i, opt := range options {
			labels[i] = opt.label
			if opt.id == a.superResMode {
				curLabel = opt.label
			}
		}
		row("内置超分引擎", "主窗口直连 RTX/Intel/D3D11 硬件升频，叠加 2D Hessian Anime4K 边缘收细、9-Tap 全向 RCAS 与去噪死区微对比度重建，4K 60fps 清晰锐利且零砂纸颗粒", func() {
			if trSelect(c.Key("builtin-vsr-mode"), &curLabel, labels).Width(185).Label(tl("内置超分引擎")).Changed() {
				for _, opt := range options {
					if opt.label == curLabel {
						a.superResMode = opt.id
						a.applySuperResMode()
						a.saveSettings()
						a.toast = "内置硬件超分已切换为：" + opt.label
						break
					}
				}
			}
		})
		strengthOpts := []struct{ id, label string }{
			{"light", "轻度（10-Tap 自然保真）"},
			{"medium", "标准（10-Tap 超清推荐）"},
			{"strong", "强效（10-Tap 锐利纹理）"},
			{"ultra", "极致（14-Tap 旗舰 4K）"},
		}
		strengthLabels := make([]string, len(strengthOpts))
		curStrength := strengthOpts[1].label
		for i, opt := range strengthOpts {
			strengthLabels[i] = opt.label
			if opt.id == a.superResStrength {
				curStrength = opt.label
			}
		}
		row("超分清晰度与细节档位", "4 档实时切换：轻度/标准/强效在 4K 下走 10-Tap 极速精修锁帧丝滑；「极致」档全程启用 14-Tap 双尺度宽半径层次精修，细节最突出", func() {
			if trSelect(c.Key("builtin-vsr-strength"), &curStrength, strengthLabels).Width(185).Label(tl("超分清晰度档位")).Changed() {
				for _, opt := range strengthOpts {
					if opt.label == curStrength {
						a.superResStrength = opt.id
						a.applySuperResMode()
						a.saveSettings()
						a.toast = "超分清晰度档位已切换为：" + opt.label
						break
					}
				}
			}
		})
		targetOpts := []struct{ id, label string }{
			{"auto", "智能 4K（<1K→2K / 1K·2K→4K）"},
			{"2k", "2K 均衡（<1K·1K→2K 点对点）"},
			{"4kmax", "全拉 4K（低清最高4×直拉4K）"},
		}
		targetLabels := make([]string, len(targetOpts))
		curTarget := targetOpts[0].label
		for i, opt := range targetOpts {
			targetLabels[i] = opt.label
			if opt.id == a.superResTarget {
				curTarget = opt.label
			}
		}
		row("目标超分分辨率", "低清 360P/480P/540P 支持最高 4× 硬件升频与去块噪重建；2K 显示器可选「2K 均衡」实现 1K→2K 点对点高帧省电", func() {
			if trSelect(c.Key("builtin-vsr-target"), &curTarget, targetLabels).Width(220).Label(tl("目标超分分辨率")).Changed() {
				for _, opt := range targetOpts {
					if opt.label == curTarget {
						a.superResTarget = opt.id
						a.applySuperResMode()
						a.saveSettings()
						a.toast = "目标超分分辨率已切换为：" + opt.label
						break
					}
				}
			}
		})
		row("2K 片源升频至 4K", "默认开启：1K/1080P 与 2K（1440P）片源全部硬件超分至 4K；低配核显若感觉吃力可关闭此项改为 2K 原生 + CAS 锐化", func() {
			on := !a.superResSkip2K
			if ui.Switch(c.Key("builtin-vsr-2k"), &on).Label(tl("2K 升频至 4K 开关")).Changed() {
				a.superResSkip2K = !on
				a.applySuperResMode()
				a.saveSettings()
				a.toast = onOff(on, "已开启：1K 与 2K 片源全部超分至 4K", "已切换为仅 1080P 及以下升频（2K 原生 + CAS）")
			}
		})
		row("右上角徽章透明度", "调节画面右上角超分徽章的透明度；设为 0% 时观影完全隐藏，鼠标移到右上角自动显现", func() {
			pct := float64(int(a.badgeOpacity()*100 + 0.5))
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				if ui.Slider(c.Key("builtin-vsr-badge-opacity"), &pct, 0, 100).Step(5).Width(150).Label(tl("右上角徽章透明度")).Changed() {
					a.setBadgeOpacity(pct / 100.0)
					a.saveSettings()
				}
				lbl := fmt.Sprintf("%d%%", int(pct))
				if int(pct) == 0 {
					lbl = "隐藏"
				}
				ui.Text(c, tl(lbl)).FontSize(13).TextColor(pal.muted).Width(38)
			})
		})
		fpsOpts := []struct {
			val   int
			label string
		}{
			{0, "自适应（24/25/30/50/60/90/120帧）"},
			{25, "25 帧（影视/省电）"},
			{30, "30 帧（均衡）"},
			{50, "50 帧（高流畅）"},
			{60, "60 帧（丝滑）"},
			{90, "90 帧（高刷）"},
			{120, "120 帧（极速高刷）"},
		}
		fpsLabels := make([]string, len(fpsOpts))
		curFPSLabel := fpsOpts[0].label
		curTargetFPS := uivideo.NormalizeTargetFPS(a.targetFPS)
		for i, opt := range fpsOpts {
			fpsLabels[i] = opt.label
			if opt.val == curTargetFPS {
				curFPSLabel = opt.label
			}
		}
		liveFPS := uivideo.ActiveVideoFPS()
		fpsDesc := "自动识别片源原生帧率并按半帧精确同步（支持 24/25/30/50/60/90/120fps），消除 25/30 帧卡顿与 60/120 帧掉帧；也可手动锁定帧率上限省电降负载"
		if liveFPS > 0 {
			fpsDesc = fmt.Sprintf("当前实测画面：%.0f fps · %s", liveFPS, fpsDesc)
		}
		row("视频帧率与同步节奏", fpsDesc, func() {
			if trSelect(c.Key("builtin-target-fps"), &curFPSLabel, fpsLabels).Width(215).Label(tl("视频帧率与同步节奏")).Changed() {
				for _, opt := range fpsOpts {
					if opt.label == curFPSLabel {
						a.targetFPS = opt.val
						uivideo.SetTargetFPS(opt.val)
						a.saveSettings()
						a.toast = "视频帧率模式已切换为：" + opt.label
						break
					}
				}
			}
		})
		gpuName := gp.PrimaryName
		if gpuName == "" {
			gpuName = "自动探测中"
		}
		st := uivideo.ActiveSuperResStats()
		pipeInfo := gpuName + " · " + st.Backend
		if liveFPS > 0 {
			pipeInfo += fmt.Sprintf(" · %.0ffps", liveFPS)
		}
		row("当前显卡与实时管线", pipeInfo, func() {
			if ui.Button(c.Key("builtin-vsr-rescan"), tl("刷新状态")).Clicked() {
				a.ext.gpuScanned = false
			}
		})
	})
}

// superResBadge renders a live GPU Super-Resolution status badge in the
// top-right corner of the video stage so users can immediately verify whether
// D3D11 VSR + FidelityFX CAS is active and click to A/B compare live.
func (a *app) superResBadge(c *ui.Context) {
	if runtime.GOOS != "windows" || a.clear {
		return
	}
	if a.superResMode == "" {
		a.applySuperResMode()
	}
	st := uivideo.ActiveSuperResStats()
	enabled := a.superResMode != "off"

	label := "超分关"
	if enabled {
		if st.Active && st.Badge != "" {
			label = st.Badge
			if fps := uivideo.ActiveVideoFPS(); fps > 0 {
				label += fmt.Sprintf(" %.0ffps", fps)
			}
		} else {
			label = "超分待命"
		}
	}
	tip := st.Backend + " · 点击切换超分模式、调节透明度或对比原画"
	if !enabled {
		tip = "内置 D3D11 超分 + FidelityFX CAS 已关闭 · 点击开启或调节透明度"
	}

	topPad := float32(14)
	if a.theater {
		topPad = 16
	}
	if enabled && uivideo.GetSuperResSplitCompare() {
		// Floating A/B split-compare header labels straddling the GPU cyan divider line.
		srTag := onOff(normalizeXoPlayerSRMode(a.xoPlayerSRMode) == "tap14" || a.superResStrength == "ultra", "14-Tap 旗舰超分", "10-Tap 超分增强")
		ui.Row(c.Key("vsr-split-labels")).Absolute().Top(topPad).Left(0).Right(0).Justify(ui.Center).
			AlignItems(ui.Center).Gap(18).PassThrough().ZIndex(20).Children(func() {
			ui.Box(c).Height(24).PaddingX(10).Radius(12).AlignItems(ui.Center).
				Background(ui.RGBA(12, 16, 22, 0.74)).Border(1, ui.RGBA(255, 255, 255, 0.22)).Children(func() {
				ui.Text(c, tl("◀ 左 · 真原画")).FontSize(11).FontWeight(700).TextColor(ui.RGBA(255, 255, 255, 0.88)).SingleLine()
			})
			ui.Box(c).Height(24).PaddingX(10).Radius(12).AlignItems(ui.Center).
				Background(ui.RGBA(8, 34, 44, 0.84)).Border(1, ui.RGBA(34, 211, 238, 0.65)).Children(func() {
				ui.Text(c, tl("右 · "+srTag+" ▶")).FontSize(11).FontWeight(700).TextColor(ui.RGB(207, 250, 254)).SingleLine()
			})
		})
	}
	wrap := ui.Column(c.Key("vsr-badge-wrap")).Absolute().Top(topPad).Right(14).AlignItems(ui.End).Gap(6).ZIndex(22)
	wrap.Children(func() {
		bg := ui.RGBA(12, 16, 22, 0.62)
		border := ui.RGBA(255, 255, 255, 0.16)
		dotColor := ui.RGBA(160, 170, 185, 0.55)
		textColor := ui.RGBA(255, 255, 255, 0.68)
		if enabled && st.Active {
			bg = ui.RGBA(8, 34, 44, 0.78)
			border = ui.RGBA(56, 224, 248, 0.55)
			dotColor = ui.RGB(34, 211, 238)
			textColor = ui.RGB(232, 252, 255)
		} else if enabled {
			bg = ui.RGBA(18, 28, 38, 0.72)
			border = ui.RGBA(56, 224, 248, 0.30)
			dotColor = ui.RGBA(56, 224, 248, 0.85)
			textColor = ui.RGBA(225, 245, 255, 0.90)
		}

		btn := ui.ButtonBase(c.Key("vsr-badge-btn")).Height(26).PaddingX(10).Radius(13).
			Background(bg).Border(1, border).AlignItems(ui.Center).
			FocusRing(false).Tooltip(tl(tip)).Label(tl("超分状态徽章：" + label))
		btnAlpha := float32(a.badgeOpacity())
		if a.superResMenuOpen || btn.Hovered() {
			btnAlpha = 1.0
		}
		btn.Opacity(btnAlpha)
		btn.Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				drawStatusOrb(c, "vsr-badge-orb", 9, dotColor, enabled && st.Active)
				ui.Text(c, tl(label)).FontSize(11).FontWeight(700).TextColor(textColor).SingleLine()
				if enabled && st.Active && st.CASActive {
					is14 := normalizeXoPlayerSRMode(a.xoPlayerSRMode) == "tap14" || a.superResStrength == "ultra"
					chipText := onOff(is14, "14-Tap", "RCAS")
					chipBg := onOff(is14, ui.RGBA(168, 85, 247, 0.28), ui.RGBA(34, 211, 238, 0.22))
					chipInk := onOff(is14, ui.RGB(233, 213, 255), ui.RGB(103, 232, 249))
					ui.Box(c).Padding(1, 5).Radius(4).Background(chipBg).Children(func() {
						ui.Text(c, tl(chipText)).FontSize(9).FontWeight(700).TextColor(chipInk).SingleLine()
					})
				}
			})
		})
		if btn.Clicked() {
			a.superResMenuOpen = !a.superResMenuOpen
		}

		if a.superResMenuOpen {
			panel := applyVideoLiquidGlassChrome(ui.Column(c.Key("vsr-badge-menu")).Width(272).Padding(12, 14).Gap(9).Radius(16)).
				Transition(popoverTransition)
			attachRotatingConicBorder(panel, 16, enabled && st.Active, ui.RGB(34, 211, 238))
			panel.Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
					drawAgentOrb(c, "vsr-menu-orb", 15, ui.RGB(34, 211, 238), enabled && st.Active, enabled && st.Active)
					ui.Text(c, tl("D3D11 内置显卡超分 v3")).FontSize(12.5).FontWeight(700).TextColor(white).Grow(1)
					closeBtn := attachTactileSpring(ui.ButtonBase(c.Key("vsr-menu-close")).Height(22).PaddingX(8).Radius(7).
						Center().Background(ui.RGBA(255, 255, 255, 0.10)).Border(1, ui.RGBA(255, 255, 255, 0.12)).
						FocusRing(false).Label(tl("关闭超分菜单")), 1.03, 0.96, 0.5)
					closeBtn.Children(func() {
						ui.Text(c, tl("收起")).FontSize(11).FontWeight(500).TextColor(ui.RGBA(255, 255, 255, 0.84))
					})
					if closeBtn.Clicked() {
						a.superResMenuOpen = false
					}
				})
				ui.Row(c).Padding(5, 8).Radius(8).Background(ui.RGBA(34, 211, 238, 0.10)).
					Border(1, ui.RGBA(34, 211, 238, 0.22)).Children(func() {
					ui.Text(c, tl(st.Backend)).FontSize(10.5).FontWeight(600).TextColor(ui.RGB(125, 236, 252))
				})

				ui.Text(c, tl("超分引擎")).FontSize(11).FontWeight(600).TextColor(ui.RGBA(255, 255, 255, 0.78))
				modes := []struct{ id, name string }{
					{"auto", "自动 (推荐)"},
					{"rtx", "RTX VSR"},
					{"intel", "Intel VSR"},
					{"hq", "通用 D3D11"},
					{"off", "关闭 (原画)"},
				}
				ui.Row(c).Gap(5).Wrap().Children(func() {
					for _, m := range modes {
						active := a.superResMode == m.id
						b := attachTactileSpring(ui.ButtonBase(c.Key("vsr-m:"+m.id)).Height(24).PaddingX(8).Radius(7).
							AlignItems(ui.Center).FocusRing(false).Label(tl("超分模式："+m.name)), 1.03, 0.96, 1)
						if active {
							b.Background(ui.RGBA(34, 211, 238, 0.24)).Border(1, ui.RGBA(34, 211, 238, 0.75))
						} else {
							b.Background(ui.RGBA(255, 255, 255, 0.07)).Border(1, ui.RGBA(255, 255, 255, 0.10))
						}
						b.Children(func() {
							ui.Text(c, tl(m.name)).FontSize(11).FontWeight(onOff(active, 700, 500)).
								TextColor(onOff(active, ui.RGB(207, 250, 254), ui.RGBA(255, 255, 255, 0.80))).SingleLine()
						})
						if b.Clicked() {
							a.superResMode = m.id
							a.applySuperResMode()
							a.saveSettings()
							a.toast = "超分已切换：" + m.name
						}
					}
				})

				if a.superResMode != "off" {
					ui.Text(c, tl("Xo Rust D3D11 着色器抽头")).FontSize(11).FontWeight(600).TextColor(ui.RGBA(255, 255, 255, 0.78))
					is14 := normalizeXoPlayerSRMode(a.xoPlayerSRMode) == "tap14"
					ui.Row(c).Gap(5).Children(func() {
						tapBtn := func(id, name string, active bool) {
							b := attachTactileSpring(ui.ButtonBase(c.Key("vsr-tap:"+id)).Height(24).Grow(1).Radius(7).
								Center().FocusRing(false).Label(tl("超分管线："+name)), 1.03, 0.96, 1)
							if active {
								b.Background(ui.RGBA(168, 85, 247, 0.28)).Border(1, ui.RGBA(192, 132, 252, 0.85))
							} else {
								b.Background(ui.RGBA(255, 255, 255, 0.07)).Border(1, ui.RGBA(255, 255, 255, 0.10))
							}
							b.Children(func() {
								ui.Text(c, tl(name)).FontSize(11).FontWeight(onOff(active, 700, 500)).
									TextColor(onOff(active, white, ui.RGBA(255, 255, 255, 0.80))).SingleLine()
							})
							if b.Clicked() && !active {
								a.xoPlayerSRMode = id
								if id == "tap14" {
									a.superResStrength = "ultra"
								} else if a.superResStrength == "ultra" {
									a.superResStrength = "medium"
								}
								a.applySuperResMode()
								a.saveSettings()
								a.toast = "已切换超分管线：" + name
							}
						}
						tapBtn("tap10", "10-Tap 极速 4K", !is14)
						tapBtn("tap14", "14-Tap 旗舰 4K", is14)
					})
					ui.Text(c, tl("清晰度与边缘细节精修")).FontSize(11).FontWeight(600).TextColor(ui.RGBA(255, 255, 255, 0.78))
					strengths := []struct{ id, name string }{
						{"light", "轻度"},
						{"medium", "标准"},
						{"strong", "强效"},
						{"ultra", "极致"},
					}
					ui.Row(c).Gap(5).Children(func() {
						for _, s := range strengths {
							active := a.superResStrength == s.id
							b := attachTactileSpring(ui.ButtonBase(c.Key("vsr-s:"+s.id)).Height(24).Grow(1).Radius(7).
								Center().FocusRing(false).Label(tl("锐化强度："+s.name)), 1.04, 0.95, 1)
							if active {
								b.Background(pal.accent.Alpha(0.28)).Border(1, pal.accent.Alpha(0.85))
							} else {
								b.Background(ui.RGBA(255, 255, 255, 0.07)).Border(1, ui.RGBA(255, 255, 255, 0.10))
							}
							b.Children(func() {
								ui.Text(c, tl(s.name)).FontSize(11).FontWeight(onOff(active, 700, 500)).
									TextColor(onOff(active, white, ui.RGBA(255, 255, 255, 0.80))).SingleLine()
							})
							if b.Clicked() {
								a.superResStrength = s.id
								if s.id == "ultra" {
									a.xoPlayerSRMode = "tap14"
								}
								a.applySuperResMode()
								a.saveSettings()
								a.toast = "超分细节精修：" + s.name
							}
						}
					})
					ui.Text(c, tl("目标分辨率（<1K 支持最高 4×）")).FontSize(11).FontWeight(600).TextColor(ui.RGBA(255, 255, 255, 0.78))
					targets := []struct{ id, name string }{
						{"auto", "智能 4K"},
						{"2k", "2K 点对点"},
						{"4kmax", "全拉 4K"},
					}
					ui.Row(c).Gap(5).Children(func() {
						for _, tg := range targets {
							active := a.superResTarget == tg.id || (a.superResTarget == "" && tg.id == "auto")
							tb := attachTactileSpring(ui.ButtonBase(c.Key("vsr-t:"+tg.id)).Height(23).Grow(1).Radius(7).
								Center().FocusRing(false).Label(tl("目标分辨率："+tg.name)), 1.03, 0.96, 1)
							if active {
								tb.Background(ui.RGBA(34, 211, 238, 0.24)).Border(1, ui.RGBA(34, 211, 238, 0.75))
							} else {
								tb.Background(ui.RGBA(255, 255, 255, 0.07)).Border(1, ui.RGBA(255, 255, 255, 0.10))
							}
							tb.Children(func() {
								ui.Text(c, tl(tg.name)).FontSize(10.5).FontWeight(onOff(active, 700, 500)).
									TextColor(onOff(active, ui.RGB(207, 250, 254), ui.RGBA(255, 255, 255, 0.80))).SingleLine()
							})
							if tb.Clicked() {
								a.superResTarget = tg.id
								a.applySuperResMode()
								a.saveSettings()
								a.toast = "超分目标分辨率：" + tg.name
							}
						}
					})
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, tl("2K 片源升频至 4K")).FontSize(11).FontWeight(600).TextColor(ui.RGBA(255, 255, 255, 0.72)).Grow(1)
						on := !a.superResSkip2K
						b := ui.ButtonBase(c.Key("vsr-2k-toggle")).Height(22).PaddingX(9).Radius(6).
							AlignItems(ui.Center).FocusRing(false).Label(tl("2K 升 4K 开关"))
						if on {
							b.Background(ui.RGBA(34, 211, 238, 0.24)).Border(1, ui.RGBA(34, 211, 238, 0.75))
						} else {
							b.Background(ui.RGBA(255, 255, 255, 0.07)).Border(1, ui.RGBA(255, 255, 255, 0.12))
						}
						b.Children(func() {
							ui.Text(c, tl(onOff(on, "已开启", "仅1K及以下"))).FontSize(10.5).FontWeight(700).
								TextColor(onOff(on, ui.RGB(207, 250, 254), ui.RGBA(255, 255, 255, 0.65))).SingleLine()
						})
						if b.Clicked() {
							a.superResSkip2K = on
							a.applySuperResMode()
							a.saveSettings()
							a.toast = onOff(!a.superResSkip2K, "已开启：1K 与 2K 全部超分至 4K", "已切为仅 1080P 及以下升频")
						}
					})
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, tl("左右对比（左真原画｜右超分）")).FontSize(11).FontWeight(600).TextColor(ui.RGBA(255, 255, 255, 0.72)).Grow(1)
						splitOn := uivideo.GetSuperResSplitCompare()
						b := ui.ButtonBase(c.Key("vsr-split-toggle")).Height(22).PaddingX(9).Radius(6).
							AlignItems(ui.Center).FocusRing(false).Label(tl("左右对比预览开关"))
						if splitOn {
							b.Background(pal.accent.Alpha(0.32)).Border(1, pal.accent.Alpha(0.90))
						} else {
							b.Background(ui.RGBA(255, 255, 255, 0.07)).Border(1, ui.RGBA(255, 255, 255, 0.12))
						}
						b.Children(func() {
							ui.Text(c, tl(onOff(splitOn, "对比中", "关闭"))).FontSize(10.5).FontWeight(700).
								TextColor(onOff(splitOn, white, ui.RGBA(255, 255, 255, 0.65))).SingleLine()
						})
						if b.Clicked() {
							uivideo.SetSuperResSplitCompare(!splitOn)
							a.syncXoRustPlayer()
							a.toast = onOff(!splitOn, "已开启左右对比：左半屏真原画 ｜ 右半屏超分增强", "已关闭左右对比（全屏超分）")
						}
					})
				}

				ui.Box(c).FillWidth().Height(1).Background(ui.RGBA(255, 255, 255, 0.12))
				ui.Column(c).Gap(6).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tl("画面色彩与深夜护眼")).FontSize(11).FontWeight(600).TextColor(ui.RGBA(255, 255, 255, 0.80)).Grow(1)
						ui.Text(c, tl(videoColorPresetLabel(a.videoColorPreset))).FontSize(10.5).FontWeight(700).TextColor(ui.RGB(103, 232, 249)).SingleLine()
					})
					colorOpts := []struct{ id, name string }{
						{colorPresetStandard, "标准"},
						{colorPresetVivid, "鲜艳"},
						{colorPresetCinema, "电影"},
						{colorPresetEyeCare, "护眼"},
					}
					ui.Row(c).Gap(5).Children(func() {
						curPreset := normalizeVideoColorPreset(a.videoColorPreset)
						for _, opt := range colorOpts {
							active := curPreset == opt.id
							cb := attachTactileSpring(ui.ButtonBase(c.Key("vsr-col:"+opt.id)).Height(23).Grow(1).Radius(6).
								Center().FocusRing(false).Label(tl("画面色彩："+opt.name)), 1.03, 0.96, 1)
							if active {
								colAccent := ui.RGB(34, 211, 238)
								if opt.id == colorPresetEyeCare {
									colAccent = ui.Hex("#f59e0b")
								}
								cb.Background(colAccent.Alpha(0.28)).Border(1, colAccent.Alpha(0.85))
							} else {
								cb.Background(ui.RGBA(255, 255, 255, 0.07)).Border(1, ui.RGBA(255, 255, 255, 0.10))
							}
							cb.Children(func() {
								ui.Text(c, tl(opt.name)).FontSize(10.5).FontWeight(onOff(active, 700, 500)).
									TextColor(onOff(active, white, ui.RGBA(255, 255, 255, 0.78))).SingleLine()
							})
							if cb.Clicked() {
								a.videoColorPreset = opt.id
								a.applyVideoColorPreset()
								a.saveSettings()
								a.toast = "画面色彩预设：" + videoColorPresetLabel(opt.id)
							}
						}
					})
				})

				ui.Box(c).FillWidth().Height(1).Background(ui.RGBA(255, 255, 255, 0.12))
				ui.Column(c).Gap(6).Children(func() {
					pct := float64(int(a.badgeOpacity()*100 + 0.5))
					pctText := fmt.Sprintf("%d%%", int(pct))
					if int(pct) == 0 {
						pctText = "隐藏 (悬停显示)"
					}
					ui.Row(c).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tl("徽章透明度")).FontSize(11).FontWeight(600).TextColor(ui.RGBA(255, 255, 255, 0.80)).Grow(1)
						ui.Text(c, tl(pctText)).FontSize(10.5).FontWeight(700).TextColor(ui.RGB(103, 232, 249)).SingleLine()
					})
					opSlider := ui.SliderBase(c.Key("vsr-badge-opacity-pop"), &pct, 0, 100).Step(5).FillWidth().Height(22).Label(tl("右上角徽章透明度"))
					attachLiquidSliderH(opSlider, float32(pct/100.0), ui.RGB(34, 211, 238))
					if opSlider.Changed() {
						a.setBadgeOpacity(pct / 100.0)
						a.saveSettings()
					}
					presets := []struct {
						val  float64
						name string
					}{
						{0.0, "隐藏"},
						{0.35, "35%"},
						{0.70, "70%"},
						{1.0, "100%"},
					}
					ui.Row(c).Gap(5).Children(func() {
						for _, pr := range presets {
							cur := int(a.badgeOpacity()*100+0.5) == int(pr.val*100+0.5)
							pb := ui.ButtonBase(c.Key(fmt.Sprintf("vsr-op-%d", int(pr.val*100)))).Height(21).Grow(1).Radius(5).
								Center().FocusRing(false).Label(tl("徽章透明度：" + pr.name))
							if cur {
								pb.Background(ui.RGBA(34, 211, 238, 0.24)).Border(1, ui.RGBA(34, 211, 238, 0.75))
							} else {
								pb.Background(ui.RGBA(255, 255, 255, 0.07)).Border(1, ui.RGBA(255, 255, 255, 0.10))
							}
							pb.Children(func() {
								ui.Text(c, tl(pr.name)).FontSize(10).FontWeight(onOff(cur, 700, 500)).
									TextColor(onOff(cur, ui.RGB(207, 250, 254), ui.RGBA(255, 255, 255, 0.75))).SingleLine()
							})
							if pb.Clicked() {
								a.setBadgeOpacity(pr.val)
								a.saveSettings()
							}
						}
					})
				})

				ui.Box(c).FillWidth().Height(1).Background(ui.RGBA(255, 255, 255, 0.12))
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, tl("极客性能诊断 OSD (Ctrl+Shift+D)")).FontSize(11).FontWeight(600).TextColor(ui.RGBA(255, 255, 255, 0.76)).Grow(1)
					db := ui.ButtonBase(c.Key("vsr-diag-osd-toggle")).Height(22).PaddingX(9).Radius(6).
						AlignItems(ui.Center).FocusRing(false).Label(tl("极客性能诊断开关"))
					if a.diagOSDOpen {
						db.Background(ui.RGBA(34, 211, 238, 0.24)).Border(1, ui.RGBA(34, 211, 238, 0.75))
					} else {
						db.Background(ui.RGBA(255, 255, 255, 0.07)).Border(1, ui.RGBA(255, 255, 255, 0.12))
					}
					db.Children(func() {
						ui.Text(c, tl(onOff(a.diagOSDOpen, "显示中", "开启"))).FontSize(10.5).FontWeight(700).
							TextColor(onOff(a.diagOSDOpen, ui.RGB(207, 250, 254), ui.RGBA(255, 255, 255, 0.65))).SingleLine()
					})
					if db.Clicked() {
						a.diagOSDOpen = !a.diagOSDOpen
					}
				})
			})
		}
	})
}

// playerDiagOSD renders a compact, live geek performance diagnostics overlay
// (#11) in the top-left corner of the video stage when enabled via Ctrl+Shift+D,
// the `···` toolbox, the VSR badge menu, or Settings.
func (a *app) playerDiagOSD(c *ui.Context) {
	if !a.diagOSDOpen || a.clear || !xo.Default().Active() {
		return
	}
	st := xo.Default().LivePlayerStatusFresh(450*time.Millisecond, func() {
		a.post(func() { a.redraw() })
	})
	live := st.Telemetry.Live
	topPad := float32(14)
	if a.theater {
		topPad = 16
	}

	ui.Column(c.Key("xo-diag-osd")).Absolute().Top(topPad).Left(14).ZIndex(22).PassThrough().
		Width(312).Padding(10, 12).Gap(5).Radius(12).
		Background(ui.RGBA(10, 14, 20, 0.78)).Border(1, ui.RGBA(56, 224, 248, 0.34)).Children(func() {
		// Header row: engine version + async/event-wake badges
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			drawStatusOrb(c, "xo-diag-orb", 8, ui.RGB(34, 211, 238), live.RenderFPS > 0)
			ui.Text(c, tl("xo-player 0.9.0")).FontSize(11.5).FontWeight(700).TextColor(ui.RGB(232, 252, 255)).SingleLine()
			if live.AsyncDecodeActive {
				ui.Box(c).Padding(1, 5).Radius(4).Background(ui.RGBA(34, 211, 238, 0.20)).Children(func() {
					ui.Text(c, tl("双线程异步")).FontSize(9).FontWeight(700).TextColor(ui.RGB(103, 232, 249)).SingleLine()
				})
			}
			if live.EventWakeActive {
				ui.Box(c).Padding(1, 5).Radius(4).Background(ui.RGBA(34, 197, 94, 0.20)).Children(func() {
					ui.Text(c, tl("事件唤醒")).FontSize(9).FontWeight(700).TextColor(ui.RGB(134, 239, 172)).SingleLine()
				})
			}
			ui.Box(c).Grow(1)
			ui.Text(c, "Ctrl+Shift+D").FontSize(9).TextColor(ui.RGBA(255, 255, 255, 0.42)).SingleLine()
		})

		ui.Box(c).FillWidth().Height(1).Background(ui.RGBA(255, 255, 255, 0.10))

		decMode := live.DecodeMode
		if decMode == "" {
			decMode = "待机"
		}
		res := live.Resolution
		if res == "" {
			res = "-"
		}
		srPipe := live.SRPipeline
		if srPipe == "" {
			srPipe = "直出"
		}

		diagRow := func(k, v string, accent ui.Color) {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, tl(k)).FontSize(10.5).TextColor(ui.RGBA(255, 255, 255, 0.56)).Width(62).SingleLine()
				ui.Text(c, v).FontSize(10.5).FontWeight(600).TextColor(accent).SingleLine()
			})
		}

		fpsColor := ui.RGB(134, 239, 172)
		if live.RenderFPS > 0 && live.RenderFPS < 22 {
			fpsColor = ui.RGB(251, 191, 36)
		}
		diagRow("解码 / 帧率", fmt.Sprintf("%s · %s · %.1f fps · 丢帧 %d", decMode, res, live.RenderFPS, live.DroppedFrames), fpsColor)
		diagRow("超分 / GPU", fmt.Sprintf("%s · %.2f ms · 预解队列 %d/4", srPipe, float64(live.GPURenderUs)/1000.0, live.VideoQueueDepth), ui.RGB(125, 236, 252))

		loudLabel := "关"
		if a.loudnessNorm {
			loudLabel = fmt.Sprintf("%+.1f dB", live.LoudnessGainDB)
		}
		syncColor := ui.RGB(226, 232, 240)
		if live.AVSyncMs > 45 || live.AVSyncMs < -45 {
			syncColor = ui.RGB(251, 191, 36)
		}
		diagRow("同步 / 响度", fmt.Sprintf("A/V %+.1f ms · 响度均衡 %s", live.AVSyncMs, loudLabel), syncColor)

		if live.LiveBufferKB > 0 || (live.LiveCatchupRate > 0 && (live.LiveCatchupRate < 0.99 || live.LiveCatchupRate > 1.01)) {
			rate := live.LiveCatchupRate
			if rate <= 0 {
				rate = 1.0
			}
			diagRow("直播 / 追帧", fmt.Sprintf("缓冲 %d KB · 追帧速率 %.2f×", live.LiveBufferKB, rate), ui.RGB(253, 224, 71))
		}
		if st.Capabilities.D3D11SR.AdapterName != "" {
			diagRow("显卡 / 会话", fmt.Sprintf("%s · %d 路 / %d 帧", st.Capabilities.D3D11SR.AdapterName, st.Telemetry.ActiveSessions, st.Telemetry.FramesRendered), ui.RGBA(255, 255, 255, 0.72))
		}
	})
}

func (a *app) gpuEnhanceSettings(c *ui.Context, row func(string, string, func())) {
	gp := a.ensureGPUProfile()
	gpuLabel := gp.PrimaryName
	if gpuLabel == "" {
		gpuLabel = "未检测到独立显卡（使用通用 GPU 方案）"
	}
	row("显卡自动识别", gpuLabel+" · "+gp.Recommended, func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if ui.Button(c.Key("gpu-auto-apply"), tl("一键匹配当前显卡")).Clicked() {
				if gp.NeedsCASShader {
					if dir, err := appShaderDir(); err == nil {
						if path, err := ensureBuiltinCASShader(dir); err == nil {
							a.ext.args = buildCASShaderArgs(runtime.GOOS, path)
							a.toast = "已自动部署内置 CAS 超分着色器并匹配：" + gp.PresetName
							return
						}
					}
				}
				if gp.RecommendedArg != "" {
					a.ext.args = gp.RecommendedArg
					a.toast = "已为当前显卡自动匹配：" + gp.PresetName
				}
			}
			if ui.Button(c.Key("gpu-rescan"), tl("重新识别")).Clicked() {
				a.ext.gpuScanned = false
			}
		})
	})

	shaderNote := "内置 CAS 锐化着色器已随程序自带；也可一键自动下载官方 Anime4K CNN 着色器并配置路径"
	if a.ext.shaderStatus != "" {
		shaderNote = a.ext.shaderStatus
	}
	row("内置超分与 Anime4K 着色器", shaderNote, func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if ui.Button(c.Key("gpu-cas-builtin"), tl("启用内置 CAS 超分")).Clicked() {
				dir, err := appShaderDir()
				if err != nil {
					a.toast = "创建着色器目录失败：" + err.Error()
					return
				}
				path, err := ensureBuiltinCASShader(dir)
				if err != nil {
					a.toast = "写入内置着色器失败：" + err.Error()
					return
				}
				a.ext.args = buildCASShaderArgs(runtime.GOOS, path)
				a.ext.shaderStatus = "已部署内置 CAS 超分着色器：" + filepath.Base(path)
				a.toast = "已启用内置 CAS 锐化超分（通用显卡即开即用）"
			}
			if ui.Button(c.Key("gpu-anime4k-install"), tl(onOff(a.ext.shaderBusy, "下载中…", "一键安装 Anime4K"))).Disabled(a.ext.shaderBusy).Clicked() {
				a.ext.shaderBusy = true
				a.ext.shaderStatus = "正在从 GitHub 下载官方 Anime4K v4.0.1 着色器…"
				go func() {
					dir, err := appShaderDir()
					if err != nil {
						a.post(func() {
							a.ext.shaderBusy = false
							a.ext.shaderStatus = "创建目录失败：" + err.Error()
						})
						return
					}
					ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
					defer cancel()
					paths, err := installAnime4KShaders(ctx, dir)
					a.post(func() {
						a.ext.shaderBusy = false
						if err != nil {
							a.ext.shaderStatus = "Anime4K 下载失败（请检查网络/代理）：" + err.Error()
							return
						}
						a.ext.args = buildAnime4KArgs(runtime.GOOS, paths)
						a.ext.shaderStatus = fmt.Sprintf("已自动安装 %d 个官方 Anime4K 着色器并写入启动参数", len(paths))
						a.toast = "Anime4K 着色器已自动安装并启用"
					})
				}()
			}
		})
	})
}
