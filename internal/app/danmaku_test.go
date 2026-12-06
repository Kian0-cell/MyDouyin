package app

import (
	"fmt"
	"testing"
	"time"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/hg"
	"douyin/internal/rr"

	"github.com/egoist/mygo/ui"
)

func TestDanmakuFieldPruneBounded(t *testing.T) {
	t.Parallel()
	a := &app{}
	var f dmField

	const total = 10000
	list := make([]dy.Danmaku, total)
	for i := range total {
		list[i] = dy.Danmaku{
			At:   time.Duration(i) * 100 * time.Millisecond,
			Text: fmt.Sprintf("弹幕内容-%d", i),
		}
	}

	const flightDur = 8 * time.Second
	for step := 1; step <= total/10; step++ {
		at := time.Duration(step) * time.Second
		flyDanmakuIn(a, &f, list, sameDanmaku, at, 1280, 720, flightDur, dmPointer{})
		if len(f.lane) > dmPruneLaneLimit {
			t.Fatalf("at %v: len(f.lane) = %d, want <= %d", at, len(f.lane), dmPruneLaneLimit)
		}
		if len(f.group) > dmPruneLaneLimit {
			t.Fatalf("at %v: len(f.group) = %d, want <= %d", at, len(f.group), dmPruneLaneLimit)
		}
		if len(f.repeat) > dmPruneRepeatLimit {
			t.Fatalf("at %v: len(f.repeat) = %d, want <= %d", at, len(f.repeat), dmPruneRepeatLimit)
		}
	}

	// Verify held comments are preserved by prune until released.
	heldDM := dy.Danmaku{At: 0, Text: "悬停保留弹幕"}
	f.lane[heldDM] = 0
	f.group[heldDM] = &dmGroup{d: heldDM, n: 1}
	f.held = map[dy.Danmaku]*dmHeld{heldDM: {since: time.Second, still: true}}
	f.prune(2000*time.Second, flightDur)
	if _, ok := f.lane[heldDM]; !ok {
		t.Fatal("prune removed held comment from f.lane")
	}
	if _, ok := f.group[heldDM]; !ok {
		t.Fatal("prune removed held comment from f.group")
	}
	delete(f.held, heldDM)
	f.prune(2000*time.Second, flightDur)
	if _, ok := f.lane[heldDM]; ok {
		t.Fatal("prune failed to remove expired unheld comment from f.lane")
	}
	if _, ok := f.group[heldDM]; ok {
		t.Fatal("prune failed to remove expired unheld comment from f.group")
	}
}

func TestBiliLiveDanmakuTrimPrunesField(t *testing.T) {
	t.Parallel()
	a := &app{}
	lp := &biliLivePlayer{
		startedAt: time.Now().Add(-20 * time.Minute),
	}

	const total = biliLiveMaxMessages * 4
	for i := range total {
		// Advance startedAt backwards so each event has a monotonically increasing `at`.
		lp.startedAt = lp.startedAt.Add(-200 * time.Millisecond)
		a.biliHandleLiveEvent(lp, bili.LiveEvent{
			Kind:  bili.LiveEventDanmaku,
			User:  "观众",
			Text:  fmt.Sprintf("直播弹幕-%d", i),
			Color: 0xFFFFFF,
		})
		if i%20 == 0 {
			at := time.Since(lp.startedAt)
			flyDanmakuArea(a, &lp.dm, lp.screenDMs, func(d bili.Danmaku) dy.Danmaku {
				return dy.Danmaku{At: d.At, Text: d.Text}
			}, at, 1280, 720, dmPointer{})
		}
	}

	if len(lp.screenDMs) > biliLiveMaxMessages {
		t.Fatalf("len(lp.screenDMs) = %d, want <= %d", len(lp.screenDMs), biliLiveMaxMessages)
	}
	if len(lp.dm.lane) > biliLiveMaxMessages {
		t.Fatalf("len(lp.dm.lane) = %d, want <= %d", len(lp.dm.lane), biliLiveMaxMessages)
	}
	if len(lp.dm.group) > biliLiveMaxMessages {
		t.Fatalf("len(lp.dm.group) = %d, want <= %d", len(lp.dm.group), biliLiveMaxMessages)
	}
	if len(lp.dm.repeat) > dmPruneRepeatLimit {
		t.Fatalf("len(lp.dm.repeat) = %d, want <= %d", len(lp.dm.repeat), dmPruneRepeatLimit)
	}
}

