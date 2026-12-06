package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestStageVideoFit(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		bounds     ui.Rect
		vidW, vidH int
		want       ui.Fit
	}{
		{"16:9 maximized stage eliminates narrow pillarbox", ui.Rect{W: 1840, H: 980}, 1920, 1080, ui.Cover},
		{"16:9 wide stage 1400x700 uses cover", ui.Rect{W: 1400, H: 700}, 1920, 1080, ui.Cover},
		{"16:9 with comments open (letterboxed) stays contain", ui.Rect{W: 800, H: 760}, 1920, 1080, ui.Contain},
		{"4:3 landscape stays contain to avoid heavy crop", ui.Rect{W: 1400, H: 700}, 1440, 1080, ui.Contain},
		{"9:16 portrait stays contain", ui.Rect{W: 1280, H: 820}, 1080, 1920, ui.Contain},
		{"1:1 square stays contain", ui.Rect{W: 1280, H: 720}, 1080, 1080, ui.Contain},
		{"unknown video size stays contain", ui.Rect{W: 1400, H: 700}, 0, 0, ui.Contain},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stageVideoFit(tc.bounds, tc.vidW, tc.vidH); got != tc.want {
				t.Fatalf("stageVideoFit(%+v, %dx%d) = %v, want %v", tc.bounds, tc.vidW, tc.vidH, got, tc.want)
			}
		})
	}
}
