package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

func TestCommentFilterCapsulesAndWorksDuration(t *testing.T) {
	a := &app{}
	now := time.Now()
	sh := &sheet{
		tab: sheetTabComments,
		v:   dy.Video{ID: "v1", AuthorID: "author-1", Author: "蜡笔没有新"},
		items: []dy.Comment{
			{ID: "c1", Author: "路人甲", AuthorID: "u1", Text: "普通评论", Likes: 3, Time: now.Add(-2 * time.Hour)},
			{ID: "c2", Author: "蜡笔没有新", AuthorID: "author-1", Text: "作者回复大家", Likes: 12, Time: now.Add(-1 * time.Hour)},
			{ID: "c3", Author: "热评王", AuthorID: "u3", Text: "神评来了", Likes: 88, Time: now.Add(-3 * time.Hour), Pics: []dy.CommentPic{{Thumb: "https://example.test/1.jpg"}}},
		},
		done: true,
	}

	tt := ui.NewTester(func(c *ui.Context) { a.commentList(c, sh) }, 360, 640)
	tt.Frame()
	if !tt.HasText("默认") || !tt.HasText("最新") || !tt.HasText("高赞") || !tt.HasText("仅看作者") || !tt.HasText("带图") {
		t.Fatalf("missing comment filter capsules: %q", tt.Texts())
	}
	if !tt.HasText("热评") {
		t.Fatalf("expected 热评 badge for 88-like comment: %q", tt.Texts())
	}

	// Filter: 仅看作者
	if err := tt.Click(tl("仅看作者")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("作者回复大家") || tt.HasText("普通评论") {
		t.Fatalf("仅看作者 filter failed: %q", tt.Texts())
	}

	// Filter: 带图
	if err := tt.Click(tl("带图")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("神评来了") || tt.HasText("作者回复大家") {
		t.Fatalf("带图 filter failed: %q", tt.Texts())
	}
}
