//go:build windows

package video

import "testing"

func TestCallRawNilCOMObjectReturnsEPointer(t *testing.T) {
	hr, _ := callRaw(0, 0)
	if hr != 0x80004003 {
		t.Fatalf("callRaw(0, 0) = %#x, want E_POINTER (0x80004003)", uint32(hr))
	}
	if fn := method(0, 0); fn != 0 {
		t.Fatalf("method(0, 0) = %#x, want 0", fn)
	}
}
