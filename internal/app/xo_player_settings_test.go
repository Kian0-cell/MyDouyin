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

	s1 := settings{XoRustPlayerExp: false, XoPlayerSRMode: "tap10"}
	s2 := settings{XoRustPlayerExp: true, XoPlayerSRMode: "tap10"}
	if s1.equal(s2) {
		t.Fatal("settings.equal must detect XoRustPlayerExp change")
	}
	s3 := settings{XoRustPlayerExp: true, XoPlayerSRMode: "tap14"}
	if s2.equal(s3) {
		t.Fatal("settings.equal must detect XoPlayerSRMode change")
	}
}
