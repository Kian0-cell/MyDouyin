package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestDoubleSpaceLikeAndCustomShortcuts(t *testing.T) {
	t.Parallel()

	now := time.Now()
	p := stub("推荐", 1)
	p.list[0].v = testNormalVideo("v-space", "空格点赞")
	liked := 0
	a := withRoots(&app{
		pages:        []*page{p},
		settingsFile: filepath.Join(t.TempDir(), "settings.json"),
		posted:       make(chan func(), 16),
		now:          func() time.Time { return now },
		setLiked: func(_ string, on bool) error {
			if on {
				liked++
			}
			return nil
		},
	})
	a.signedIn = true

	toggle := a.playPause(false, false)
	if toggle == nil {
		t.Fatal("expected playPause handler")
	}

	// 1. Rapid double Space within doubleSpaceLikeWindow: 1st defers pause (no
	// pause hiccup!), 2nd cancels pending pause and triggers like directly.
	toggle()
	if a.paused {
		t.Fatal("first space must not pause immediately while waiting for double-space like")
	}
	now = now.Add(150 * time.Millisecond)
	toggle()
	if a.paused {
		t.Fatal("second space within window should stay playing without pausing")
	}
	waitPosted(t, a, func() bool { return liked == 1 })
	if !p.list[0].v.Liked {
		t.Fatal("double space should mark video liked")
	}

	// 2. Single Space followed by > doubleSpaceLikeWindow pauses cleanly; another
	// single Space resumes (no like).
	now = now.Add(400 * time.Millisecond)
	toggle()
	if a.paused {
		t.Fatal("first space should wait window before pausing")
	}
	now = now.Add(doubleSpaceLikeWindow + 20*time.Millisecond)
	a.flushPendingSpaceTap()
	if !a.paused {
		t.Fatal("single space should pause once double-tap window elapses")
	}
	now = now.Add(400 * time.Millisecond)
	toggle()
	now = now.Add(doubleSpaceLikeWindow + 20*time.Millisecond)
	a.flushPendingSpaceTap()
	if a.paused {
		t.Fatal("second slow space should resume")
	}
	if liked != 1 {
		t.Fatalf("slow spaces should not trigger like, got liked=%d", liked)
	}

	// 3. Disabling DoubleSpaceLike toggles pause immediately on first Space and persists.
	a.doubleSpaceLikeOff = true
	toggleImmediate := a.playPause(false, false)
	toggleImmediate()
	if !a.paused {
		t.Fatal("with doubleSpaceLikeOff=true, first space must pause immediately")
	}
	toggleImmediate()
	if a.paused {
		t.Fatal("with doubleSpaceLikeOff=true, second space must resume immediately")
	}
	a.bindKey(actMute, 0, keyCombo{0, ui.KeyU})
	a.bindKey(actHGDanmaku, 0, keyCombo{0, ui.KeyT})
	flushTestSettings(t, a)

	reloaded := &app{}
	reloaded.loadSettings(a.settingsFile)
	if !reloaded.doubleSpaceLikeOff {
		t.Fatal("doubleSpaceLikeOff did not persist")
	}
	if got := reloaded.bound(actMute).combos; len(got) != 1 || got[0].key != ui.KeyU {
		t.Fatalf("actMute binding = %+v, want KeyU", got)
	}
	if got := reloaded.bound(actHGDanmaku).combos; len(got) != 1 || got[0].key != ui.KeyT {
		t.Fatalf("actHGDanmaku binding = %+v, want KeyT", got)
	}
}
