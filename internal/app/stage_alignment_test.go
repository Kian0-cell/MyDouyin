package app

import (
	"math"
	"testing"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

func TestStageVideoInsetsCalculation(t *testing.T) {
	t.Parallel()

	// Smart Full Cover (default borderlessSmartFull):
	// 0%-crop GPU non-linear center-1:1 panorama (ui.FillBox + xo.SetSmartWarp)
	// for landscape videos in landscape stages within arRatio <= 1.25 (ZERO black
	// bars, ZERO top/bottom title or subtitle clipping, true 1:1 center!).
	if got := stageVideoFit(ui.Rect{W: 1816, H: 968}, 960, 540); got != ui.FillBox {
		t.Fatalf("smart_full maximized 16:9 stage: got fit=%v, want ui.FillBox (0%% crop GPU panorama)", got)
	}
	if got := stageVideoFit(ui.Rect{W: 1280, H: 700}, 1920, 1080); got != ui.FillBox {
		t.Fatalf("smart_full 1280x700 16:9 stage: got fit=%v, want ui.FillBox", got)
	}
	if ix, iy := stageVideoInsets(ui.Rect{W: 1816, H: 968}, 960, 540); ix != 0 || iy != 0 {
		t.Fatalf("smart_full maximized 16:9 insets: got (%.2f, %.2f), want (0, 0)", ix, iy)
	}
	// Extreme ratio gap (> 1.25, e.g. 4:3 in 2:1 ultrawide): falls back to ui.Contain in smart_full.
	if got := stageVideoFit(ui.Rect{W: 1400, H: 700}, 1440, 1080); got != ui.Contain {
		t.Fatalf("smart_full 4:3 in 2:1 stage (arRatio=1.5 > 1.25): got fit=%v, want ui.Contain", got)
	}

	// Force Cover mode uses uniform aspect-locked ui.Cover (NEVER ui.FillBox stretching!).
	if got := stageVideoFitMode(ui.Rect{W: 1816, H: 968}, 960, 540, borderlessForceCover); got != ui.Cover {
		t.Fatalf("force_cover 16:9 stage: got fit=%v, want ui.Cover", got)
	}
	if got := stageVideoFitMode(ui.Rect{W: 1400, H: 700}, 1440, 1080, borderlessForceCover); got != ui.Cover {
		t.Fatalf("force_cover 4:3 in 2:1 stage: got fit=%v, want ui.Cover", got)
	}

	// Mild mode restricts uniform Cover to <= 6% ratio difference (<=3% per side).
	if got := stageVideoFitMode(ui.Rect{W: 1400, H: 700}, 1920, 1080, borderlessMild); got != ui.Contain {
		t.Fatalf("mild mode on 2:1 stage: got fit=%v, want ui.Contain", got)
	}
	if got := stageVideoFitMode(ui.Rect{W: 1280, H: 700}, 1920, 1080, borderlessMild); got != ui.Cover {
		t.Fatalf("mild mode on 1280x700 16:9 (arRatio=1.028 <= 1.06): got fit=%v, want ui.Cover", got)
	}

	// Off mode stays strictly ui.Contain.
	if got := stageVideoFitMode(ui.Rect{W: 1280, H: 700}, 1920, 1080, borderlessOff); got != ui.Contain {
		t.Fatalf("off mode: got fit=%v, want ui.Contain", got)
	}

	// Portrait 9:16 and 1:1 square videos MUST stay strictly untouched (ui.Contain)!
	if got := stageVideoFit(ui.Rect{W: 1280, H: 820}, 1080, 1920); got != ui.Contain {
		t.Fatalf("portrait video in wide stage: got fit=%v, want ui.Contain", got)
	}
	if got := stageVideoFit(ui.Rect{W: 560, H: 900}, 1080, 1920); got != ui.Contain {
		t.Fatalf("portrait video in narrow portrait stage: got fit=%v, want ui.Contain", got)
	}
	if got := stageVideoFit(ui.Rect{W: 1190, H: 700}, 1080, 1080); got != ui.Contain {
		t.Fatalf("square video: got fit=%v, want ui.Contain", got)
	}

	// Opening comments sheet forces strict ui.Contain (smoothly animated in 180ms lockstep).
	aWithSheet := &app{sheet: &sheet{}}
	s16x9 := &slot{v: dy.Video{W: 1920, H: 1080}}
	if got := aWithSheet.stageMediaFit(s16x9, ui.Rect{W: 1440, H: 878}); got != ui.Contain {
		t.Fatalf("stageMediaFit with open comments sheet (1440x878): got %v, want ui.Contain", got)
	}
	// Landscape 16:9 in a portrait/tall narrow stage (e.g. narrow comments-open window) is letterboxed.
	ix, iy := stageVideoInsets(ui.Rect{W: 700, H: 760}, 1920, 1080)
	wantY := float32((760 - 700*9.0/16.0) / 2)
	if ix != 0 || math.Abs(float64(iy-wantY)) > 0.5 {
		t.Fatalf("letterboxed landscape in tall stage: got inset=(%.2f, %.2f), want (0, %.2f)", ix, iy, wantY)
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

func TestCollapsedCaptionWidthAndExpand(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 1)
	s := p.list[0]
	s.v.Desc = "反差感最强的穿搭风格里，一定有看起来端庄正统的学院风 SENSTREET「风格与造型解析」本期带你了解经典又百变的学院风着装，既能演绎端庄精致的优等生形象，也能衬托出叛逆危险的另一面 #时尚 #学院风"
	a := withRoots(&app{pages: []*page{p}})
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Size(1920, 960).Background(ui.RGB(0, 0, 0)).Children(func() {
			a.caption(c, p, s, 900, 1, true)
		})
	}, 1920, 960)
	tt.Frame()
	tt.Frame()

	expandBtn, ok := tt.Find("展开")
	if !ok {
		t.Fatalf("expected long caption on 1920px stage to wrap within compact width and show 展开 button; texts=%q", tt.Texts())
	}
	if expandBtn.X > 100 {
		t.Fatalf("expected 展开 button aligned on the left, got X=%.1f", expandBtn.X)
	}
	descRect, ok := tt.Find(s.v.Desc)
	if !ok {
		t.Fatalf("missing caption description text; texts=%q", tt.Texts())
	}
	if descRect.W > 460 {
		t.Fatalf("collapsed caption too wide on 1920px stage: got W=%.1f, want <= 460", descRect.W)
	}
	if err := tt.Click("展开"); err != nil {
		t.Fatalf("click 展开 failed: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("收起"); !ok {
		t.Fatalf("expected 收起 button after expanding caption")
	}
}
