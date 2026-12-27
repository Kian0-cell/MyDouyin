//go:build windows && (amd64 || arm64)

package video

import (
	"testing"
	"unsafe"
)

func TestVSRColorPresetHLSLCompiles(t *testing.T) {
	if got := unsafe.Sizeof(casParams{}); got != 64 {
		t.Fatalf("casParams size = %d, want 64 (16-byte aligned)", got)
	}
	for name, src := range map[string]string{
		"ultra": casPixelShaderHLSL,
		"fast":  casFastPixelShaderHLSL,
	} {
		code, err := compileHLSL(src, "main", "ps_5_0")
		if err != nil {
			t.Fatalf("compileHLSL(%s) failed: %v", name, err)
		}
		if len(code) == 0 {
			t.Fatalf("compileHLSL(%s) returned empty bytecode", name)
		}
	}
}