func TestDanmakuClearCanvasesOnModeSwitchAndStop(t *testing.T) {
	t.Parallel()
	a, _, _ := newBiliTestApp(t, &stubBiliService{})
	seedCaches := func() {
		sh := a.danmakuText("测试弹幕画布释放")
		if a.dmSprites.m == nil {
			a.dmSprites.m = map[*dmShaped]*dmSprite{}
		}
		a.dmSprites.m[sh] = &dmSprite{sh: sh}
		a.danmakuBadge(2)
		a.danmakuBadge(12)
		if len(a.dmSprites.m) == 0 || len(a.dmBadges) == 0 {
			t.Fatal("failed to seed dmSprites and dmBadges")
		}
	}
	assertCleared := func(what string) {
		t.Helper()
		if len(a.dmSprites.m) != 0 {
			t.Fatalf("%s left %d dmSprites retained", what, len(a.dmSprites.m))
		}
		if len(a.dmBadges) != 0 {
			t.Fatalf("%s left %d dmBadges retained", what, len(a.dmBadges))
		}
	}

	// Direct clearDanmakuCanvases clears both sprites and badges.
	seedCaches()
	a.clearDanmakuCanvases()
	assertCleared("clearDanmakuCanvases")

	// Switching modes clears both sprites and badges.
	seedCaches()
	a.switchMode(modeBili)
	assertCleared("switchMode")

	// Stopping players clears both sprites and badges.
	seedCaches()
	a.biliStopPlayer()
	assertCleared("biliStopPlayer")

	seedCaches()
	a.biliStopLive()
	assertCleared("biliStopLive")

	seedCaches()
	a.rrStopPlayer()
	assertCleared("rrStopPlayer")

	seedCaches()
	a.hgStopPlayer()
	assertCleared("hgStopPlayer")
}

func TestHGFeedReplacementReleasesDanmakuCanvases(t *testing.T) {
	comments := []hg.Danmaku{
		{At: time.Second, Text: "重叠弹幕"},
		{At: 1100 * time.Millisecond, Text: "重叠弹幕"},
	}
	old := &hgPlayer{
		series:   hg.Series{ID: "old"},
		episodes: []hg.Episode{{ID: "old-ep"}},
		feed:     true,
		pl:       players{vp: &fakeHGVideoPlayer{dur: time.Minute, pos: 2 * time.Second}},
		danmaku:  comments,
	}
	a := withRoots(&app{mode: modeHongguo, pages: []*page{stub("feed", 1)}, hg: &hgApp{player: old}})
	now := time.Now()
	a.now = func() time.Time { return now }
	tt := ui.NewTesterWith(func(c *ui.Context) { a.hgStage(c, a.hg, a.hg.player) }, 640, 360, ui.TesterOptions{Now: now})
	a.now = tt.Now
	sh := a.danmakuText(comments[0].Text)
	badgeKey := dmBadgeKey{n: 2, size: a.danmakuStyle().Size}
	sprite, badge := a.dmSprites.m[sh], a.dmBadges[badgeKey]
	if sprite == nil || sprite.cv == nil || badge == nil || badge.cv == nil {
		t.Fatal("first drama did not paint sprite and badge canvases")
	}

	a.hgFeedOpen(hg.Series{ID: "next"})
	next := a.hg.player
	if next == old || next.series.ID != "next" || !next.feed {
		t.Fatal("刷剧 did not replace the drama player")
	}
	if len(a.dmSprites.m) != 0 || len(a.dmBadges) != 0 {
		t.Errorf("replacing the drama retained %d sprites and %d badges", len(a.dmSprites.m), len(a.dmBadges))
	}

	next.episodes = []hg.Episode{{ID: "next-ep"}}
	next.pl.vp = &fakeHGVideoPlayer{dur: time.Minute, pos: 2 * time.Second}
	next.danmaku = comments
	tt.Frame()
	newSprite, newBadge := a.dmSprites.m[sh], a.dmBadges[badgeKey]
	if newSprite == nil || newSprite.cv == nil || newSprite.cv == sprite.cv ||
		newBadge == nil || newBadge.cv == nil || newBadge.cv == badge.cv {
		t.Fatal("the new drama did not paint with fresh sprite and badge canvases")
	}
}

// delayedSeekPlayer keeps the pre-seek clock visible until the test completes the seek.
type delayedSeekPlayer struct{ fakeHGVideoPlayer }

func (p *delayedSeekPlayer) Seek(target time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seeks = append(p.seeks, target)
	p.seeking = true
}

func (p *delayedSeekPlayer) completeSeek() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pos = p.seeks[len(p.seeks)-1]
	p.seeking = false
}

