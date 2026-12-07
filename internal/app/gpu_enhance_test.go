package app

import (
	"os"
	"strings"
	"testing"
)

func TestDetectGPUProfile(t *testing.T) {
	rtx := detectGPUProfile("windows", []string{"Intel(R) UHD Graphics 770", "NVIDIA GeForce RTX 4070 Ti 驱动 32.0.15.6614"})
	if rtx.Vendor != gpuNVIDIA || !rtx.SupportsRTX {
		t.Fatalf("expected NVIDIA RTX detection, got %+v", rtx)
	}
	if !strings.Contains(rtx.RecommendedArg, "scaling-mode=nvidia") {
		t.Fatalf("expected nvidia d3d11vpp args, got %q", rtx.RecommendedArg)
	}

	intel := detectGPUProfile("windows", []string{"Intel(R) Arc(TM) A770 Graphics"})
	if intel.Vendor != gpuIntel || !intel.SupportsIntel {
		t.Fatalf("expected Intel VSR detection, got %+v", intel)
	}
	if !strings.Contains(intel.RecommendedArg, "scaling-mode=intel") {
		t.Fatalf("expected intel d3d11vpp args, got %q", intel.RecommendedArg)
	}

	amd := detectGPUProfile("windows", []string{"AMD Radeon RX 7900 XTX"})
	if amd.Vendor != gpuAMD || !amd.NeedsCASShader {
		t.Fatalf("expected AMD CAS shader profile, got %+v", amd)
	}

	apple := detectGPUProfile("darwin", []string{"Apple M3 Max"})
	if apple.Vendor != gpuApple || !apple.NeedsCASShader {
		t.Fatalf("expected Apple Silicon profile, got %+v", apple)
	}
}

func TestEnsureBuiltinCASShader(t *testing.T) {
	dir := t.TempDir()
	path, err := ensureBuiltinCASShader(dir)
	if err != nil {
		t.Fatalf("ensureBuiltinCASShader failed: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "//!HOOK MAIN") {
		t.Fatalf("unexpected shader file content: err=%v len=%d", err, len(data))
	}
	args := buildCASShaderArgs("windows", path)
	if !strings.Contains(args, "--glsl-shaders-append=") || !strings.Contains(args, "mydouyin_cas_sr.glsl") {
		t.Fatalf("unexpected CAS args: %q", args)
	}
}
