package app

import (
	"testing"

	"douyin/internal/media"
)

func TestEQPresetsAndPersistence(t *testing.T) {
	a := &app{}
	t.Cleanup(func() {
		media.SetGlobalEQ(media.EQConfig{Preset: "flat"})
	})

	a.applyEQPreset("harman")
	if !a.eq.Enabled || a.eq.Preset != "harman" {
		t.Fatalf("expected harman preset enabled, got %+v", a.eq)
	}
	if a.eqPresetName() != "哈曼曲线" {
		t.Fatalf("unexpected preset name: %q", a.eqPresetName())
	}
	a.applyEQPreset("bass")
	if !a.eq.Enabled || a.eq.Preset != "bass" {
		t.Fatalf("expected bass preset enabled, got %+v", a.eq)
	}
	if a.eqPresetName() != "重低音炮" {
		t.Fatalf("unexpected preset name: %q", a.eqPresetName())
	}
	if got := media.GlobalEQ(); got != a.eq {
		t.Fatalf("global EQ mismatch: got %+v, want %+v", got, a.eq)
	}

	// Reset flat preserves enabled state but zeroes bands & preamp.
	a.resetEQFlat()
	if !a.eq.Enabled || a.eq.Preset != "flat" || a.eq.PreampDB != 0 {
		t.Fatalf("resetEQFlat did not clear preset/preamp: %+v", a.eq)
	}
	for i, g := range a.eq.Bands {
		if g != 0 {
			t.Fatalf("band %d not zeroed after reset: %v", i, g)
		}
	}

	// Settings equality detects EQ changes.
	s1 := settings{EQ: a.eq}
	s2 := settings{EQ: a.eq}
	if !s1.equal(s2) {
		t.Fatal("identical EQ settings should compare equal")
	}
	s2.EQ.Bands[3] = 4.5
	if s1.equal(s2) {
		t.Fatal("different EQ band gains should not compare equal")
	}
}
