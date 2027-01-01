package app

import "testing"

func TestXoRustPlayerExperimentalSettingsRoundtrip(t *testing.T) {
	if got := normalizeXoPlayerSRMode(""); got != "tap10" {
		t.Fatalf("default SR mode = %q, want tap10", got)
	}
	if got := normalizeXoPlayerSRMode("14-tap"); got != "tap14" {
		t.Fatalf("14-tap SR mode = %q, want tap14", got)
	}
	if got := normalizeXoPlayerSRMode("off"); got != "off" {
		t.Fatalf("off SR mode = %q, want off", got)
	}

	// Default zero-value app has self-developed Rust xo-player enabled.
	var a app
	if !a.xoRustPlayerEnabled() {
		t.Fatal("expected xoRustPlayerEnabled() == true by default")
	}

	// nil and *true must be equal (default ON); *false must differ.
	onVal := true
	offVal := false
	sNil := settings{XoRustPlayerExp: nil, XoPlayerSRMode: "tap10"}
	sOn := settings{XoRustPlayerExp: &onVal, XoPlayerSRMode: "tap10"}
	sOff := settings{XoRustPlayerExp: &offVal, XoPlayerSRMode: "tap10"}
	if !sNil.equal(sOn) {
		t.Fatal("nil and *true XoRustPlayerExp should compare equal (default ON)")
	}
	if sNil.equal(sOff) {
		t.Fatal("settings.equal must detect XoRustPlayerExp disabled")
	}
	s14 := settings{XoRustPlayerExp: nil, XoPlayerSRMode: "tap14"}
	if sNil.equal(s14) {
		t.Fatal("settings.equal must detect XoPlayerSRMode change")
	}
}
