package app

import (
	"math"
	"testing"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

func TestStageVideoInsetsCalculation(t *testing.T) {
	t.Parallel()

	// 16:9 landscape video in a wide stage leaves pillarbox bars on left/right.
	ix, iy := stageVideoInsets(ui.Rect{W: 1400, H: 700}, 1920, 1080)
	wantX := float32((1400 - 700*16.0/9.0) / 2)
	if math.Abs(float64(ix-wantX)) > 0.5 || iy != 0 {
		t.Fatalf("wide landscape: got inset=(%.2f, %.2f), want (%.2f, 0)", ix, iy, wantX)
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

	// Wide stage: caption, progress bar, and right rail align to the 16:9 video frame.
	aWide, pWide := makeApp()
	ttWide := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() { aWide.stage(c, pWide) })
	}, 1400, 700)
	ttWide.Frame()
	ttWide.Frame()

	wantInsetX, _ := stageVideoInsets(ui.Rect{W: 1400, H: 700}, 1920, 1080)
	authorRect, ok := ttWide.Find("@测试作者")
	if !ok {
		t.Fatalf("missing author caption in wide stage: %q", ttWide.Texts())
	}
	if authorRect.X < wantInsetX {
		t.Errorf("caption overhangs left pillarbox: author.X=%.1f, video left=%.1f", authorRect.X, wantInsetX)
	}
	progRect, ok := ttWide.Find("进度")
	if !ok {
		t.Fatalf("missing progress bar in wide stage")
	}
	if progRect.X < wantInsetX {
		t.Errorf("progress bar overhangs left pillarbox: prog.X=%.1f, video left=%.1f", progRect.X, wantInsetX)
	}
	if progRect.X+progRect.W > 1400-wantInsetX+1 {
		t.Errorf("progress bar overhangs right pillarbox: prog.Right=%.1f, video right=%.1f", progRect.X+progRect.W, 1400-wantInsetX)
	}
	likeRect, ok := ttWide.Find("点赞")
	if !ok {
		t.Fatalf("missing right rail like button in wide stage")
	}
	if likeRect.X+likeRect.W > 1400-wantInsetX {
		t.Errorf("right rail overhangs right pillarbox: like.Right=%.1f, video right=%.1f", likeRect.X+likeRect.W, 1400-wantInsetX)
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