func TestLongVideoReplayResetsDanmakuLanes(t *testing.T) {
	const end = 12 * time.Minute
	opening := dy.Danmaku{At: time.Second, Text: "片头弹幕"}
	comments := []dy.Danmaku{opening}
	for i := range dmLanesMax {
		comments = append(comments, dy.Danmaku{At: end - time.Second, Text: fmt.Sprintf("片尾弹幕-%d", i)})
	}

	for _, name := range []string{"Bilibili", "Hongguo", "Renren"} {
		t.Run(name, func(t *testing.T) {
			vp := &delayedSeekPlayer{fakeHGVideoPlayer: fakeHGVideoPlayer{dur: end}}
			a := withRoots(&app{pages: []*page{stub("feed", 1)}, dmMergeOff: true})
			var dm *dmField
			var replay func()
			var stage func(*ui.Context)
			switch name {
			case "Bilibili":
				bp := &biliPlayer{video: bili.Video{BVID: "BV1replay"}, pl: players{vp: vp}, finished: true, paused: true}
				for _, d := range comments {
					bp.danmaku = append(bp.danmaku, bili.Danmaku{At: d.At, Text: d.Text})
				}
				a.mode, a.bili = modeBili, &biliApp{player: bp}
				dm, replay = &bp.dm, a.biliTogglePlay
				stage = func(c *ui.Context) { a.biliStage(c, a.bili, bp, false) }
			case "Hongguo":
				hp := &hgPlayer{episodes: []hg.Episode{{ID: "ep1"}}, pl: players{vp: vp}, finished: true, paused: true}
				for _, d := range comments {
					hp.danmaku = append(hp.danmaku, hg.Danmaku{At: d.At, Text: d.Text})
				}
				a.mode, a.hg = modeHongguo, &hgApp{player: hp}
				dm, replay = &hp.dm, a.hgTogglePlay
				stage = func(c *ui.Context) { a.hgStage(c, a.hg, hp) }
			case "Renren":
				rp := &rrPlayer{drama: rr.Drama{ID: "rr1"}, pl: players{vp: vp}, finished: true, paused: true}
				for _, d := range comments {
					rp.danmaku = append(rp.danmaku, rr.Danmaku{At: d.At, Text: d.Text})
				}
				a.mode, a.rr = modeRenren, &rrApp{player: rp}
				dm, replay = &rp.dm, a.rrTogglePlay
				stage = func(c *ui.Context) { a.rrStage(c, a.rr, rp, false) }
			}

			now := time.Now()
			a.now = func() time.Time { return now }
			tt := ui.NewTesterWith(stage, 640, 360, ui.TesterOptions{Now: now})
			a.now = tt.Now
			vp.setPos(end)
			tt.Frame()
			if dm.lanes == 0 {
				t.Fatal("ending danmaku never laid out")
			}
			for lane, tail := range dm.tail[:dm.lanes] {
				if !tail.used || tail.at != end-time.Second {
					t.Fatalf("closing comments did not fill lane %d", lane)
				}
			}

			replay()
			if !vp.Seeking() || vp.Position() != end || len(vp.seeks) != 1 || vp.seeks[0] != 0 {
				t.Fatal("replay did not start a pending seek from the end to zero")
			}
			tt.Frame() // The old position is still visible when the overlay paints.
			vp.completeSeek()
			tt.Frame()
			vp.setPos(2 * time.Second)
			tt.Frame()

			lane, placed := dm.lane[opening]
			withDanmaku := tt.Image()
			a.dmOff = true
			tt.Frame()
			withoutDanmaku := tt.Image()
			pixels := 0
			laneY := dmTop + max(0, lane)*a.dmLaneHeight()
			for y := laneY; y < laneY+a.dmLaneHeight(); y++ {
				for x := 0; x < withDanmaku.Bounds().Dx(); x++ {
					if withDanmaku.RGBAAt(x, y) != withoutDanmaku.RGBAAt(x, y) {
						pixels++
					}
				}
			}
			if !placed || lane < 0 || lane >= dm.lanes || pixels == 0 {
				t.Fatalf("opening danmaku after replay: placed=%v lane=%d painted pixels=%d", placed, lane, pixels)
			}
			t.Logf("opening danmaku after replay: lane=%d painted pixels=%d", lane, pixels)
		})
	}
}

