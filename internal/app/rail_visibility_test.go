package app

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestHideRightRailButtonsAndPersist(t *testing.T) {
	t.Parallel()

	p := stub("推荐", 1)
	p.list[0].v = testNormalVideo("v-rail", "隐藏右侧栏")
	p.list[0].v.Likes, p.list[0].v.Collects, p.list[0].v.Shares = 12, 34, 56
	a := withRoots(&app{
		pages:        []*page{p},
		settingsFile: filepath.Join(t.TempDir(), "settings.json"),
		keepOverlay:  true,
	})

	tt := ui.NewTester(a.view, 1280, 820)
	tt.Frame()
	if _, ok := tt.Find("点赞"); !ok {
		t.Fatal("expected 点赞 visible by default")
	}
	if _, ok := tt.Find("收藏"); !ok {
		t.Fatal("expected 收藏 visible by default")
	}

	// Hide 点赞, 收藏, 分享 via settings state and confirm rail omits them while keeping 评论 & 更多.
	a.setRailHidden("like", true)
	a.setRailHidden("collect", true)
	a.setRailHidden("share", true)
	tt.Frame()
	if _, ok := tt.Find("点赞"); ok {
		t.Fatal("点赞 should be hidden")
	}
	if _, ok := tt.Find("收藏"); ok {
		t.Fatal("收藏 should be hidden")
	}
	if _, ok := tt.Find("分享"); ok {
		t.Fatal("分享 should be hidden")
	}
	if _, ok := tt.Find("评论"); !ok {
		t.Fatal("评论 should remain visible")
	}
	if _, ok := tt.Find("更多"); !ok {
		t.Fatal("更多 should remain visible")
	}

	// Verify settings.json round-trip persistence.
	flushTestSettings(t, a)
	reloaded := &app{}
	reloaded.loadSettings(a.settingsFile)
	if !reloaded.railHidden("like") || !reloaded.railHidden("collect") || !reloaded.railHidden("share") {
		t.Fatalf("hiddenRail did not persist: %+v", reloaded.hiddenRail)
	}
	if reloaded.railHidden("comments") || reloaded.railHidden("author") {
		t.Fatalf("unhidden buttons marked hidden: %+v", reloaded.hiddenRail)
	}
}
