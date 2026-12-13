package app

import (
	"math"
	"testing"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

func TestStageVideoInsetsCalculation(t *testing.T) {
	t.Parallel()

	// 16:9 landscape video in a maximized 16:9 desktop stage (1816x968 -> fitW=1720.9, 94.8% >= 90%)
	// uses Zero-Crop Smart Borderless (ui.FillBox) so thin side black bars disappear with 0% subtitle crop.
	if got := stageVideoFit(ui.Rect{W: 1816, H: 968}, 960, 540); got != ui.FillBox {
		t.Fatalf("maximized 16:9 desktop stage: got fit=%v, want ui.FillBox", got)
	}
	if ix, iy := stageVideoInsets(ui.Rect{W: 1816, H: 968}, 960, 540); ix != 0 || iy != 0 {
		t.Fatalf("maximized 16:9 Smart Borderless: got inset=(%.2f, %.2f), want (0, 0)", ix, iy)
	}

	// 16:9 landscape video in an almost-matching stage (1280x700 -> fitW=1244.4 >= 90% of 1280)
	// uses Zero-Crop Smart Borderless (ui.FillBox, inset=0,0).
	if got := stageVideoFit(ui.Rect{W: 1280, H: 700}, 1920, 1080); got != ui.FillBox {
		t.Fatalf("near-matching 16:9 landscape: got fit=%v, want ui.FillBox", got)
	}
	ix, iy := stageVideoInsets(ui.Rect{W: 1280, H: 700}, 1920, 1080)
	if ix != 0 || iy != 0 {
		t.Fatalf("Smart Borderless 16:9 landscape: got inset=(%.2f, %.2f), want (0, 0)", ix, iy)
	}

	// 16:9 landscape video in a true 2:1 ultrawide stage (1400x700 -> fitW=1244.4, 88.9% < 90%)
	// stays ui.Contain so faces are never distorted and burned-in subtitles are never cropped.
	if got := stageVideoFit(ui.Rect{W: 1400, H: 700}, 1920, 1080); got != ui.Contain {
		t.Fatalf("wide 2:1 stage with 16:9 landscape: got fit=%v, want ui.Contain", got)
	}
	ix, iy = stageVideoInsets(ui.Rect{W: 1400, H: 700}, 1920, 1080)
	wantWideX := float32((1400 - 700*16.0/9.0) / 2)
	if math.Abs(float64(ix-wantWideX)) > 0.5 || iy != 0 {
		t.Fatalf("wide 2:1 stage 16:9 landscape: got inset=(%.2f, %.2f), want (%.2f, 0)", ix, iy, wantWideX)
	}

	// 4:3 landscape video in a wide stage stays ui.Contain and returns exact horizontal inset for danmaku.
	if got := stageVideoFit(ui.Rect{W: 1400, H: 700}, 1440, 1080); got != ui.Contain {
		t.Fatalf("4:3 landscape: got fit=%v, want ui.Contain", got)
	}
	ix, iy = stageVideoInsets(ui.Rect{W: 1400, H: 700}, 1440, 1080)
	wantX := float32((1400 - 700*4.0/3.0) / 2)
	if math.Abs(float64(ix-wantX)) > 0.5 || iy != 0 {
		t.Fatalf("4:3 landscape: got inset=(%.2f, %.2f), want (%.2f, 0)", ix, iy, wantX)
	}

	// 9:16 portrait and 1:1 square videos stay full-width so the bottom bar isn't cramped.
	ix, iy = stageVideoInsets(ui.Rect{W: 1280, H: 820}, 1080, 1920)
	if ix != 0 || iy != 0 {
		t.Fatalf("portrait video: got inset=(%.2f, %.2f), want (0, 0)", ix, iy)
	}
	ix, iy = stageVideoInsets(ui.Rect{W: 1190, H: 700}, 1080, 1080)
	if ix != 0 || iy != 0 {
		t.Fatalf("square video: got inset=(%.2f, %.2f), want (0, 0)", ix, iy)
	}

	// 16:9 landscape video in a narrow stage (e.g. right comments open) is letterboxed.
	ix, iy = stageVideoInsets(ui.Rect{W: 800, H: 760}, 1920, 1080)
	if ix != 0 || math.Abs(float64(iy-155)) > 0.5 {
		t.Fatalf("letterboxed landscape: got inset=(%.2f, %.2f), want (0, 155)", ix, iy)
	}
}

func TestStageOverlaysAlignToVideoBounds(t *testing.T) {
	t.Parallel()

	makeApp := func() (*app, *page) {
		p := &page{
			title: "推荐",
			list: []*slot{{
				v: dy.Video{
					ID:       "v-align",
					Author:   "测试作者",
					AuthorID: "sec-1",
					Desc:     "横屏视频边界对齐测试",
					W:        1920,
					H:        1080,
				},
			}},
		}
		a := withRoots(&app{
			pages:       []*page{p},
			keepOverlay: true,
		})
		return a, p
	}

	// Wide stage: caption, progress bar, and right rail stay flush to stage outer edges (never jumping inward).
	aWide, pWide := makeApp()
	ttWide := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() { aWide.stage(c, pWide) })
	}, 1400, 700)
	ttWide.Frame()
	ttWide.Frame()

	authorRect, ok := ttWide.Find("@测试作者")
	if !ok {
		t.Fatalf("missing author caption in wide stage: %q", ttWide.Texts())
	}
	if authorRect.X > 40 {
		t.Errorf("caption should stay flush to stage left edge: author.X=%.1f", authorRect.X)
	}
	progRect, ok := ttWide.Find("进度")
	if !ok {
		t.Fatalf("missing progress bar in wide stage")
	}
	if progRect.X > 40 {
		t.Errorf("progress bar should stay flush to stage left edge: prog.X=%.1f", progRect.X)
	}
	likeRect, ok := ttWide.Find("点赞")
	if !ok {
		t.Fatalf("missing right rail like button in wide stage")
	}
	if likeRect.X+likeRect.W < 1340 {
		t.Errorf("right rail should stay flush to stage right edge: like.Right=%.1f", likeRect.X+likeRect.W)
	}

	// Narrow stage (comment drawer open): fitted 16:9 height is 450 (< 680), so rail switches to compact icons.
	aNarrow, pNarrow := makeApp()
	ttNarrow := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() { aNarrow.stage(c, pNarrow) })
	}, 800, 760)
	ttNarrow.Frame()
	ttNarrow.Frame()

	avatarRect, ok := ttNarrow.Find("TA的作品")
	if !ok {
		t.Fatalf("missing avatar button in narrow stage")
	}
	// Normal avatarSize is 34+16=50; compact avatarSize is 28+16=44 (+border).
	if avatarRect.W >= 49 {
		t.Errorf("expected compact right rail when letterboxed video height < 680, got avatar width %.1f", avatarRect.W)
	}
}

