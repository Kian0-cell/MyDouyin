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
}

func (a *app) builtinSuperResSettings(c *ui.Context, group func(string, func()), row func(string, string, func())) {
	if runtime.GOOS != "windows" {
		return
	}
	gp := a.ensureGPUProfile()
	if a.superResMode == "" {
		a.applySuperResMode()
	}
	group("内置显卡超分（免外置播放器 · D3D11 硬件管线）", func() {
		options := []struct{ id, label string }{
			{"auto", "自动识别显卡（推荐）"},
			{"rtx", "NVIDIA RTX VSR"},
			{"intel", "Intel VSR"},
			{"hq", "通用 D3D11 2× 锐化"},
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
		row("内置超分引擎", "直接在主窗口播放器内通过 D3D11 VideoProcessor 实现 2× 硬件超分，无需任何外置播放器，切换后下一帧实时生效", func() {
			if trSelect(c.Key("builtin-vsr-mode"), &curLabel, labels).Width(175).Label(tl("内置超分引擎")).Changed() {
				for _, opt := range options {
					if opt.label == curLabel {
						a.superResMode = opt.id
						a.applySuperResMode()
						a.toast = "内置硬件超分已切换为：" + opt.label
						break
					}
				}
			}
		})
		gpuName := gp.PrimaryName
		if gpuName == "" {
			gpuName = "自动探测中"
		}
		row("当前显卡与实时状态", gpuName+" · 运行状态："+uivideo.ActiveSuperResBackend(), func() {
			if ui.Button(c.Key("builtin-vsr-rescan"), tl("刷新状态")).Clicked() {
				a.ext.gpuScanned = false
			}
		})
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
