package video

import (
	"testing"
	"time"
)

func TestSnapStandardFPS(t *testing.T) {
	cases := []struct {
		raw, want float64
	}{
		{23.976, 24},
		{24.98, 25},
		{25.02, 25},
		{29.97, 30},
		{50.0, 50},
		{59.94, 60},
		{89.5, 90},
		{119.88, 120},
		{143.9, 144},
	}
	for _, tc := range cases {
		if got := snapStandardFPS(tc.raw); got != tc.want {
			t.Fatalf("snapStandardFPS(%v) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestPacingIntervalSupportsMultiFPS(t *testing.T) {
	// 25fps -> 20ms (50Hz exact harmonic), 30fps -> ~16.67ms, 60fps -> ~8.33ms, 120fps -> ~4.17ms.
	if d := pacingInterval(25, 0); d != 20*time.Millisecond {
		t.Fatalf("25fps interval = %v, want 20ms", d)
	}
	if d := pacingInterval(30, 0); d < 16*time.Millisecond || d > 17*time.Millisecond {
		t.Fatalf("30fps interval = %v, want ~16.67ms", d)
	}
	if d := pacingInterval(60, 0); d < 8*time.Millisecond || d > 9*time.Millisecond {
		t.Fatalf("60fps interval = %v, want ~8.33ms", d)
	}
	if d := pacingInterval(120, 0); d < 4*time.Millisecond || d > 4500*time.Microsecond {
		t.Fatalf("120fps interval = %v, want ~4.17ms", d)
	}
	// Explicit 25fps cap on a 60fps stream slows pacing to 20ms to save GPU/VSR power.
	if d := pacingInterval(60, 25); d != 20*time.Millisecond {
		t.Fatalf("60fps capped to 25fps = %v, want 20ms", d)
	}
	// Explicit 30fps cap on a 60fps stream slows pacing to ~16.67ms.
	if d := pacingInterval(60, 30); d < 16*time.Millisecond || d > 17*time.Millisecond {
		t.Fatalf("60fps capped to 30fps = %v, want ~16.67ms", d)
	}
}