func TestSmartEdgeToEdgeStage(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	p := a.cur()
	if !a.smartEdgeToEdge(p) {
		t.Fatal("expected smartEdgeToEdge true during normal video playback")
	}
	a.smartBorderlessOff = true
	if a.smartEdgeToEdge(p) {
		t.Fatal("expected smartEdgeToEdge false when smartBorderlessOff is true")
	}
	a.smartBorderlessOff = false
	a.sheet = &sheet{}
	if a.smartEdgeToEdge(p) {
		t.Fatal("expected smartEdgeToEdge false when comments sheet is open")
	}
}

func TestSuperResBadgeOpacityRoundTrip(t *testing.T) {
	t.Parallel()
	sf := t.TempDir() + "/settings.json"
	a := &app{settingsFile: sf}
	if got := a.badgeOpacity(); math.Abs(got-defaultSuperResBadgeOpacity) > 1e-6 {
		t.Fatalf("default badgeOpacity = %v, want %v", got, defaultSuperResBadgeOpacity)
	}
	a.setBadgeOpacity(0.0)
	a.saveSettings()
	flushTestSettings(t, a)

	next := &app{}
	next.loadSettings(sf)
	if !next.superResBadgeOpacitySet || next.badgeOpacity() != 0.0 {
		t.Fatalf("reloaded 0%% opacity = (%v, set=%v), want (0, true)", next.badgeOpacity(), next.superResBadgeOpacitySet)
	}

	next.setBadgeOpacity(0.35)
	next.saveSettings()
	flushTestSettings(t, next)
	third := &app{}
	third.loadSettings(sf)
	if math.Abs(third.badgeOpacity()-0.35) > 1e-6 {
		t.Fatalf("reloaded 35%% opacity = %v, want 0.35", third.badgeOpacity())
	}
}