// Holding 2x (boost) and releasing back to 1x must keep on-screen comments at
// continuous x positions in the same lanes, never resurrect already-crossed
// comments when flightDur doubles, and never drop comments launched during 2x
// when flightDur halves back.
func TestDanmakuHoldAndRelease2xDoesNotJumpOrResurrect(t *testing.T) {
	t.Parallel()
	oldGone := dy.Danmaku{At: 6 * time.Second, Text: "早已飞走的旧弹幕"}
	onScreen := dy.Danmaku{At: 16 * time.Second, Text: "正在屏中的弹幕"}
	during2x := dy.Danmaku{At: 21 * time.Second, Text: "二倍速期间的新弹幕"}
	list := []dy.Danmaku{oldGone, onScreen, during2x}

	a := &app{speeds: [modeCount]float64{1}}
	f := &dmField{}
	const width = 800

	// 1. Play at 1x up to 20s: oldGone (6s) has already crossed (20-6=14s > 8s);
	// onScreen (16s) is halfway across the screen.
	before2x, _ := flyDanmaku(a, f, list, sameDanmaku, 20*time.Second, width)
	if len(before2x) != 1 || before2x[0].d != onScreen {
		t.Fatalf("at 20s (1x): got %+v, want only %q", before2x, onScreen.Text)
	}
	xBefore2x, yBefore2x := before2x[0].x, before2x[0].y

	// 2. User holds 2x (a.fwd.boosted = true): on the very next frame (20.016s),
	// onScreen must stay in the same lane and move slightly left (not jump right),
	// and oldGone must NOT be resurrected even though 20s-6s=14s < 16s.
	a.fwd.boosted = true
	atPress2x, _ := flyDanmaku(a, f, list, sameDanmaku, 20*time.Second+16*time.Millisecond, width)
	if len(atPress2x) != 1 || atPress2x[0].d != onScreen {
		t.Fatalf("on press 2x: got %+v, want only %q (oldGone must not resurrect)", atPress2x, onScreen.Text)
	}
	if atPress2x[0].y != yBefore2x {
		t.Fatalf("on press 2x: lane y jumped from %.1f to %.1f", yBefore2x, atPress2x[0].y)
	}
	if dx := xBefore2x - atPress2x[0].x; dx < 0 || dx > 5 {
		t.Fatalf("on press 2x: x jumped from %.2f to %.2f (dx=%.2f)", xBefore2x, atPress2x[0].x, dx)
	}

	// 3. Continue holding 2x to 26s (3 real seconds elapsed at 2x):
	// during2x (21s) is now on screen; onScreen (16s) is at 4+3=7s of 8s flight.
	beforeRelease, _ := flyDanmaku(a, f, list, sameDanmaku, 26*time.Second, width)
	posBeforeRelease := map[dy.Danmaku]dmFlying{}
	for _, fl := range beforeRelease {
		posBeforeRelease[fl.d] = fl
	}
	if _, ok := posBeforeRelease[onScreen]; !ok {
		t.Fatalf("at 26s (2x): expected %q still on screen, got %+v", onScreen.Text, beforeRelease)
	}
	if _, ok := posBeforeRelease[during2x]; !ok {
		t.Fatalf("at 26s (2x): expected %q on screen, got %+v", during2x.Text, beforeRelease)
	}

	// 4. User releases 2x back to 1x at 26.016s: both comments must remain in
	// their exact lanes with continuous x positions (no jump, no sudden vanish).
	a.fwd.boosted = false
	atRelease, _ := flyDanmaku(a, f, list, sameDanmaku, 26*time.Second+16*time.Millisecond, width)
	posAtRelease := map[dy.Danmaku]dmFlying{}
	for _, fl := range atRelease {
		posAtRelease[fl.d] = fl
	}
	for _, d := range []dy.Danmaku{onScreen, during2x} {
		prev := posBeforeRelease[d]
		cur, ok := posAtRelease[d]
		if !ok {
			t.Fatalf("on release 2x: %q vanished prematurely (was at x=%.2f)", d.Text, prev.x)
		}
		if cur.y != prev.y {
			t.Fatalf("on release 2x: %q lane y jumped from %.1f to %.1f", d.Text, prev.y, cur.y)
		}
		if dx := prev.x - cur.x; dx < 0 || dx > 5 {
			t.Fatalf("on release 2x: %q x jumped from %.2f to %.2f (dx=%.2f)", d.Text, prev.x, cur.x, dx)
		}
	}

	// 5. At 29.5s (1x, 8.5s after during2x.At=21s, but only 2.5s+3.5s=6s of real
	// flight time elapsed), during2x must STILL be flying smoothly across screen.
	atLater, _ := flyDanmaku(a, f, list, sameDanmaku, 29*time.Second+500*time.Millisecond, width)
	foundDuring2x := false
	for _, fl := range atLater {
		if fl.d == during2x {
			foundDuring2x = true
		}
	}
	if !foundDuring2x {
		t.Fatalf("at 29.5s (1x): %q dropped early before completing real-time flight; got %+v", during2x.Text, atLater)
	}
}
