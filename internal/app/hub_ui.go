package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/hg"
	"douyin/internal/hub"
	livepkg "douyin/internal/live"
	"douyin/internal/media"
	"douyin/internal/plugin"
	"douyin/internal/rr"
	"douyin/internal/xo"
	"douyin/internal/yt"

	"github.com/egoist/mygo/ui"
)

// openHubLog opens hub.json beside the settings, or keeps it in memory when
// there is no settings file (tests, a settings-less run).
func (a *app) openHubLog() {
	path := ""
	if a.settingsFile != "" {
		path = filepath.Join(filepath.Dir(a.settingsFile), "hub.json")
	}
	l, err := hub.OpenLog(path)
	if err != nil {
		log.Printf("douyin: hub history: %v", err)
		l, _ = hub.OpenLog("")
	}
	l.SetPause(a.incognitoPause())
	l.SetSearchRetentionDays(a.effectiveSearchRetentionDays())
	l.SetOnRecord(func(it hub.Item) {
		if !xo.Default().Active() || it.ID == "" {
			return
		}
		xo.Default().ReportProgress(xo.ProgressPayload{
			Source:      string(it.Source),
			ID:          it.ID,
			Title:       it.Title,
			Author:      it.Author,
			Cover:       it.Cover,
			PositionSec: int(it.Progress / time.Second),
			DurationSec: int(it.Duration / time.Second),
			Episode:     it.Episode,
		})
	})
	l.SetOnBookmark(func(it hub.Item, add bool) {
		if !xo.Default().Active() || it.ID == "" {
			return
		}
		xo.Default().SyncBookmark(xo.ProgressPayload{
			Source:      string(it.Source),
			ID:          it.ID,
			Title:       it.Title,
			Author:      it.Author,
			Cover:       it.Cover,
			PositionSec: int(it.Progress / time.Second),
			DurationSec: int(it.Duration / time.Second),
			Episode:     it.Episode,
		}, add)
	})
	l.SetOnSearch(func(q string, _ hub.Source) {
		if !xo.Default().Active() || q == "" {
			return
		}
		xo.Default().SyncSearch(q)
	})
	a.hub = l
}

// incognitoPause is where 无痕模式 is on, as the settings have it.
func (a *app) incognitoPause() hub.Pause {
	return hub.Pause{All: a.incognito, Sources: a.incognitoSources}
}

// incognitoFor is whether 无痕模式 is on for src.
func (a *app) incognitoFor(src hub.Source) bool { return a.incognitoPause().For(src) }

// setIncognitoFor switches 无痕模式 for src alone (#1603). Back at the main
// switch's state, src follows that again.
func (a *app) setIncognitoFor(src hub.Source, on bool) {
	sources := maps.Clone(a.incognitoSources) // the log reads the old one
	if on == a.incognito {
		delete(sources, src)
	} else {
		if sources == nil {
			sources = map[hub.Source]bool{}
		}
		sources[src] = on
	}
	a.incognitoSources = sources
	a.applyIncognito()
}

// applyIncognito pauses or resumes the log as 无痕模式 was just switched,
// and has the open 观看记录 read it again (#1151).
func (a *app) applyIncognito() {
	was, now := a.hub.Pause(), a.incognitoPause()
	// What the open book was read to just now goes by the mode it was read in.
	if f := a.fq; f != nil {
		src := fqHubSource(f.reader.sourceID)
		if was.For(src) != now.For(src) && (was.For(src) || f.reader.dirtyProgress || f.progressSync.idleDirty) {
			a.incognito, a.incognitoSources = was.All, was.Sources
			a.fqReaderCheckpoint()
			a.incognito, a.incognitoSources = now.All, now.Sources
		}
	}
	a.hub.SetPause(now)
	if was.For(hub.Live) != now.For(hub.Live) {
		for _, w := range a.allWindows() {
			w.liveReconnectDouyin()
		}
	}
	a.hubRev++
	a.hubUI.items = a.hub.Visible(a.hubUI.items)
	a.hubUI.itemsRev++
	clear(a.split.picker.hist)
}

// recordItem puts one played video or series on the cross-mode timeline.
func (a *app) recordItem(it hub.Item) {
	if a.hub == nil || it.ID == "" || a.hub.Pause().For(it.Source) || (it.Source == hub.Live && a.liveAnonymous) {
		return
	}
	a.hub.Record(it)
	a.hubRev++
	a.hubLast = it
	a.companionHistoryChanged()
	a.syncChanged()
}

// companionHistoryChanged has the paired devices sync the timeline.
func (a *app) companionHistoryChanged() {
	a.companionClientHistoryChanged()
	if a.comp.srv != nil {
		a.comp.srv.HistoryChanged()
	}
}

// hgTakeSyncedHistory moves each drama on to where a paired device's record
// on the shared timeline has it, so a 历史 card plays from where it says
// (#1156), and takes out of 最近观看 what the device deleted (#1679).
func (a *app) hgTakeSyncedHistory() {
	if a.hg == nil || a.hg.hist == nil || a.hub == nil {
		return
	}
	if a.hg.hist.MergeSynced(a.hub.Recent(0), a.hub.Forgotten()) > 0 {
		a.hg.trackRev++
	}
}

// currentHubSource is the hub source the active mode stands for.
func (a *app) currentHubSource() hub.Source { return a.modeHubSource(a.mode) }

// modeHubSource is the hub source m stands for.
func modeHubSource(m appMode) hub.Source {
	if m.isPlugin() {
		return hub.Source(m.String())
	}
	switch m {
	case modeHongguo:
		return hub.Hongguo
	case modeTikTok:
		return hub.TikTok
	case modeBili:
		return hub.Bili
	case modeYouTube:
		return hub.YouTube
	case modeRenren:
		return hub.Renren
	case modeTVBox:
		return hub.TVBox
	case modeFanqie:
		return hub.Fanqie
	case modeLive:
		return hub.Live
	case modeXimalaya:
		return hub.Ximalaya
	}
	return hub.Douyin
}

func (a *app) modeHubSource(m appMode) hub.Source {
	if m.isPlugin() {
		return hub.Source(a.resolvePluginID(m))
	}
	return modeHubSource(m)
}

var builtinHubSources = []hub.Source{
	hub.Douyin,
	hub.Hongguo,
	hub.TikTok,
	hub.Bili,
	hub.YouTube,
	hub.Renren,
	hub.TVBox,
	hub.Fanqie,
	hub.Live,
	hub.Ximalaya,
}

func (a *app) allHubSources() []hub.Source {
	pms := a.pluginManifests()
	out := make([]hub.Source, 0, len(builtinHubSources)+len(pms))
	out = append(out, builtinHubSources...)
	for _, m := range pms {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		src := hub.Source(id)
		if !slices.Contains(out, src) {
			out = append(out, src)
		}
	}
	return out
}

func (a *app) hubSourceLabel(src hub.Source) string {
	if m, ok := a.lookupPluginManifest(string(src)); ok {
		return pluginDisplayLabel(m)
	}
	if label := src.Label(); label != string(src) {
		return label
	}
	return cmp.Or(marketPluginLabels()[string(src)], string(src))
}

// shortVideoSource is whose feed the shared short-video surface is showing.
func (a *app) shortVideoSource() hub.Source {
	if a.isTikTok() {
		return hub.TikTok
	}
	return hub.Douyin
}

// hgRecordWatch puts a drama episode on the cross-mode timeline, with when
// the drama was taken back here, which paired devices then keep to (#1705).
func (a *app) hgRecordWatch(series hg.Series, ep hg.Episode, pos, dur time.Duration) {
	if dur <= 0 {
		dur = ep.Duration
	}
	last, _ := a.hg.hist.Get(series.ID)
	a.recordItem(hub.Item{
		Source: hub.Hongguo, ID: series.ID, Episode: ep.Index,
		Title: series.Title, Cover: series.CoverURL,
		Duration: dur, Progress: pos, RewoundAt: last.RewoundAt,
	})
}

// hubEverywhereRow is the dropdown row that searches every source for the
// typed text at once. Each mode's dropdown puts it under its own suggestions:
// first in the list, it was the row a quick press hit, and that turned a
// search meant for this mode into a slower one over every source (#172).
func (a *app) hubEverywhereRow(c *ui.Context, q string) {
	if a.hub == nil || q == "" {
		return
	}
	row := ui.Row(c.Key("hub-everywhere")).Height(34).PaddingX(10).Gap(8).Radius(8).
		AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(tl("在所有来源中搜索"))
	if row.Hovered() {
		row.Background(pal.hover)
	}
	row.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
			a.openHubSearch(q)
			return true
		}
		return false
	})
	row.Children(func() {
		ui.Icon(c, iconGlobe).Size(13, 13).TextColor(pal.accent)
		ui.Text(c, tl("在所有来源中搜索「"+q+"」")).FontSize(13).TextColor(pal.accent).
			SingleLine().Grow(1).Shrink(1).MinWidth(0)
	})
}

const (
	hubRecentCollapsedLimit = 10
	hubRecentExpandedLimit  = 30
)

func hubRecentChipStyle(source hub.Source, src ui.Color, hovered bool) (bg, border ui.Color) {
	// Keep the brand dot, but separate sources with similar reds on the larger chip surface.
	switch source {
	case hub.Bili:
		src = ui.Hex("#00aeec")
	case hub.Douyin:
		src = ui.Hex("#b471ff")
	case hub.Hongguo:
		src = ui.Hex("#ed609e")
	case hub.Ximalaya:
		src = ui.Hex("#f59e0b")
	}
	base := onOff(pal.dark, ui.Hex("#242630"), ui.Hex("#f3f4f8"))
	tint := onOff(pal.dark, float32(0.21), 0.14)
	bdAlpha := onOff(pal.dark, float32(0.30), 0.28)
	if hovered {
		tint = onOff(pal.dark, float32(0.32), 0.24)
		bdAlpha = onOff(pal.dark, float32(0.58), 0.54)
	}
	return base.Mix(src, tint), src.Alpha(bdAlpha)
}

func (a *app) searchHistory(src hub.Source) hub.SearchHistory {
	return hub.SearchHistory{Log: a.hub, Source: src, Isolated: a.isolatedSearch}
}

func (a *app) toggleSearchIsolation(src hub.Source) {
	if a.isolatedSearch[src] {
		delete(a.isolatedSearch, src)
	} else {
		if a.isolatedSearch == nil {
			a.isolatedSearch = make(map[hub.Source]bool)
		}
		a.isolatedSearch[src] = true
	}
	a.hubUI.recentExpanded = false
	a.saveSettings()
}

// hubRecentRows shows recent searches as wrapping color-coded chips (#545).
func (a *app) hubRecentRows(c *ui.Context, history hub.SearchHistory, pick func(string)) {
	recent := history.Searches(hubRecentExpandedLimit)
	if len(recent) == 0 {
		a.hubUI.recentExpanded = false
		return
	}
	hasMore := len(recent) > hubRecentCollapsedLimit
	if !hasMore {
		a.hubUI.recentExpanded = false
	}
	shown := recent
	if hasMore && !a.hubUI.recentExpanded {
		shown = recent[:hubRecentCollapsedLimit]
	}

	ui.Row(c.Key("hub-recent-head")).Margin(2, 8, 2, 8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl("搜索历史")).FontSize(12).FontWeight(boldWeight(600)).TextColor(pal.faint).Grow(1)
		isolated := a.isolatedSearch[history.Source]
		hubPressText(c, "hub-recent-isolate", onOff(isolated, "本模式独立", "跨模式共享"), onOff(isolated, "关闭独立搜索历史", "开启独立搜索历史"), func() {
			a.toggleSearchIsolation(history.Source)
		})
		hubPressText(c, "hub-recent-clear", "清空", "清空搜索历史", func() {
			a.hubUI.recentExpanded = false
			history.ForgetSearch("")
		})
	})
	ui.Row(c.Key("hub-recent-chips")).Wrap().Gap(6).Padding(4, 8, 8, 8).AlignItems(ui.Center).Children(func() {
		for _, s := range shown {
			text := s.Text
			srcColor := a.hubSourceColor(s.Source)
			srcLabel := a.hubSourceLabel(s.Source)
			chip := ui.Row(c.Key("hub-recent:"+text)).Height(28).Padding(0, 5, 0, 9).Gap(5).Radius(8).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(tl(text)).Tooltip(tl(srcLabel))
			hovered := chip.Hovered()
			bg, bd := hubRecentChipStyle(s.Source, srcColor, hovered)
			chip.Background(bg).Border(1, bd)
			chip.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					pick(text)
					return true
				}
				return false
			})
			chip.Children(func() {
				ui.Box(c).Width(6).Height(6).Radius(3).Shrink(0).Background(srcColor)
				ui.Text(c, tl(text)).FontSize(12.5).TextColor(pal.text).SingleLine().MaxWidth(160)
				x := ui.Box(c.Key("hub-forget:" + text)).Width(16).Height(16).Radius(8).Center().Shrink(0).
					Cursor(ui.CursorPointer).Label(tl("删除 " + text)).KeepFocus()
				if x.Hovered() {
					x.Background(pal.tabHoverBg)
				}
				x.HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
						history.ForgetSearch(text)
						return true
					}
					return false
				})
				x.Children(func() {
					ui.Icon(c, iconClose).Size(9, 9).TextColor(onOff(hovered || x.Hovered(), pal.text, pal.faint))
				})
			})
		}
		if hasMore {
			toggleText := onOff(a.hubUI.recentExpanded, "收起", "展开更多")
			toggleLabel := onOff(a.hubUI.recentExpanded, "收起搜索历史", "展开更多搜索历史")
			toggle := ui.Row(c.Key("hub-recent-toggle")).Height(28).Padding(0, 9, 0, 9).Gap(3).Radius(8).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(tl(toggleLabel)).KeepFocus()
			thov := toggle.Hovered()
			toggle.Background(onOff(thov, pal.hover, ui.Transparent)).Border(1, pal.hairline)
			toggle.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					a.hubUI.recentExpanded = !a.hubUI.recentExpanded
					return true
				}
				return false
			})
			toggle.Children(func() {
				ui.Text(c, tl(toggleText)).FontSize(12).TextColor(onOff(thov, pal.text, pal.muted)).SingleLine()
				ui.Icon(c, iconChevronDown).Size(10, 10).TextColor(onOff(thov, pal.text, pal.faint)).
					Rotate(onOff(a.hubUI.recentExpanded, float32(180), 0))
			})
		}
	})
}

// hubPressText is a small text that acts on the press, as the dropdown's
// rows do, and leaves the search box the focus that keeps the dropdown open.
func hubPressText(c *ui.Context, key, text, label string, act func()) {
	t := ui.Box(c.Key(key)).PaddingX(4).Radius(4).Cursor(ui.CursorPointer).Label(tl(label)).KeepFocus()
	t.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
			act()
			return true
		}
		return false
	})
	color := pal.faint
	if t.Hovered() {
		color = pal.text
	}
	t.Children(func() { ui.Text(c, tl(text)).FontSize(12).TextColor(color).SingleLine() })
}

// hubPanelMode is which of the hub's lists the panel shows.
type hubPanelMode uint8

const (
	hubPanelHistory hubPanelMode = iota
	hubPanelSearch
	hubPanelBookmarks
)

// hubSearchPerSource is how many results each source contributes to the
// cross-source search panel.
const hubSearchPerSource = 6

// hubUIState is the 历史 and 全部来源搜索 panel that lies over any mode.
type hubUIState struct {
	open       bool
	mode       hubPanelMode
	filter           hub.Source // "" lists every source
	unfinished       bool       // true shows only items with resumable progress
	statusFilter     string     // "", "unfinished", "finished"
	bentoChartMode   int        // 0 = 7-day trend, 1 = 24h hourly rhythm
	bentoCollapsed   bool       // collapse Bento dashboard for full-height list scrolling
	longOnly         bool       // true shows only long videos (>= 3 minutes)
	timeRange        string     // "", "today", "week", "older"
	sortUnfinished   bool       // true floats unfinished items to the top
	historyQuery     string     // instant in-history filter query
	historySearchBox ui.Handle
	lastForgot       *hub.Item
	lastForgotAt     time.Time

	bookmarkFilter hub.Source // "" lists every source in 本地收藏
	bookmarkQuery  string
	bookmarkList   ui.ListState
	bookmarkKind   bookmarkKind
	bookmarkFolder string // the 收藏夹 shown, "" for every bookmark
	folderEdit     bookmarkFolderEdit
	folderName     string
	folderErr      string
	items          []hub.Item // the merged timeline
	itemsRev     uint64
	counts       hubFilterCounts
	timeline     hubTimelineCache
	list         ui.ListState
	loading      bool
	gen          int
	loaded       time.Time
	loadedRev    int // a.hubRev as of that load
	// clearAsk shows the 清空 confirmation, for the chip clearFor.
	clearAsk bool
	clearFor hub.Source

	recentExpanded bool
	isolationOpen  bool
	incognitoOpen  bool // 按平台单独设置 under 无痕模式 (#1603)

	query            string
	searchDraft       string
	searchInputBox    ui.Handle
	searchFilter      hub.Source
	searchHideWatched bool
	focusSearchInput  bool
	sections         []hub.Section       // one per source searched, in hub.Sources order
	pending          map[hub.Source]bool // sources whose answer has not come yet
	searchGen        int
}

// hubCheckpointActive flushes the active mode's current playback progress into
// the cross-mode timeline without interrupting playback. Paused players were
// already checkpointed on pause, so skipping them avoids resurrecting an item
// the user just deleted from history while paused.
func (a *app) hubCheckpointActive() {
	switch a.mode {
	case modeDouyin, modeTikTok:
		if !a.paused {
			a.checkpointActiveDouyin(true)
		}
	case modeHongguo:
		if a.hg != nil && a.hg.player != nil && !a.hg.player.paused {
			a.hgCheckpoint(true)
		}
	case modeBili:
		if a.bili != nil && a.bili.player != nil {
			bp := a.bili.player
			if bp.pl.vp != nil && !bp.finished && !bp.paused {
				a.biliReportProgress(bp, bp.currentPos(), true)
			}
		}
	case modeYouTube:
		if a.yt != nil && a.yt.player != nil && !a.yt.player.paused {
			a.ytCheckpoint()
		}
	case modeRenren:
		if a.rr != nil && a.rr.player != nil && !a.rr.player.paused {
			a.rrCheckpoint(true)
		}
	case modeTVBox:
		if a.tv != nil && a.tv.player != nil && !a.tv.player.paused {
			a.tvCheckpoint(true)
		}
	case modeFanqie:
		if top := a.fq.top(); top != nil && top.kind == fqPageReader {
			a.fqReaderCheckpoint()
		}
	case modeXimalaya:
		if a.xm != nil && a.xmActivelyPlaying() {
			a.xmCheckpoint(true)
		}
	default:
		if a.mode.isPlugin() {
			if p := a.activePlugin(); p != nil && p.player != nil && !p.player.paused {
				a.pluginCheckpointFor(p, true)
			}
		}
	}
}

// openHubHistory shows the merged timeline, reloading it when stale.
func (a *app) openHubHistory() {
	a.hubCheckpointActive()
	a.hubUI.open, a.hubUI.mode, a.hubUI.clearAsk = true, hubPanelHistory, false
	a.hubUI.historyQuery = ""
	a.hubUI.lastForgot = nil
	if a.hubUI.loading || (time.Since(a.hubUI.loaded) < time.Minute && a.hubUI.loadedRev == a.hubRev) {
		return
	}
	a.refreshHubHistory()
}

// forgetHubItem removes one watch history item locally and records a tombstone
// so older copies from site histories stay hidden, keeping a brief undo handle.
func (a *app) forgetHubItem(it hub.Item) {
	if a.hub == nil || !a.hub.Forget(it.Source, it.ID) {
		return
	}
	copyItem := it
	a.hubUI.lastForgot = &copyItem
	a.hubUI.lastForgotAt = time.Now()
	a.companionHistoryChanged()
	a.hubRev++
	a.hubUI.items = a.hub.Visible(a.hubUI.items)
	a.hubUI.itemsRev++
	if a.hubUI.loading { // a load under way read the history before the delete
		a.refreshHubHistory()
	}
}

// undoForgetHubItem restores the most recently deleted history entry cleanly.
func (a *app) undoForgetHubItem() {
	if a.hub == nil || a.hubUI.lastForgot == nil {
		return
	}
	it := *a.hubUI.lastForgot
	a.hubUI.lastForgot = nil
	if !a.hub.Restore(it) {
		return
	}
	a.hubRev++
	a.hubUI.items = hub.Merge(a.hub.Recent(0), a.hubUI.items)
	a.hubUI.items = a.hub.Visible(a.hubUI.items)
	a.hubUI.itemsRev++
}

// forgetFinishedHubItems clears completed watch entries in the current filter scope.
func (a *app) forgetFinishedHubItems() {
	if a.hub == nil {
		return
	}
	removed := 0
	for _, it := range a.hubUI.items {
		if a.hubUI.filter != "" && it.Source != a.hubUI.filter {
			continue
		}
		if it.Source != hub.Fanqie && it.Finished() && a.hub.Forget(it.Source, it.ID) {
			removed++
		}
	}
	if removed == 0 {
		return
	}
	a.hubUI.lastForgot = nil
	a.hubRev++
	a.hubUI.items = a.hub.Visible(a.hubUI.items)
	a.hubUI.itemsRev++
	a.toast = fmt.Sprintf("已清理 %d 条已看完的记录", removed)
}

// Discard both cached rows and late results from the previous account.
func (a *app) hubHongguoAccountChanged() {
	a.hubRev++
	u := &a.hubUI
	u.gen++
	u.loading = false
	u.items = slices.DeleteFunc(u.items, func(it hub.Item) bool { return it.Source == hub.Hongguo })
	u.itemsRev++
	delete(a.split.picker.hist, hub.Hongguo)
	if u.open && u.mode == hubPanelHistory {
		a.refreshHubHistory()
	}
}

// refreshHubHistory merges the local log with every server history ready.
func (a *app) refreshHubHistory() {
	if a.hub == nil {
		return
	}
	a.hubEnsureWatched()
	a.hgRestoreAuth()
	a.hgRefreshHistory()
	providers := a.hubProviders()
	a.hubUI.gen++
	gen, rev := a.hubUI.gen, a.hubRev
	a.hubUI.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		items := a.hubHistoryNow(ctx, providers)
		a.post(func() {
			if gen != a.hubUI.gen {
				return
			}
			a.hubUI.items, a.hubUI.loading = items, false
			a.hubUI.itemsRev++
			a.hubUI.loaded, a.hubUI.loadedRev = time.Now(), rev
		})
	}()
}

// hubEnsureWatched sets up every mode the timeline has entries from, so its
// own history joins in and its covers load. A phone-only 红果 account can
// have a saved session or cache without a single local watch.
func (a *app) hubEnsureWatched() {
	seen := map[hub.Source]bool{}
	for _, it := range a.hub.Recent(0) {
		seen[it.Source] = true
	}
	if dir := a.hgDir(); dir != "" {
		for _, name := range []string{"hongguo-history.json", "hongguo-session.json", hgCloudHistoryCacheFile} {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				seen[hub.Hongguo] = true
				break
			}
		}
		if hp := a.xmHistoryPath(); hp != "" {
			if _, err := os.Stat(hp); err == nil {
				seen[hub.Ximalaya] = true
			}
		}
		for _, m := range a.pluginManifests() {
			if hp := a.pluginHistoryPath(m.ID); hp != "" {
				if _, err := os.Stat(hp); err == nil {
					seen[hub.Source(m.ID)] = true
				}
			}
		}
	}
	for _, src := range a.allHubSources() {
		if seen[src] && src != hub.TikTok { // TikTok has no history of its own and shares the app's images
			a.hubEnsure(src)
		}
	}
}

// openHubSearchPalette opens the cross-platform search palette (Ctrl+K / Cmd+K)
// with the search input focused so the user can search any platform immediately.
func (a *app) openHubSearchPalette() {
	a.hubUI.open = true
	a.hubUI.mode = hubPanelSearch
	a.hubUI.clearAsk = false
	a.hubUI.focusSearchInput = true
	if a.hubUI.searchDraft == "" && a.hubUI.query != "" {
		a.hubUI.searchDraft = a.hubUI.query
	}
}

// openHubSearch searches every source at once for q, in the panel.
func (a *app) openHubSearch(q string) {
	q = strings.TrimSpace(q)
	if q == "" {
		a.openHubSearchPalette()
		return
	}
	a.hubUI.open, a.hubUI.mode, a.hubUI.query, a.hubUI.searchDraft = true, hubPanelSearch, q, q
	a.hubUI.searchFilter = ""
	if a.hub != nil {
		a.hub.RecordSearch(q, a.currentHubSource())
	}
	for _, src := range a.allHubSources() {
		a.hubEnsure(src)
	}
	a.hubUI.searchGen++
	a.hubUI.sections, a.hubUI.pending = nil, map[hub.Source]bool{}
	a.runHubSearch(a.hubProviders())
}

// runHubSearch asks ps for the panel's query; each section shows as its
// source answers. A retry runs again the one source that failed.
func (a *app) runHubSearch(ps []hub.Provider) {
	gen, rawQ := a.hubUI.searchGen, a.hubUI.query
	pq := parseSmartQuery(rawQ)
	if pq.SourceFilter != "" {
		filtered := make([]hub.Provider, 0, 1)
		for _, p := range ps {
			if p.Source() == pq.SourceFilter {
				filtered = append(filtered, p)
			}
		}
		if len(filtered) > 0 {
			ps = filtered
		}
	}
	for _, p := range ps {
		src := p.Source()
		a.hubUI.pending[src] = true
		a.hubSetSection(hub.Section{Source: src})
	}
	hlog := a.hub
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		hub.SearchAll(ctx, ps, pq.PlainQuery, hubSearchPerSource, func(sec hub.Section) {
			if sec.Err == "" && len(sec.Items) > 0 {
				sec.Items = filterAndRankSearchItems(sec.Items, pq, hlog)
			}
			a.post(func() {
				if gen != a.hubUI.searchGen {
					return
				}
				delete(a.hubUI.pending, sec.Source)
				a.hubSetSection(sec)
			})
		})
	}()
}

// hubSetSection puts sec in its source's place among the sections.
func (a *app) hubSetSection(sec hub.Section) {
	for i := range a.hubUI.sections {
		if a.hubUI.sections[i].Source == sec.Source {
			a.hubUI.sections[i] = sec
			return
		}
	}
	a.hubUI.sections = append(a.hubUI.sections, sec)
	order := map[hub.Source]int{}
	for i, src := range a.allHubSources() {
		order[src] = i
	}
	secs := a.hubUI.sections
	for i := len(secs) - 1; i > 0 && order[secs[i].Source] < order[secs[i-1].Source]; i-- {
		secs[i], secs[i-1] = secs[i-1], secs[i]
	}
}

// retryHubSearch searches src again for the panel's query.
func (a *app) retryHubSearch(src hub.Source) {
	for _, p := range a.hubProviders() {
		if p.Source() == src {
			a.runHubSearch([]hub.Provider{p})
			return
		}
	}
}

// hubImages is the cache that loads a source's covers: each site wants its own
// referer and client, so the hub borrows the mode's.
func (a *app) hubImages(src hub.Source) *images {
	switch src {
	case hub.Hongguo:
		if a.hg != nil {
			return a.hg.img
		}
	case hub.Bili:
		if a.bili != nil {
			return a.bili.img
		}
	case hub.YouTube:
		if a.yt != nil {
			return a.yt.img
		}
	case hub.Renren:
		if a.rr != nil {
			return a.rr.img
		}
	case hub.TVBox:
		if a.tv != nil {
			return a.tv.img
		}
	case hub.Fanqie:
		if a.fq != nil {
			return a.fq.img
		}
	case hub.Live:
		if a.ml != nil {
			return a.ml.img
		}
	case hub.Ximalaya:
		if a.xm != nil {
			return a.xm.img
		}
	default:
		if a.plugins != nil {
			if pa := a.plugins[string(src)]; pa != nil && pa.img != nil {
				return pa.img
			}
		}
	}
	return a.img
}

// Sweep shared mode caches once, after the overlay and the underlying mode.
func (a *app) sweepModeImages(hubWasOpen bool) {
	active := a.currentHubSource()
	if !hubWasOpen && !a.hubUI.open {
		if im := a.hubImages(active); im != a.img {
			im.sweep()
		}
		return
	}
	seen := map[*images]bool{a.img: true}
	for _, src := range a.allHubSources() {
		if im := a.hubImages(src); im != nil && !seen[im] {
			im.sweep()
			seen[im] = true
		}
	}
}

func (a *app) hubCover(src hub.Source, url string, edge int) *ui.Bitmap {
	if url == "" {
		return nil
	}
	if im := a.hubImages(src); im != nil {
		return im.getSized(url, edge)
	}
	return nil
}

// hubOpenItem closes the panel and resumes it in its own mode, at the position
// it stopped. A Douyin or TikTok video is read again by id first: the timeline
// keeps no play address, and one would have expired.
func (a *app) hubOpenItem(it hub.Item) {
	if it.ID == "" && !(it.Source == hub.Douyin && it.Live) {
		return
	}
	if a.hubSourceMissing(it) {
		return
	}
	a.hubUI.open = false
	switch it.Source {
	case hub.TikTok:
		a.switchMainMode(modeTikTok)
		if tt := a.ensureTikTokClient(); tt != nil {
			a.hubOpenShort(it, tt.Video)
		}
	case hub.Hongguo:
		a.switchMainMode(modeHongguo)
	case hub.Bili:
		a.switchMainMode(modeBili)
	case hub.YouTube:
		a.switchMainMode(modeYouTube)
	case hub.Renren:
		a.switchMainMode(modeRenren)
	case hub.TVBox:
		a.switchMainMode(modeTVBox)
	case hub.Fanqie:
		a.switchMainMode(modeFanqie)
	case hub.Live:
		a.switchMainMode(modeLive)
	case hub.Ximalaya:
		a.switchMainMode(modeXimalaya)
	default:
		if m, ok := a.lookupPluginManifest(string(it.Source)); ok {
			a.switchMainMode(pluginMode(m.ID))
			break
		}
		a.switchMainMode(modeDouyin)
		if it.Live {
			a.hubOpenDouyinLive(it)
			return
		}
		if a.c == nil {
			return
		}
		a.hubOpenShort(it, a.c.Video)
	}
	a.hubResume(it)
}

func (a *app) hubOpenDouyinLive(it hub.Item) {
	rid := strings.TrimPrefix(strings.TrimSpace(it.ID), "live:")
	if !liveRoomCode.MatchString(rid) {
		a.toast = "缺少有效的直播间编号"
		return
	}
	fetch := a.fetchLiveRoom
	if fetch == nil && a.c != nil {
		fetch = a.c.LiveRoom
	}
	if fetch == nil {
		a.toast = "抖音尚未连接，请稍后重试"
		return
	}
	from := a.cur()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		v, err := fetch(ctx, rid)
		a.post(func() {
			if a.mode != modeDouyin || a.cur() != from || a.hubUI.open {
				return
			}
			switch {
			case errors.Is(err, dy.ErrLiveEnded) || v.Live != nil && v.Live.Ended:
				a.toast = "主播已下播"
			case err != nil || len(liveCandidates(v, a.liveQuality, media.PreferH264)) == 0:
				a.toast = "无法解析直播间，请稍后重试"
			default:
				s := &slot{v: normalizeLiveCardVideo(v), liveFreshAt: time.Now()}
				a.open(&page{title: it.Title, done: true, list: []*slot{s}})
			}
		})
	}()
}

func (a *app) hubOpenShort(it hub.Item, fetch func(string) (dy.Video, error)) {
	if a.hubUI.mode == hubPanelHistory {
		p := &page{title: "观看历史", watchHistory: it.Source == hub.Douyin, idx: -1, done: true}
		for _, row := range a.hubUI.items {
			if row.Source != it.Source || row.Live || row.ID == "" || a.hubUI.unfinished && !row.Unfinished() {
				continue
			}
			if row.ID == it.ID {
				p.idx = len(p.list)
			}
			v := dy.Video{ID: row.ID, Desc: row.Title, Author: row.Author, Cover: row.Cover, Duration: row.Duration}
			p.list = append(p.list, &slot{v: v, resolve: fetch, resume: row.ResumeAt()})
		}
		if p.idx >= 0 {
			a.open(p)
			return
		}
	}
	a.openVideoByID(it.ID, fetch)
}

// hubResume opens a long-video entry in its own mode's player, at the position
// it stopped, wherever that mode shows: the main pane, or the side of 分屏.
// It switches no mode; other sources it leaves alone.
func (a *app) hubResume(it hub.Item) {
	switch it.Source {
	case hub.Hongguo:
		a.hgOpenPlayer(hg.Series{ID: it.ID, Title: it.Title, CoverURL: it.Cover}, nil, 0)
	case hub.Bili:
		if season := biliSeasonOf(it.ID); season > 0 {
			a.biliOpenPGCAt(season, it.Ref, it.Title, it.Cover, it.Progress)
			return
		}
		a.biliOpenVideoAt(bili.Video{BVID: it.ID, CID: it.Ref, Title: it.Title, Cover: it.Cover, Duration: it.Duration}, it.Progress)
	case hub.YouTube:
		a.ytOpenVideoAt(yt.Video{ID: it.ID, Title: it.Title, Author: it.Author, Cover: it.Cover}, it.Progress)
	case hub.Renren:
		epSID := ""
		if it.Ref > 0 {
			epSID = strconv.FormatInt(it.Ref, 10)
		}
		a.rrOpenDramaAt(rr.Drama{ID: it.ID, Title: it.Title, CoverURL: it.Cover}, epSID, it.Episode, it.Progress)
	case hub.TVBox:
		a.tvHubOpen(it)
	case hub.Fanqie:
		a.fqHubOpen(it)
	case hub.Live:
		a.liveHubOpen(it)
	case hub.Ximalaya:
		a.xmHubOpen(it)
	default:
		if m, ok := a.lookupPluginManifest(string(it.Source)); ok {
			a.pluginHubOpen(m.ID, it)
		}
	}
}

func (a *app) liveHubOpen(it hub.Item) {
	room, ok := liveDecodeHubID(it.ID)
	if !ok {
		return
	}
	l := a.ensureLive()
	slotIdx := l.targetPlaySlot()
	if a.split.on && a.split.side == modeLive {
		slotIdx = l.focusedPlaySlot()
	}
	room.Title, room.Name, room.Cover = it.Title, it.Author, it.Cover
	a.liveOpenVideoInSlot(slotIdx, room)
}

func (a *app) liveHubSearchNative(q string) {
	l := a.ensureLive()
	q = strings.TrimSpace(q)
	if q == "" {
		return
	}
	if parsed := livepkg.ParseInput(q, ""); parsed.OK || parsed.NeedsShortResolve {
		l.rawInput = q
		a.liveSubmitInput()
		return
	}
	l.searchQuery = q
}

// hubOpenNative runs q's search in src's own mode and page, which knows its
// tabs, filters and pagination better than the panel's first six.
func (a *app) hubOpenNative(src hub.Source, q string) {
	a.hubUI.open = false
	switch src {
	case hub.TikTok:
		a.switchMainMode(modeTikTok)
		a.query = q
		a.search(q)
	case hub.Hongguo:
		a.switchMainMode(modeHongguo)
		a.hgSearch(q)
	case hub.Bili:
		a.switchMainMode(modeBili)
		a.biliSearch(q)
	case hub.YouTube:
		a.switchMainMode(modeYouTube)
		a.ytSearch(q)
	case hub.Renren:
		a.switchMainMode(modeRenren)
		a.rrSearch(q)
	case hub.TVBox:
		a.switchMainMode(modeTVBox)
		a.tvSearch(q)
	case hub.Fanqie:
		a.switchMainMode(modeFanqie)
		a.fqSearch(q)
	case hub.Live:
		a.switchMainMode(modeLive)
		a.liveHubSearchNative(q)
	case hub.Ximalaya:
		a.switchMainMode(modeXimalaya)
		a.xmSearch(q)
	default:
		if m, ok := a.lookupPluginManifest(string(src)); ok {
			a.switchMainMode(pluginMode(m.ID))
			a.pluginSearch(m.ID, q)
			return
		}
		a.switchMainMode(modeDouyin)
		a.query = q
		a.search(q)
	}
}

// hubOverlay draws the 历史 / 全部来源搜索 panel over whatever the mode shows.
func (a *app) hubOverlay(c *ui.Context) {
	if !a.hubUI.open {
		return
	}
	w, _ := c.Size()
	marginX := float32(64)
	if w < 640 {
		marginX = 24
	}
	panelW, panelH, topPad := dialogSafeSize(c, hubPanelMaxW, 760, marginX, 48)
	cols := 1
	if panelW >= hubTwoColMinW {
		cols = 2
	}
	title := "观看历史"
	switch a.hubUI.mode {
	case hubPanelSearch:
		if a.hubUI.query != "" {
			title = "在全部来源中搜索「" + a.hubUI.query + "」"
		} else {
			title = "全站聚合搜索"
		}
	case hubPanelBookmarks:
		title = "本地收藏"
	}
	ui.DialogBase(c.Key("hub"), &a.hubUI.open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.56))
		if topPad > 0 {
			back.Padding(topPad, 0, 16, 0)
		}
		applyLiquidGlassPanel(panel.Width(panelW).Height(panelH).Radius(22).Clip()).Transition(modalTransition).Label(tl(title))
		dlgTheme := *c.Theme()
		dlgTheme.Background = pal.popover
		ui.Themed(c, &dlgTheme).Fill().Background(ui.Transparent).Children(func() {
			ui.Row(c.Key("hub-head")).Height(64).Padding(0, 18, 0, 22).Gap(10).AlignItems(ui.Center).Children(func() {
				head := iconHistory
				switch a.hubUI.mode {
				case hubPanelSearch:
					head = iconGlobe
				case hubPanelBookmarks:
					head = iconStar
				}
				ui.Box(c).Size(34, 34).Radius(10).Background(pal.accent.Alpha(0.14)).
					Border(1, pal.accent.Alpha(0.24)).Center().Shrink(0).Children(func() {
					ui.Icon(c, head).Size(16, 16).TextColor(onOff(a.hubUI.mode == hubPanelBookmarks, starColor, pal.accent))
				})
				ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tl(title)).FontSize(16).FontWeight(boldWeight(700)).TextColor(pal.strong).SingleLine().Shrink(1).MinWidth(0)
						if a.hubUI.mode != hubPanelSearch {
							a.hubModeSwitcher(c)
						}
						if a.hubUI.mode == hubPanelHistory && len(a.hubUI.items) > 0 {
							totalN := len(a.hubUI.items)
							unfinN := a.hubUI.counts.unfinished[""]
							badgeText := fmt.Sprintf("共 %d 条", totalN)
							if unfinN > 0 {
								badgeText = fmt.Sprintf("共 %d 条 · %d 未看完", totalN, unfinN)
							}
							ui.Row(c).Height(20).PaddingX(8).Radius(10).AlignItems(ui.Center).
								Background(pal.pillBg).Border(1, pal.hairline).Shrink(0).Children(func() {
								ui.Text(c, tl(badgeText)).FontSize(11).FontWeight(boldWeight(600)).TextColor(pal.muted).SingleLine()
							})
						}
					})
					if a.hubUI.mode == hubPanelHistory && a.hubUI.loading {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							drawAgentOrb(c, "hub-sync-orb", 12, pal.accent, true, true)
							ui.Text(c, tl("正在同步各站观看记录…")).FontSize(11.5).TextColor(pal.faint).SingleLine()
						})
					}
				})
				if a.hubUI.mode == hubPanelHistory {
					if panelW >= 720 && !a.hubUI.clearAsk {
						qFocused := c.Focused(a.hubUI.historySearchBox)
						ui.Row(c.Key("hub-history-search-wrap")).Width(min(float32(220), max(float32(150), panelW*0.22))).
							Height(32).PaddingX(10).Gap(6).Radius(16).AlignItems(ui.Center).
							Background(onOff(qFocused, pal.searchFocus, pal.searchTint)).
							Border(1, onOff(qFocused, pal.accent.Alpha(0.55), pal.searchBorder)).Children(func() {
							ui.Icon(c, iconSearch).Size(12.5, 12.5).TextColor(onOff(qFocused, pal.accent, pal.muted))
							ui.TextInputBase(c.Key("hub-history-search"), &a.hubUI.historyQuery).Bind(&a.hubUI.historySearchBox).
								Grow(1).MinWidth(0).Placeholder(tl("筛选标题或作者…")).FontSize(12).Label(tl("筛选观看历史"))
							if a.hubUI.historyQuery != "" {
								if iconButton(c.Key("hub-history-search-clear"), iconClose, 10, pal.muted, "清空筛选").Clicked() {
									a.hubUI.historyQuery = ""
								}
							}
						})
					}
					a.hubClearControl(c)
					if refreshIconButton(c.Key("hub-reload"), 15, pal.muted, "刷新历史").Clicked() {
						a.refreshHubHistory()
					}
				}
				if iconButton(c.Key("hub-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
					a.hubUI.open = false
				}
			})
			ui.Box(c).Height(1).Background(pal.hairline)
			switch a.hubUI.mode {
			case hubPanelHistory:
				a.hubFilters(c)
				a.hubSubToolbar(c, panelW)
				a.hubUndoBanner(c)
				a.hubHistoryBody(c, panelW, cols)
				return
			case hubPanelBookmarks:
				a.hubBookmarksPanel(c, panelW, cols)
				return
			}
			a.hubSearchBody(c, panelW, cols)
		})
	})
}

// hubClearControl is 清空 in the panel's head, which asks once: it clears
// the chip's source, or every source under 全部.
func (a *app) hubClearControl(c *ui.Context) {
	u := &a.hubUI
	if !u.clearAsk || u.clearFor != u.filter {
		if len(u.items) > 0 {
			btn := ui.ButtonBase(c.Key("hub-clear")).Height(28).PaddingX(10).Radius(14).Center().
				FocusRing(false).Border(1, pal.hairline).Label(tl("清空观看历史"))
			btn.Background(onOff(btn.Hovered(), pal.accent.Alpha(0.14), pal.pillBg)).Children(func() {
				ui.Text(c, tl("清空")).FontSize(12).FontWeight(500).
					TextColor(onOff(btn.Hovered(), pal.accent, pal.muted)).SingleLine()
			})
			if btn.Clicked() {
				u.clearAsk, u.clearFor = true, u.filter
			}
		}
		return
	}
	scope := "全部"
	if u.filter != "" {
		scope = a.hubSourceLabel(u.filter)
	}
	ui.Text(c, tl("清空"+scope+"观看记录？各网站账号里的历史不受影响")).FontSize(12).TextColor(pal.faint).SingleLine()
	hubPressText(c, "hub-clear-no", "取消", "取消", func() { u.clearAsk = false })
	b := ui.ButtonBase(c.Key("hub-clear-yes")).Height(28).PaddingX(11).Radius(14).Center().FocusRing(false).Label(tl("确认清空"))
	b.Background(onOff(b.Hovered(), pal.accent.Alpha(0.24), pal.accent.Alpha(0.14))).Border(1, pal.accent).Children(func() {
		ui.Text(c, tl("确认清空")).FontSize(12).FontWeight(boldWeight(600)).TextColor(pal.accent).SingleLine()
	})
	if b.Clicked() {
		u.clearAsk = false
		a.clearHubHistory(u.filter)
	}
}

// clearHubHistory empties src's watch history, every source's when "".
func (a *app) clearHubHistory(src hub.Source) {
	u := &a.hubUI
	u.lastForgot = nil
	a.hub.Clear(src)
	u.items = a.hub.Visible(u.items)
	u.itemsRev++
	if u.loading { // a load under way read the history before the clear
		a.refreshHubHistory()
	}
}

// hubSubToolbar renders compact time-range pills, sort toggle, optional narrow
// search field, and one-click "清理已看完" action under the source chips.
func (a *app) hubSubToolbar(c *ui.Context, panelW float32) {
	u := &a.hubUI
	if len(u.items) == 0 && u.historyQuery == "" {
		return
	}
	finishedCount := 0
	for _, it := range u.items {
		if u.filter != "" && it.Source != u.filter {
			continue
		}
		if it.Source != hub.Fanqie && it.Finished() {
			finishedCount++
		}
	}
	ui.Row(c.Key("hub-subbar")).Padding(7, 18, 7, 20).Gap(8).Wrap().AlignItems(ui.Center).
		Background(onOff(pal.dark, ui.RGBA(0, 0, 0, 0.08), ui.RGBA(15, 23, 42, 0.015))).Children(func() {
		ranges := []struct{ id, label string }{
			{"", "全部时间"},
			{"today", "今天"},
			{"week", "近7天"},
			{"older", "更早"},
		}
		ui.Row(c.Key("hub-time-seg")).Padding(2).Gap(2).Radius(9).AlignItems(ui.Center).
			Background(onOff(pal.dark, ui.RGBA(0, 0, 0, 0.24), ui.RGBA(15, 23, 42, 0.05))).
			Border(1, pal.hairline).Children(func() {
			for _, rg := range ranges {
				on := u.timeRange == rg.id
				b := ui.ButtonBase(c.Key("hub-time:"+rg.id)).Height(24).PaddingX(9).Radius(7).Center().
					FocusRing(false).Label(tl("时间范围：" + rg.label))
				if on {
					b.Background(pal.tabActiveBg).Border(1, pal.tabActiveBd)
				} else if b.Hovered() {
					b.Background(pal.hover)
				}
				b.Children(func() {
					ui.Text(c, tl(rg.label)).FontSize(11.5).FontWeight(onOff(on, 600, 500)).
						TextColor(onOff(on, pal.strong, pal.muted)).SingleLine()
				})
				if b.Clicked() {
					u.timeRange = rg.id
				}
			}
		})

		statuses := []struct{ id, label string }{
			{"", "全部"},
			{"unfinished", "未看完"},
			{"finished", "已看完"},
		}
		ui.Row(c.Key("hub-status-seg")).Padding(2).Gap(2).Radius(9).AlignItems(ui.Center).
			Background(onOff(pal.dark, ui.RGBA(0, 0, 0, 0.24), ui.RGBA(15, 23, 42, 0.05))).
			Border(1, pal.hairline).Children(func() {
			for _, st := range statuses {
				on := u.statusFilter == st.id
				b := ui.ButtonBase(c.Key("hub-status:"+st.id)).Height(24).PaddingX(8).Radius(7).Center().
					FocusRing(false).Label(tl("观看状态：" + st.label))
				if on {
					b.Background(pal.tabActiveBg).Border(1, pal.tabActiveBd)
				} else if b.Hovered() {
					b.Background(pal.hover)
				}
				b.Children(func() {
					ui.Text(c, tl(st.label)).FontSize(11.5).FontWeight(onOff(on, 600, 500)).
						TextColor(onOff(on, pal.strong, pal.muted)).SingleLine()
				})
				if b.Clicked() {
					u.statusFilter = st.id
					if st.id == "finished" {
						u.unfinished = false
					}
				}
			}
		})

		sortBtn := ui.ButtonBase(c.Key("hub-sort-toggle")).Height(26).PaddingX(10).Radius(13).Row().Gap(4).Center().
			FocusRing(false).Label(tl("切换排序方式"))
		if u.sortUnfinished {
			sortBtn.Background(pal.accent.Alpha(onOff(pal.dark, float32(0.16), 0.10))).Border(1, pal.accent.Alpha(0.42))
		} else {
			sortBtn.Background(onOff(sortBtn.Hovered(), pal.tabHoverBg, pal.pillBg)).Border(1, pal.hairline)
		}
		sortBtn.Children(func() {
			ui.Text(c, tl(onOff(u.sortUnfinished, "排序：未看完优先", "排序：最近观看"))).
				FontSize(11.5).FontWeight(onOff(u.sortUnfinished, 600, 500)).
				TextColor(onOff(u.sortUnfinished, pal.accent, pal.muted)).SingleLine()
		})
		if sortBtn.Clicked() {
			u.sortUnfinished = !u.sortUnfinished
		}

		longBtn := ui.ButtonBase(c.Key("hub-long-toggle")).Height(26).PaddingX(10).Radius(13).Row().Gap(4).Center().
			FocusRing(false).Label(tl("仅看长视频（≥3分钟）"))
		if u.longOnly {
			longBtn.Background(pal.accent.Alpha(onOff(pal.dark, float32(0.16), 0.10))).Border(1, pal.accent.Alpha(0.42))
		} else {
			longBtn.Background(onOff(longBtn.Hovered(), pal.tabHoverBg, pal.pillBg)).Border(1, pal.hairline)
		}
		longBtn.Children(func() {
			ui.Text(c, tl("长视频 ≥3m")).FontSize(11.5).FontWeight(onOff(u.longOnly, 600, 500)).
				TextColor(onOff(u.longOnly, pal.accent, pal.muted)).SingleLine()
		})
		if longBtn.Clicked() {
			u.longOnly = !u.longOnly
		}

		if panelW < 720 {
			qFocused := c.Focused(u.historySearchBox)
			ui.Row(c.Key("hub-history-search-narrow")).Width(170).Height(26).PaddingX(8).Gap(5).Radius(13).AlignItems(ui.Center).
				Background(onOff(qFocused, pal.searchFocus, pal.searchTint)).
				Border(1, onOff(qFocused, pal.accent.Alpha(0.55), pal.searchBorder)).Children(func() {
				ui.Icon(c, iconSearch).Size(11.5, 11.5).TextColor(onOff(qFocused, pal.accent, pal.muted))
				ui.TextInputBase(c.Key("hub-history-search-sm"), &u.historyQuery).Bind(&u.historySearchBox).
					Grow(1).MinWidth(0).Placeholder(tl("筛选标题或作者…")).FontSize(11.5).Label(tl("筛选观看历史"))
			})
		}

		ui.Box(c).Grow(1)
		if len(u.items) > 0 {
			rndBtn := attachTactileSpring(ui.ButtonBase(c.Key("hub-random-rewatch")).Height(26).PaddingX(10).Radius(13).Row().Gap(4).Center().
				FocusRing(false).Label(tl("随机重温一条观看记录")).Tooltip(tl("从当前观看历史中随机挑一条重温")), 1.03, 0.96, 1)
			rndBtn.Background(onOff(rndBtn.Hovered(), pal.accent.Alpha(0.16), pal.pillBg)).
				Border(1, onOff(rndBtn.Hovered(), pal.accent.Alpha(0.45), pal.hairline)).Children(func() {
				ui.Icon(c, iconShuffle).Size(10.5, 10.5).TextColor(onOff(rndBtn.Hovered(), pal.accent, pal.muted))
				ui.Text(c, tl("随机重温")).FontSize(11.5).FontWeight(500).
					TextColor(onOff(rndBtn.Hovered(), pal.accent, pal.muted)).SingleLine()
			})
			if rndBtn.Clicked() {
				var pool []hub.Item
				for _, it := range u.items {
					if u.filter != "" && it.Source != u.filter {
						continue
					}
					if u.unfinished && !it.Unfinished() {
						continue
					}
					if !hubStatusMatch(it, u.statusFilter) {
						continue
					}
					if u.longOnly && it.Duration < 3*time.Minute {
						continue
					}
					if it.ID != "" {
						pool = append(pool, it)
					}
				}
				if len(pool) > 0 {
					a.hubOpenItem(pool[rand.IntN(len(pool))])
				}
			}
		}
		dashBtn := attachTactileSpring(ui.ButtonBase(c.Key("hub-bento-toggle")).Height(26).PaddingX(10).Radius(13).Center().
			FocusRing(false).Label(tl(onOff(u.bentoCollapsed, "展开数据仪表盘", "收起数据仪表盘"))), 1.03, 0.96, 1)
		dashBtn.Background(onOff(u.bentoCollapsed, pal.accent.Alpha(0.16), onOff(dashBtn.Hovered(), pal.tabHoverBg, pal.pillBg))).
			Border(1, onOff(u.bentoCollapsed, pal.accent.Alpha(0.45), pal.hairline)).Children(func() {
			ui.Text(c, tl(onOff(u.bentoCollapsed, "展开仪表盘", "收起仪表盘"))).FontSize(11.5).FontWeight(500).
				TextColor(onOff(u.bentoCollapsed, pal.accent, onOff(dashBtn.Hovered(), pal.text, pal.muted))).SingleLine()
		})
		if dashBtn.Clicked() {
			u.bentoCollapsed = !u.bentoCollapsed
		}
		expBtn := ui.ButtonBase(c.Key("hub-export-md")).Height(26).PaddingX(10).Radius(13).Center().
			FocusRing(false).Label(tl("导出观看记录为 Markdown"))
		expBtn.Background(onOff(expBtn.Hovered(), pal.tabHoverBg, pal.pillBg)).Border(1, pal.hairline).Children(func() {
			ui.Text(c, tl("导出 MD")).FontSize(11.5).FontWeight(500).
				TextColor(onOff(expBtn.Hovered(), pal.text, pal.muted)).SingleLine()
		})
		if expBtn.Clicked() {
			a.exportHubHistoryMarkdown()
		}
		jsonBtn := ui.ButtonBase(c.Key("hub-export-json")).Height(26).PaddingX(10).Radius(13).Center().
			FocusRing(false).Label(tl("导出观看记录为 JSON 备份"))
		jsonBtn.Background(onOff(jsonBtn.Hovered(), pal.tabHoverBg, pal.pillBg)).Border(1, pal.hairline).Children(func() {
			ui.Text(c, tl("备份 JSON")).FontSize(11.5).FontWeight(500).
				TextColor(onOff(jsonBtn.Hovered(), pal.text, pal.muted)).SingleLine()
		})
		if jsonBtn.Clicked() {
			a.exportHubHistoryJSON()
		}
		if finishedCount > 0 && !u.unfinished {
			cf := ui.ButtonBase(c.Key("hub-clear-finished")).Height(26).PaddingX(10).Radius(13).Center().
				FocusRing(false).Label(tl("清理已看完"))
			cf.Background(onOff(cf.Hovered(), pal.tabHoverBg, pal.pillBg)).Border(1, pal.hairline).Children(func() {
				ui.Text(c, tl(fmt.Sprintf("清理已看完 (%d)", finishedCount))).FontSize(11.5).FontWeight(500).
					TextColor(onOff(cf.Hovered(), pal.text, pal.muted)).SingleLine()
			})
			if cf.Clicked() {
				a.forgetFinishedHubItems()
			}
		}
	})
	ui.Box(c).Height(1).Background(pal.hairline)
}

func (a *app) hubUndoBanner(c *ui.Context) {
	u := &a.hubUI
	if u.lastForgot == nil {
		return
	}
	if time.Since(u.lastForgotAt) > 12*time.Second {
		u.lastForgot = nil
		return
	}
	ui.Row(c.Key("hub-undo-bar")).Padding(8, 18, 8, 20).Gap(10).AlignItems(ui.Center).
		Background(pal.accent.Alpha(onOff(pal.dark, float32(0.11), 0.07))).Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(pal.accent)
		ui.Text(c, tl("已移除 1 条观看记录")).FontSize(12).FontWeight(500).TextColor(pal.text).Grow(1).SingleLine()
		undoBtn := ui.ButtonBase(c.Key("hub-undo-btn")).Height(24).PaddingX(10).Radius(12).Center().
			FocusRing(false).Background(pal.accent).Label(tl("撤销删除"))
		undoBtn.Children(func() {
			ui.Text(c, tl("撤销")).FontSize(11.5).FontWeight(700).TextColor(white).SingleLine()
		})
		if undoBtn.Clicked() {
			a.undoForgetHubItem()
		}
		if iconButton(c.Key("hub-undo-dismiss"), iconClose, 11, pal.muted, "关闭提示").Clicked() {
			u.lastForgot = nil
		}
	})
	ui.Box(c).Height(1).Background(pal.hairline)
}

func historySearchField(c *ui.Context, query *string, handle *ui.Handle) {
	ui.Row(c.Key("history-field")).Width(300).Shrink(1).Height(32).Radius(8).Padding(0, 4, 0, 10).Gap(6).
		AlignItems(ui.Center).Background(pal.searchTint).Border(1, pal.searchBorder).Children(func() {
		ui.Icon(c, iconSearch).Size(13, 13).TextColor(pal.faint)
		in := ui.TextInputBase(c.Key("history-input"), query).Grow(1).MinWidth(0).
			Placeholder(tl("搜索标题或作者")).FontSize(13).Label(tl("搜索观看历史"))
		if handle != nil {
			in.Bind(handle)
		}
		if *query != "" && iconButton(c.Key("history-clear"), iconClose, 12, pal.muted, "清空搜索").Clicked() {
			*query = ""
			in.Focus()
		}
	})
}

func matchesHistory(words []string, title, author string) bool {
	text := strings.ToLower(title + "\n" + author)
	for _, w := range words {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}

type hubFilterCounts struct {
	rev             uint64
	query           string
	matches         []hub.Item
	all, unfinished map[hub.Source]int
}

// hubFilters is the source row: 全部 and one per mode, with how many each has,
// plus the 继续观看 toggle chip that narrows to unfinished items.
func (a *app) hubFilters(c *ui.Context) {
	u := &a.hubUI
	query := strings.TrimSpace(u.historyQuery)
	if u.counts.all == nil || u.counts.rev != u.itemsRev || u.counts.query != query {
		u.counts = hubFilterCounts{rev: u.itemsRev, query: query, all: map[hub.Source]int{}, unfinished: map[hub.Source]int{}}
		words := strings.Fields(strings.ToLower(query))
		if len(words) == 0 {
			u.counts.matches = u.items
		}
		for _, it := range u.items {
			if len(words) > 0 {
				if !matchesHistory(words, it.Title, it.Author) {
					continue
				}
				u.counts.matches = append(u.counts.matches, it)
			}
			u.counts.all[""]++
			if it.Source != "" {
				u.counts.all[it.Source]++
			}
			if it.Unfinished() {
				u.counts.unfinished[""]++
				if it.Source != "" {
					u.counts.unfinished[it.Source]++
				}
			}
		}
	}
	counts := onOff(u.unfinished, u.counts.unfinished, u.counts.all)
	allN, unfinishedN := counts[""], u.counts.unfinished[u.filter]
	ui.Row(c.Key("hub-filters")).Padding(10, 18, 10, 20).Gap(6).Wrap().AlignItems(ui.Center).
		Background(onOff(pal.dark, ui.RGBA(0, 0, 0, 0.16), ui.RGBA(15, 23, 42, 0.025))).Children(func() {
		chip := func(key, label string, dotColor ui.Color, hasDot bool, on bool, n int, act func()) {
			b := ui.ButtonBase(c.Key("hub-filter:" + key)).Height(28).PaddingX(11).Radius(14).Row().Gap(5).Center().
				FocusRing(false).Label(tl(label))
			bg, tc := ui.Transparent, pal.muted
			switch {
			case on:
				if hasDot {
					bg = dotColor.Alpha(onOff(pal.dark, float32(0.18), 0.12))
					b.Border(1, dotColor.Alpha(0.48))
				} else {
					bg = pal.tabActiveBg
					b.Border(1, pal.tabActiveBd)
				}
				tc = pal.strong
			case b.Hovered():
				bg, tc = pal.tabHoverBg, pal.text
				b.Border(1, pal.hairline)
			default:
				bg = pal.pillBg
				b.Border(1, pal.hairline)
			}
			b.Background(bg)
			b.Children(func() {
				if hasDot {
					ui.Box(c).Size(6.5, 6.5).Radius(3.5).Background(dotColor).Shrink(0)
				}
				text := label
				if n > 0 {
					text = fmt.Sprintf("%s %d", label, n)
				}
				ui.Text(c, tl(text)).FontSize(12).FontWeight(boldWeight(onOff(on, 600, 500))).TextColor(tc).SingleLine()
			})
			if b.Clicked() {
				act()
			}
		}
		chip("all", "全部", pal.accent, false, a.hubUI.filter == "", allN, func() { a.hubUI.filter = "" })
		for _, src := range a.allHubSources() {
			s := src
			if counts[s] > 0 || a.hubUI.filter == s {
				chip(string(s), a.hubSourceLabel(s), a.hubSourceColor(s), true, a.hubUI.filter == s, counts[s], func() { a.hubUI.filter = s })
			}
		}
		ui.Box(c).Grow(1)
		// Highlighted "继续观看" quick toggle chip with play icon.
		unfinBtn := ui.ButtonBase(c.Key("hub-filter:unfinished")).Height(28).PaddingX(11).Radius(14).Row().Gap(5).Center().
			FocusRing(false).Label(tl("继续观看"))
		if a.hubUI.unfinished {
			unfinBtn.Background(pal.accent.Alpha(onOff(pal.dark, float32(0.20), 0.13))).
				Border(1, pal.accent.Alpha(0.55))
		} else if unfinBtn.Hovered() {
			unfinBtn.Background(pal.tabHoverBg).Border(1, pal.hairline)
		} else {
			unfinBtn.Background(pal.pillBg).Border(1, pal.hairline)
		}
		unfinBtn.Children(func() {
			ui.Icon(c, iconPlay).Size(10, 10).TextColor(onOff(a.hubUI.unfinished, pal.accent, pal.muted))
			txt := "继续观看"
			if unfinishedN > 0 {
				txt = fmt.Sprintf("继续观看 %d", unfinishedN)
			}
			ui.Text(c, tl(txt)).FontSize(12).FontWeight(onOff(a.hubUI.unfinished, 600, 500)).
				TextColor(onOff(a.hubUI.unfinished, pal.strong, pal.muted)).SingleLine()
		})
		if unfinBtn.Clicked() {
			a.hubUI.unfinished = !a.hubUI.unfinished
		}
	})
	ui.Box(c).Height(1).Background(pal.hairline)
}

// The panel shows its entries two to a line once it is wide enough for two
// entries' titles to read; narrower, one.
const (
	hubPanelMaxW  = float32(1120)
	hubTwoColMinW = float32(860)
	hubColGap     = float32(10)
)

// hubColW is one column's width in a panel panelW wide, inside the lines'
// 16 inset each side and the panel's border.
func hubColW(panelW float32, cols int) float32 {
	return (panelW - 2 - 32 - hubColGap*float32(cols-1)) / float32(cols)
}

// hubLine is one row of the history list: a day's heading (with count), or up
// to cols entries of that day side by side.
type hubLine struct {
	day      string
	dayCount int
	items    []hub.Item
}

// hubTimeline lays the merged items out under their day headings, cols to a
// line, keeping only filter's source when one is chosen and only unfinished
// items when unfinished is true.
func hubTimeline(items []hub.Item, filter hub.Source, unfinished bool, now time.Time, cols int) []hubLine {
	return hubTimelineFiltered(items, filter, unfinished, false, "", false, "", now, cols)
}

func hubMatchesTimeRange(watchedAt, now time.Time, timeRange string) bool {
	if timeRange == "" {
		return true
	}
	day := hubDay(watchedAt, now)
	switch timeRange {
	case "today":
		return day == "今天"
	case "week":
		if watchedAt.IsZero() {
			return false
		}
		return now.Sub(watchedAt) <= 7*24*time.Hour
	case "older":
		return day == "更早"
	default:
		return true
	}
}

func hubTimelineFiltered(items []hub.Item, filter hub.Source, unfinished bool, longOnly bool, timeRange string, sortUnfinished bool, query string, now time.Time, cols int) []hubLine {
	return hubTimelineFilteredStatus(items, filter, unfinished, "", longOnly, timeRange, sortUnfinished, query, now, cols)
}

func hubTimelineFilteredStatus(items []hub.Item, filter hub.Source, unfinished bool, statusFilter string, longOnly bool, timeRange string, sortUnfinished bool, query string, now time.Time, cols int) []hubLine {
	pq := parseSmartQuery(query)
	filtered := make([]hub.Item, 0, len(items))
	for _, it := range items {
		if filter != "" && it.Source != filter {
			continue
		}
		if unfinished && !it.Unfinished() {
			continue
		}
		if !hubStatusMatch(it, statusFilter) {
			continue
		}
		if longOnly && it.Duration < 3*time.Minute {
			continue
		}
		if !hubMatchesTimeRange(it.WatchedAt, now, timeRange) {
			continue
		}
		if !pq.Empty() && !pq.MatchesItem(it) {
			continue
		}
		filtered = append(filtered, it)
	}
	if sortUnfinished && len(filtered) > 1 {
		unfin := make([]hub.Item, 0, len(filtered))
		rest := make([]hub.Item, 0, len(filtered))
		for _, it := range filtered {
			if it.Unfinished() {
				unfin = append(unfin, it)
			} else {
				rest = append(rest, it)
			}
		}
		var out []hubLine
		appendGroup := func(heading string, group []hub.Item) {
			if len(group) == 0 {
				return
			}
			out = append(out, hubLine{day: heading, dayCount: len(group)})
			for i := 0; i < len(group); i += cols {
				out = append(out, hubLine{items: group[i:min(i+cols, len(group))]})
			}
		}
		appendGroup("未看完 · 接着看", unfin)
		appendGroup("其他记录", rest)
		return out
	}

	var out []hubLine
	last := ""
	lastDayIdx := -1
	for _, it := range filtered {
		if day := hubDay(it.WatchedAt, now); day != last {
			lastDayIdx = len(out)
			out = append(out, hubLine{day: day})
			last = day
		}
		if lastDayIdx >= 0 {
			out[lastDayIdx].dayCount++
		}
		if n := len(out); out[n-1].day == "" && len(out[n-1].items) < cols {
			out[n-1].items = append(out[n-1].items, it)
			continue
		}
		out = append(out, hubLine{items: []hub.Item{it}})
	}
	return out
}

// hubEntries draws one line of entries, each a column colW wide, so a line
// short of entries keeps them under the columns above.
func (a *app) hubEntries(c *ui.Context, key string, items []hub.Item, colW float32, when func(hub.Item) string, onForget func(hub.Item)) {
	ui.Row(c.Key(key)).Padding(4, 16, 4, 16).Gap(hubColGap).AlignItems(ui.Start).Children(func() {
		for _, it := range items {
			ui.Column(c.Key("cell:" + it.Key())).Width(colW).Children(func() {
				a.hubRow(c, "hub-item:"+it.Key(), it, when(it), onForget)
			})
		}
	})
}

// hubDay is the heading a watch time falls under: 今天, 昨天, 本周 (since
// Monday), or 更早, where an entry with no time goes too.
func hubDay(t, now time.Time) string {
	if t.IsZero() {
		return "更早"
	}
	t = t.In(now.Location())
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	monday := today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
	switch {
	case !t.Before(today):
		return "今天"
	case !t.Before(today.AddDate(0, 0, -1)):
		return "昨天"
	case !t.Before(monday):
		return "本周"
	}
	return "更早"
}

// hubWhen is the time an entry shows at its right: the clock within the two
// days its heading names, the weekday within the week, then the date.
func hubWhen(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	t = t.In(now.Location())
	switch hubDay(t, now) {
	case "今天", "昨天":
		return t.Format("15:04")
	case "本周":
		return [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}[t.Weekday()] + " " + t.Format("15:04")
	}
	if t.Year() == now.Year() {
		return fmt.Sprintf("%d月%d日", t.Month(), t.Day())
	}
	return fmt.Sprintf("%d年%d月%d日", t.Year(), t.Month(), t.Day())
}

type hubTimelineKey struct {
	rev            uint64
	filter         hub.Source
	unfinished     bool
	statusFilter   string
	longOnly       bool
	timeRange      string
	sortUnfinished bool
	query          string
	cols           int
	day            time.Time
}

type hubTimelineCache struct {
	key   hubTimelineKey
	lines []hubLine
}

func (a *app) hubResumeHero(c *ui.Context, it hub.Item) {
	srcColor := a.hubSourceColor(it.Source)
	title := hubItemTitle(it)
	prog := hubProgressText(it)
	remTxt := formatWatchRemaining(it.Progress, it.Duration)
	frac := float32(0)
	if it.Duration > 0 && it.Progress > 0 {
		frac = min(1, max(0, float32(it.Progress)/float32(it.Duration)))
	}
	ui.Box(c.Key("hub-resume-hero-wrap")).Padding(12, 16, 2, 16).Children(func() {
		hero := ui.Row(c.Key("hub-resume-hero")).Padding(10, 14).Gap(14).Radius(15).AlignItems(ui.Center)
		applyLiquidGlassCard(hero, srcColor, true)
		attachRotatingConicBorder(hero, 15, true, srcColor)
		hero.Children(func() {
			ui.Box(c).Size(98, 56).Radius(9).Clip().Background(pal.well).
				Border(1, ui.RGBA(255, 255, 255, 0.14)).Shrink(0).Children(func() {
				if bmp := a.hubCover(it.Source, it.Cover, coverEdge); bmp != nil {
					ui.Image(c, bmp).Fill().Fit(ui.Cover)
				}
				if frac > 0 {
					ui.Box(c).Absolute().Left(0).Right(0).Bottom(0).Height(3.5).Background(ui.RGBA(0, 0, 0, 0.45)).Children(func() {
						ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).Width(98 * frac).
							Gradient(srcColor.Mix(ui.RGB(255, 255, 255), 0.18), srcColor, 90)
					})
				}
			})
			ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Height(19).Padding(0, 7, 0, 5).Gap(4).Radius(9.5).AlignItems(ui.Center).Background(srcColor.Alpha(0.18)).Children(func() {
						drawStatusOrb(c, "hub-hero-orb", 9, srcColor, true)
						ui.Text(c, tl("最近正在看")).FontSize(10.5).FontWeight(700).TextColor(srcColor).SingleLine()
					})
					ui.Text(c, tl(a.hubSourceLabel(it.Source))).FontSize(11).FontWeight(600).TextColor(pal.muted).SingleLine()
					if prog != "" {
						ui.Text(c, tl("· "+prog)).FontSize(11).TextColor(pal.faint).SingleLine()
					}
					if remTxt != "" && remTxt != "已看完" {
						ui.Text(c, tl("· "+remTxt)).FontSize(10.5).FontWeight(600).TextColor(srcColor).SingleLine()
					}
				})
				ui.Text(c, tl(title)).FontSize(13.5).FontWeight(700).TextColor(pal.strong).SingleLine()
			})
			if frac > 0 {
				drawMiniRingProgress(c, "hub-hero-ring", 28, frac, srcColor)
			}
			restartHero := attachTactileSpring(ui.ButtonBase(c.Key("hub-resume-hero-restart")).Height(32).PaddingX(11).Radius(16).Center().
				FocusRing(false).Background(pal.pillBg).Border(1, pal.hairline).Label(tl("从头播放最近记录")), 1.03, 0.96, 1)
			restartHero.Children(func() {
				ui.Text(c, tl("从头看")).FontSize(12).FontWeight(600).TextColor(pal.muted).SingleLine()
			})
			if restartHero.Clicked() {
				fresh := it
				fresh.Progress = 0
				a.hubOpenItem(fresh)
			}
			playBtn := attachTactileSpring(ui.ButtonBase(c.Key("hub-resume-hero-play")).Height(32).PaddingX(14).Radius(16).Row().Gap(6).Center().
				FocusRing(false).Background(srcColor).Shadow(0, 6, 18, -3, srcColor.Alpha(0.45)).Label(tl("继续播放最近记录")), 1.04, 0.95, 1)
			playBtn.Children(func() {
				ui.Icon(c, iconPlay).Size(11, 11).TextColor(white)
				ui.Text(c, tl("继续播放")).FontSize(12).FontWeight(700).TextColor(white).SingleLine()
			})
			if playBtn.Clicked() {
				a.hubOpenItem(it)
			}
		})
	})
}

func (a *app) hubHistoryBody(c *ui.Context, panelW float32, cols int) {
	if a.hubUI.loading && len(a.hubUI.items) == 0 {
		ui.Text(c, tl("正在读取各模式的观看历史…")).FontSize(13).TextColor(pal.faint).Padding(20, 22)
		return
	}
	now := time.Now()
	u := &a.hubUI
	y, m, d := now.Date()
	qNorm := strings.ToLower(strings.TrimSpace(u.historyQuery))
	key := hubTimelineKey{u.itemsRev, u.filter, u.unfinished, u.statusFilter, u.longOnly, u.timeRange, u.sortUnfinished, qNorm, cols, time.Date(y, m, d, 0, 0, 0, 0, now.Location())}
	if prev := u.timeline.key; prev != key {
		if prev.query != key.query || prev.filter != key.filter || prev.unfinished != key.unfinished || prev.statusFilter != key.statusFilter || prev.longOnly != key.longOnly || prev.timeRange != key.timeRange || prev.sortUnfinished != key.sortUnfinished {
			u.list = ui.ListState{}
		}
		u.timeline = hubTimelineCache{key: key, lines: hubTimelineFilteredStatus(u.items, u.filter, u.unfinished, u.statusFilter, u.longOnly, u.timeRange, u.sortUnfinished, qNorm, now, cols)}
	}
	lines := u.timeline.lines
	colW := hubColW(panelW, cols)
	when := func(it hub.Item) string { return hubWhen(it.WatchedAt, now) }
	if len(lines) == 0 {
		ui.Column(c).Gap(8).Padding(36, 24).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(44, 44).Radius(14).Background(pal.pillBg).Border(1, pal.hairline).Center().Children(func() {
				ui.Icon(c, onOff(qNorm != "" || u.timeRange != "", iconSearch, iconHistory)).Size(20, 20).TextColor(pal.faint)
			})
			switch {
			case a.incognitoFor(u.filter):
				ui.Text(c, tl("无痕模式已开启")).FontSize(14.5).FontWeight(boldWeight(600)).TextColor(pal.text)
				ui.Text(c, tl("不再记录观看进度，已有记录暂时隐藏，在设置 → 观看记录里关闭后恢复显示。")).FontSize(12.5).TextColor(pal.faint)
			case qNorm != "" || u.timeRange != "" || u.longOnly:
				ui.Text(c, tl("没有匹配的观看记录")).FontSize(14.5).FontWeight(boldWeight(600)).TextColor(pal.text)
				ui.Text(c, tl("试试更换关键词或切换时间范围。")).FontSize(12.5).TextColor(pal.faint)
				if ui.Button(c.Key("hub-clear-q"), tl("重置筛选")).Clicked() {
					u.historyQuery = ""
					u.timeRange = ""
					u.longOnly = false
				}
			case a.hubUI.unfinished:
				ui.Text(c, tl("没有未看完的记录")).FontSize(14.5).FontWeight(boldWeight(600)).TextColor(pal.text)
				ui.Text(c, tl("播到一半的视频和剧集会出现在这里，方便接着上次的位置继续看。")).FontSize(12.5).TextColor(pal.faint)
			default:
				ui.Text(c, tl("还没有观看记录")).FontSize(14.5).FontWeight(boldWeight(600)).TextColor(pal.text)
				ui.Text(c, tl("在任一模式里播放过的视频和剧集会出现在这里，登录后还会并进各站自己的历史。")).FontSize(12.5).TextColor(pal.faint)
			}
		})
		return
	}
	// BoardUI Bento KPI Dashboard + EvilCharts 7-Day / 24h Neon Charts + Top Authors.
	if !u.bentoCollapsed {
		a.drawHubBentoDashboard(c, u.items, u.filter, now)
	}
	// Show a quick one-click "最近正在看" Resume Hero bar when browsing full history with >= 3 records.
	if len(u.items) >= 3 && !u.unfinished && u.filter == "" && qNorm == "" && u.timeRange == "" {
		for _, it := range u.items {
			if it.Unfinished() {
				a.hubResumeHero(c, it)
				break
			}
		}
	}
	a.hubUI.list.Key = func(row int) any {
		if row >= len(lines) {
			return "hub-foot"
		}
		if l := lines[row]; l.day != "" {
			return "day:" + l.day
		}
		return fmt.Sprintf("%d:%s", cols, lines[row].items[0].Key())
	}
	ui.List(c.Key("hub-history"), &a.hubUI.list, len(lines)+1, func(row int) {
		if row == len(lines) {
			ui.Box(c.Key("hub-foot")).Height(16)
			return
		}
		l := lines[row]
		if l.day != "" {
			ui.Row(c).Padding(14, 18, 6, 18).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(pal.accent)
				ui.Text(c, tl(l.day)).FontSize(13).FontWeight(boldWeight(700)).TextColor(pal.strong).SingleLine()
				if l.dayCount > 0 {
					ui.Row(c).Height(19).PaddingX(7).Radius(9.5).AlignItems(ui.Center).
						Background(pal.pillBg).Border(1, pal.hairline).Children(func() {
						ui.Text(c, tl(fmt.Sprintf("%d 条", l.dayCount))).FontSize(10.5).FontWeight(boldWeight(600)).TextColor(pal.muted).SingleLine()
					})
				}
				ui.Box(c).Height(1).Grow(1).Background(pal.hairline)
			})
			return
		}
		a.hubEntries(c, "hub-line:"+l.items[0].Key(), l.items, colW, when, a.forgetHubItem)
	}).Grow(1)
}

func (a *app) hubSearchBody(c *ui.Context, panelW float32, cols int) {
	colW := hubColW(panelW, cols)
	noWhen := func(hub.Item) string { return "" }
	u := &a.hubUI
	// Embedded Liquid Glass omnibox for instant re-search & advanced syntax.
	ui.Row(c.Key("hub-search-omni-wrap")).Padding(10, 20, 8, 20).Gap(8).AlignItems(ui.Center).Children(func() {
		qFocused := c.Focused(u.searchInputBox)
		ui.Row(c.Key("hub-search-omni")).Grow(1).MinWidth(0).Height(36).PaddingX(12).Gap(8).Radius(18).AlignItems(ui.Center).
			Background(onOff(qFocused, pal.searchFocus, pal.searchTint)).
			Border(1, onOff(qFocused, pal.accent.Alpha(0.58), pal.searchBorder)).Children(func() {
			ui.Icon(c, iconSearch).Size(13.5, 13.5).TextColor(onOff(qFocused, pal.accent, pal.muted))
			in := ui.TextInputBase(c.Key("hub-omni-input"), &u.searchDraft).Bind(&u.searchInputBox).
				Grow(1).MinWidth(0).FontSize(13).Placeholder(tl("全站搜索（支持 @作者  -排除词  >3m  site:bili）")).Label(tl("全站搜索输入框"))
			if u.focusSearchInput {
				u.focusSearchInput = false
				in.Focus()
			}
			if in.Submitted() {
				a.openHubSearch(u.searchDraft)
			}
			if u.searchDraft != "" {
				if iconButton(c.Key("hub-omni-clear"), iconClose, 11, pal.muted, "清空全站搜索").Clicked() {
					u.searchDraft = ""
				}
			}
		})
		goBtn := ui.ButtonBase(c.Key("hub-omni-go")).Height(36).PaddingX(16).Radius(18).Center().
			FocusRing(false).Background(pal.accent).Label(tl("立即搜索"))
		goBtn.Children(func() {
			ui.Text(c, tl("搜索")).FontSize(12.5).FontWeight(700).TextColor(white).SingleLine()
		})
		if goBtn.Clicked() {
			a.openHubSearch(u.searchDraft)
		}
	})
	// Quick one-click smart syntax pills & "只看未看过" filter.
	ui.Row(c.Key("hub-search-syntax")).Padding(0, 20, 8, 20).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
		syntaxPills := []struct{ label, token string }{
			{"长视频 >3m", ">3m"},
			{"短片 <1m", "<1m"},
			{"仅抖音", "site:dy"},
			{"仅B站", "site:bili"},
			{"仅YouTube", "site:yt"},
		}
		for _, sp := range syntaxPills {
			tok := sp.token
			active := strings.Contains(strings.ToLower(u.searchDraft), strings.ToLower(tok))
			sb := ui.ButtonBase(c.Key("hub-syn:"+tok)).Height(24).PaddingX(9).Radius(12).Center().FocusRing(false).Label(tl("快捷语法：" + sp.label))
			if active {
				sb.Background(pal.accent.Alpha(0.18)).Border(1, pal.accent.Alpha(0.45))
			} else {
				sb.Background(onOff(sb.Hovered(), pal.tabHoverBg, pal.pillBg)).Border(1, pal.hairline)
			}
			sb.Children(func() {
				ui.Text(c, tl(sp.label)).FontSize(11).FontWeight(onOff(active, 700, 500)).
					TextColor(onOff(active, pal.accent, pal.muted)).SingleLine()
			})
			if sb.Clicked() {
				if active {
					var kept []string
					for _, f := range strings.Fields(u.searchDraft) {
						if !strings.EqualFold(f, tok) {
							kept = append(kept, f)
						}
					}
					u.searchDraft = strings.Join(kept, " ")
				} else {
					u.searchDraft = strings.TrimSpace(u.searchDraft + " " + tok)
				}
				if strings.TrimSpace(u.searchDraft) != "" && u.query != "" {
					a.openHubSearch(u.searchDraft)
				}
			}
		}
		hwBtn := ui.ButtonBase(c.Key("hub-syn:unwatched")).Height(24).PaddingX(9).Radius(12).Center().FocusRing(false).Label(tl("只看未看过的结果"))
		if u.searchHideWatched {
			hwBtn.Background(pal.accent.Alpha(0.18)).Border(1, pal.accent.Alpha(0.45))
		} else {
			hwBtn.Background(onOff(hwBtn.Hovered(), pal.tabHoverBg, pal.pillBg)).Border(1, pal.hairline)
		}
		hwBtn.Children(func() {
			ui.Text(c, tl("只看未看过")).FontSize(11).FontWeight(onOff(u.searchHideWatched, 700, 500)).
				TextColor(onOff(u.searchHideWatched, pal.accent, pal.muted)).SingleLine()
		})
		if hwBtn.Clicked() {
			u.searchHideWatched = !u.searchHideWatched
		}
	})
	// Quick source filter chips across search results.
	if len(u.sections) > 0 {
		totalHits := 0
		for _, sec := range u.sections {
			totalHits += len(sec.Items)
		}
		ui.Row(c.Key("hub-search-chips")).Padding(0, 20, 8, 20).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			allOn := u.searchFilter == ""
			allChip := ui.ButtonBase(c.Key("hub-sf:all")).Height(26).PaddingX(10).Radius(13).Center().FocusRing(false).Label(tl("全部来源"))
			if allOn {
				allChip.Background(pal.accent.Alpha(0.18)).Border(1, pal.accent.Alpha(0.45))
			} else {
				allChip.Background(onOff(allChip.Hovered(), pal.tabHoverBg, pal.pillBg)).Border(1, pal.hairline)
			}
			allChip.Children(func() {
				ui.Text(c, tl(fmt.Sprintf("全部 (%d)", totalHits))).FontSize(11.5).FontWeight(onOff(allOn, 700, 500)).
					TextColor(onOff(allOn, pal.accent, pal.muted)).SingleLine()
			})
			if allChip.Clicked() {
				u.searchFilter = ""
			}
			for _, sec := range u.sections {
				if len(sec.Items) == 0 && !u.pending[sec.Source] {
					continue
				}
				src := sec.Source
				on := u.searchFilter == src
				lbl := a.hubSourceLabel(src)
				if u.pending[src] {
					lbl += " …"
				} else {
					lbl += fmt.Sprintf(" %d", len(sec.Items))
				}
				sc := a.hubSourceColor(src)
				ch := ui.ButtonBase(c.Key("hub-sf:"+string(src))).Height(26).PaddingX(10).Radius(13).Row().Gap(5).Center().
					FocusRing(false).Label(tl("筛选来源：" + a.hubSourceLabel(src)))
				if on {
					ch.Background(sc.Alpha(0.18)).Border(1, sc.Alpha(0.48))
				} else {
					ch.Background(onOff(ch.Hovered(), pal.tabHoverBg, pal.pillBg)).Border(1, pal.hairline)
				}
				ch.Children(func() {
					ui.Box(c).Size(5.5, 5.5).Radius(3).Background(sc)
					ui.Text(c, tl(lbl)).FontSize(11.5).FontWeight(onOff(on, 700, 500)).
						TextColor(onOff(on, sc, pal.muted)).SingleLine()
				})
				if ch.Clicked() {
					u.searchFilter = src
				}
			}
		})
	}
	ui.Box(c).Height(1).Background(pal.hairline)
	if u.query == "" && len(u.sections) == 0 {
		ui.Scroll(c.Key("hub-search-empty")).Grow(1).Padding(16, 22).Children(func() {
			ui.Column(c).Gap(10).Children(func() {
				ui.Text(c, tl("输入关键词，一键并发搜索所有平台")).FontSize(13.5).FontWeight(600).TextColor(pal.strong)
				ui.Text(c, tl("高级语法：@作者名   -排除词   >3m / <60s   site:bili / site:dy / site:yt")).FontSize(12).TextColor(pal.muted)
				if a.hub != nil {
					if recent := a.searchHistory(a.currentHubSource()).Searches(12); len(recent) > 0 {
						ui.Text(c, tl("最近搜索")).FontSize(12).FontWeight(600).TextColor(pal.muted).Padding(8, 0, 0, 0)
						ui.Row(c).Gap(6).Wrap().Children(func() {
							for i, q := range recent {
								txt := q.Text
								b := ui.ButtonBase(c.Key(fmt.Sprintf("hub-omni-rec:%d", i))).Height(28).PaddingX(11).Radius(14).Center().
									FocusRing(false).Background(pal.pillBg).Border(1, pal.hairline).Label(tl("搜索 " + txt))
								b.Children(func() {
									ui.Text(c, tl(txt)).FontSize(12).TextColor(pal.text).SingleLine()
								})
								if b.Clicked() {
									a.openHubSearch(txt)
								}
							}
						})
					}
				}
			})
		})
		return
	}
	ui.Scroll(c.Key("hub-search")).Grow(1).Padding(0, 0, 14, 0).Children(func() {
		found := false
		for _, sec := range a.hubUI.sections {
			if u.searchFilter != "" && sec.Source != u.searchFilter {
				continue
			}
			pending := a.hubUI.pending[sec.Source]
			found = found || len(sec.Items) > 0
			ui.Row(c.Key("hub-sec:"+string(sec.Source))).Height(40).Padding(8, 22, 0, 22).Gap(8).AlignItems(ui.Center).Children(func() {
				srcLabel := a.hubSourceLabel(sec.Source)
				a.hubSourceDot(c, sec.Source)
				ui.Text(c, tl(srcLabel)).FontSize(13.5).FontWeight(boldWeight(700)).TextColor(pal.strong)
				switch {
				case pending:
					ui.Text(c, tl("搜索中…")).FontSize(12).TextColor(pal.faint)
				case sec.Err != "":
					ui.Text(c, tl("没搜到："+sec.Err)).FontSize(12).TextColor(pal.faint).Shrink(1).MinWidth(0).SingleLine()
				case len(sec.Items) == 0:
					ui.Text(c, tl("没有结果")).FontSize(12).TextColor(pal.faint)
				default:
					ui.Text(c, tl(fmt.Sprint(len(sec.Items)))).FontSize(12).TextColor(pal.faint)
				}
				ui.Box(c).Grow(1)
				src := sec.Source
				switch {
				case src == hub.Douyin && sec.Err == dy.ErrNeedLogin.Error():
					if hubTextButton(c, "hub-login:"+string(src), "登录抖音", "登录抖音") {
						a.hubUI.open = false
						a.openLogin()
					}
				case !pending && sec.Err != "":
					if hubTextButton(c, "hub-retry:"+string(src), "重试", "重试"+srcLabel) {
						a.retryHubSearch(src)
					}
				case len(sec.Items) > 0:
					if hubTextButton(c, "hub-more:"+string(src), "在"+srcLabel+"查看全部", "在"+srcLabel+"查看全部") {
						a.hubOpenNative(src, a.hubUI.query)
					}
				}
			})
			items := sec.Items
			if u.searchHideWatched && len(items) > 0 {
				var unwatched []hub.Item
				for _, it := range items {
					if it.Progress == 0 && it.WatchedAt.IsZero() {
						unwatched = append(unwatched, it)
					}
				}
				items = unwatched
			}
			for i := 0; i < len(items); i += cols {
				line := items[i:min(i+cols, len(items))]
				a.hubEntries(c, "hub-hits:"+line[0].Key(), line, colW, noWhen, nil)
			}
		}
		if !found && len(a.hubUI.pending) == 0 && len(a.hubUI.sections) > 0 {
			ui.Column(c).Gap(4).Padding(16, 22).Children(func() {
				ui.Text(c, tl("没有找到相关内容")).FontSize(14).FontWeight(boldWeight(600)).TextColor(pal.muted)
				ui.Text(c, tl("试试别的关键词，或者在某个模式里用它自己的搜索页。")).FontSize(12.5).TextColor(pal.faint)
			})
		}
	})
}

// hubTextButton is a small accent-colored text button, as a section's 查看全部.
func hubTextButton(c *ui.Context, key, text, label string) bool {
	b := ui.ButtonBase(c.Key(key)).Height(26).PaddingX(10).Radius(13).FocusRing(false).Label(tl(label))
	if b.Hovered() {
		b.Background(pal.hover)
	}
	b.Children(func() {
		ui.Text(c, tl(text)).FontSize(12).TextColor(pal.accent).SingleLine()
	})
	return b.Clicked()
}

// Every entry's thumbnail is one 16:9 box, so rows line up whichever site they
// come from; a portrait cover shows whole in it, over a blur of itself.
const (
	hubThumbW = float32(156)
	hubThumbH = hubThumbW * 9 / 16
)

func hubPortrait(src hub.Source) bool {
	if _, ok := knownPluginManifest(string(src)); ok {
		return true
	}
	return src == hub.Douyin || src == hub.TikTok || src == hub.Hongguo || src == hub.Renren || src == hub.TVBox || src == hub.Dongpian || src == hub.Fanqie || src == hub.Ximalaya
}

func (a *app) hubPortrait(src hub.Source) bool {
	if _, ok := a.lookupPluginManifest(string(src)); ok {
		return true
	}
	return hubPortrait(src)
}

func hubSourceColor(src hub.Source) ui.Color {
	if m, ok := knownPluginManifest(string(src)); ok {
		return parsePluginAccent(m.EffectiveAccent())
	}
	switch src {
	case hub.Hongguo:
		return hongguoAccent
	case hub.TikTok:
		return ui.Hex("#00c4bd")
	case hub.Bili:
		return biliAccent
	case hub.YouTube:
		return youtubeAccent
	case hub.Renren:
		return renrenAccent
	case hub.TVBox:
		return tvboxAccent
	case hub.Fanqie:
		return fanqieAccent
	case hub.Live:
		return liveAccent
	case hub.Ximalaya:
		return ximalayaAccent
	case hub.Dongpian:
		return defaultPluginAccent
	}
	return douyinAccent
}

func (a *app) hubSourceColor(src hub.Source) ui.Color {
	if m, ok := a.lookupPluginManifest(string(src)); ok {
		return parsePluginAccent(m.EffectiveAccent())
	}
	return hubSourceColor(src)
}

func (a *app) hubSourceDot(c *ui.Context, src hub.Source) {
	ui.Box(c).Width(7).Height(7).Radius(3.5).Shrink(0).Background(a.hubSourceColor(src))
}

// hubRow is one entry: its thumbnail, title, site and author or episode, how
// far it was watched, and when at that line's end, leaving the title the
// column's whole width. When onForget is non-nil, hovering reveals a × button
// to remove the entry from watch history.
func (a *app) hubRow(c *ui.Context, key string, it hub.Item, when string, onForget func(hub.Item)) {
	if it.ID == "" {
		return
	}
	title := hubItemTitle(it)
	srcColor := a.hubSourceColor(it.Source)
	wrap := ui.Box(c.Key("wrap:" + key))
	hovered := wrap.Hovered()
	wrap.Children(func() {
		b := ui.ButtonBase(c.Key(key)).Row().Padding(9, 11).Gap(13).Radius(14).
			AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(tl(title))
		openInTab := func(bg bool) {
			if a.hubSourceMissing(it) {
				return
			}
			if !bg {
				a.hubUI.open = false
			}
			a.browserOpenHubItemTab(it, bg)
		}
		a.browserCardGesture(b, openInTab)
		activeHover := hovered || b.Hovered()
		applyLiquidGlassCard(b, srcColor, activeHover)
		attachTactileSpring(b, 1.012, 0.988, 1.5)
		b.Children(func() {
			a.hubThumb(c, it, activeHover)
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(6).AlignItems(ui.Stretch).Children(func() {
				t := ui.Text(c, tl(title)).FontSize(13.5).FontWeight(boldWeight(600)).TextColor(pal.text).MaxLines(2)
				switch {
				case onForget != nil && a.hub != nil:
					t.Padding(0, 68, 0, 0)
				case onForget != nil || a.hub != nil:
					t.Padding(0, onOff(a.hub != nil, float32(44), 22), 0, 0)
				}
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					meta := a.hubSourceLabel(it.Source)
					if sub := hubItemSub(it); sub != "" {
						meta += " · " + sub
					}
					ui.Row(c).Height(20).PaddingX(7).Gap(5).Radius(6).AlignItems(ui.Center).Shrink(1).MinWidth(0).
						Background(srcColor.Alpha(onOff(pal.dark, float32(0.14), 0.09))).Children(func() {
						ui.Box(c).Size(5.5, 5.5).Radius(3).Background(srcColor).Shrink(0)
						ui.Text(c, tl(meta)).FontSize(11).FontWeight(500).TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0)
					})
					if !a.hubSourceReady(it.Source) {
						ui.Text(c, tl("插件未启用")).FontSize(11).TextColor(pal.faint).SingleLine().Shrink(0)
					}
				})
				p := hubProgressText(it)
				if p == "" && when == "" {
					return
				}
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if p != "" {
						pBg := srcColor.Alpha(onOff(pal.dark, float32(0.14), 0.10))
						pFg := srcColor
						if it.Finished() {
							pBg = pal.pillBg
							pFg = pal.muted
						}
						ui.Row(c).Height(20).PaddingX(7).Radius(6).AlignItems(ui.Center).Background(pBg).Shrink(1).MinWidth(0).Children(func() {
							ui.Text(c, tl(p)).FontSize(11).FontWeight(600).TextColor(pFg).SingleLine()
						})
						if it.Unfinished() && it.Duration > 0 && it.Progress > 0 {
							remTxt := formatWatchRemaining(it.Progress, it.Duration)
							if remTxt != "" {
								ui.Row(c).Height(20).PaddingX(6).Radius(6).AlignItems(ui.Center).
									Background(pal.pillBg).Border(1, pal.hairline).Shrink(0).Children(func() {
									ui.Text(c, tl(remTxt)).FontSize(10.5).FontWeight(600).TextColor(pal.muted).SingleLine()
								})
							}
						}
					}
					ui.Box(c).Grow(1)
					if when != "" && !(onForget != nil && it.Unfinished() && hovered) {
						ui.Text(c, tl(when)).FontSize(11.5).TextColor(pal.faint).SingleLine().Shrink(0)
					}
				})
			})
		})
		if b.Clicked() && !a.browserHandleCardClick(b, openInTab) {
			a.hubOpenItem(it)
		}
		if onForget != nil && it.Unfinished() && hovered {
			ui.Row(c.Key("hub-hover-actions:" + it.Key())).Absolute().Bottom(8).Right(10).Gap(5).AlignItems(ui.Center).Transition(pillTransition).Children(func() {
				db := attachTactileSpring(ui.Box(c.Key("hub-done-item:"+it.Key())).Height(21).PaddingX(8).Radius(10.5).Center().Cursor(ui.CursorPointer).
					Background(onOff(pal.dark, ui.RGBA(24, 28, 42, 0.92), ui.RGBA(245, 247, 252, 0.96))).Border(1, pal.hairline).
					Label(tl("标记已看完 "+title)), 1.04, 0.95, 1)
				if db.Hovered() {
					db.Background(pal.accent.Alpha(0.22)).Border(1, pal.accent.Alpha(0.55))
				}
				db.HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
						a.markHubItemFinished(it)
						return true
					}
					return false
				})
				db.Children(func() {
					ui.Text(c, tl("✓ 已看")).FontSize(10.5).FontWeight(600).TextColor(onOff(db.Hovered(), pal.accent, pal.text)).SingleLine()
				})

				rb := attachTactileSpring(ui.Box(c.Key("hub-restart-item:"+it.Key())).Height(21).PaddingX(8).Radius(10.5).Center().Cursor(ui.CursorPointer).
					Background(onOff(pal.dark, ui.RGBA(24, 28, 42, 0.92), ui.RGBA(245, 247, 252, 0.96))).Border(1, pal.hairline).
					Label(tl("从头播放 "+title)), 1.04, 0.95, 1)
				if rb.Hovered() {
					rb.Background(pal.accent.Alpha(0.22)).Border(1, pal.accent.Alpha(0.55))
				}
				rb.HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
						fresh := it
						fresh.Progress = 0
						a.hubOpenItem(fresh)
						return true
					}
					return false
				})
				rb.Children(func() {
					ui.Text(c, tl("从头看")).FontSize(10.5).FontWeight(600).TextColor(onOff(rb.Hovered(), pal.accent, pal.text)).SingleLine()
				})
			})
		}
		if a.hub != nil {
			saved := a.hub.IsBookmarked(it.Source, it.ID)
			starRight := float32(6)
			if onForget != nil {
				starRight = 28
			}
			star := ui.Box(c.Key("hub-bookmark-item:" + it.Key())).Absolute().Top(6).Right(starRight).
				Width(20).Height(20).Radius(10).Center().Cursor(ui.CursorPointer).
				Label(tl(onOff(saved, "取消本地收藏 "+title, "本地收藏 "+title))).
				Opacity(onOff(saved || hovered, float32(1), 0))
			if star.Hovered() {
				star.Background(pal.tabHoverBg)
			}
			star.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					a.toast = onOff(a.toggleLocalBookmark(it), "已加入本地收藏", "已取消本地收藏")
					return true
				}
				return false
			})
			star.Children(func() {
				ui.Icon(c, onOff(saved, iconStar, iconStarLine)).Size(12, 12).TextColor(onOff(saved, starColor, pal.muted))
			})
			filed := saved && a.hub.InFolder(it)
			folder := ui.Box(c.Key("hub-bookmark-folder:" + it.Key())).Absolute().Top(6).Right(starRight + 22).
				Width(20).Height(20).Radius(10).Center().Cursor(ui.CursorPointer).
				Label(tl("选择本地收藏夹 " + title)).
				Opacity(onOff(filed || hovered, float32(1), 0))
			if folder.Hovered() {
				folder.Background(pal.tabHoverBg)
			}
			folder.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					a.openBookmarkPicker(it, nil)
					return true
				}
				return false
			})
			folder.Children(func() {
				ui.Icon(c, iconFolder).Size(12, 12).TextColor(onOff(filed, starColor, pal.muted))
			})
		}
		if onForget != nil {
			qTerm := strings.TrimSpace(it.Author)
			if qTerm == "" {
				qTerm = strings.TrimSpace(it.Title)
			}
			if qTerm != "" && a.hubUI.mode != hubPanelBookmarks {
				sBtn := ui.Box(c.Key("hub-find-similar:" + it.Key())).Absolute().Top(8).Right(36).
					Width(24).Height(24).Radius(12).Center().Cursor(ui.CursorPointer).
					Label(tl("全站搜索 " + qTerm)).Opacity(onOff(hovered, float32(1), 0))
				if sBtn.Hovered() {
					sBtn.Background(pal.accent.Alpha(0.18))
				}
				sBtn.HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
						a.openHubSearch(qTerm)
						return true
					}
					return false
				})
				sBtn.Children(func() {
					ui.Icon(c, iconSearch).Size(11, 11).TextColor(onOff(sBtn.Hovered(), pal.accent, pal.muted))
				})
			}
			forget := "删除 " + title
			if a.hubUI.mode == hubPanelBookmarks && a.hubUI.bookmarkFolder != "" {
				forget = "移出收藏夹 " + title
			}
			x := ui.Box(c.Key("hub-forget-item:" + it.Key())).Absolute().Top(8).Right(8).
				Width(24).Height(24).Radius(12).Center().Cursor(ui.CursorPointer).
				Label(tl(forget)).Opacity(onOff(hovered, float32(1), 0))
			if x.Hovered() {
				x.Background(pal.accent.Alpha(0.18)).Border(1, pal.accent.Alpha(0.40))
			} else {
				x.Background(pal.pillBg).Border(1, pal.hairline)
			}
			x.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					onForget(it)
					return true
				}
				return false
			})
			x.Children(func() { ui.Icon(c, iconClose).Size(10, 10).TextColor(onOff(x.Hovered(), pal.accent, pal.muted)) })
		}
	})
}

func (a *app) hubThumb(c *ui.Context, it hub.Item, hovered bool) {
	srcColor := a.hubSourceColor(it.Source)
	bdCol := ui.RGBA(255, 255, 255, onOff(pal.dark, float32(0.10), 0.08))
	if hovered {
		bdCol = srcColor.Alpha(0.55)
	}
	ui.Box(c.Key("thumb")).Width(hubThumbW).Height(hubThumbH).Shrink(0).Radius(10).Clip().
		Background(pal.well).Border(1, bdCol).Children(func() {
		if bmp := a.hubCover(it.Source, it.Cover, coverEdge); bmp != nil {
			if a.hubPortrait(it.Source) {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Blur(12).Opacity(0.6)
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Contain).Transition(coverFadeFor(bmp))
			} else {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFadeFor(bmp))
			}
		}
		// Tactile center play badge fades in smoothly on card hover.
		ui.Box(c.Key("thumb-play")).Absolute().Left((hubThumbW-32)/2).Top((hubThumbH-32)/2).Size(32, 32).Radius(16).
			Background(srcColor.Alpha(0.92)).Border(1, ui.RGBA(255, 255, 255, 0.34)).
			Shadow(0, 6, 16, -2, srcColor.Alpha(0.55)).Center().
			AnimatePose(ui.Pose{Scale: onOff(hovered, float32(1), 0.72), Fade: onOff(hovered, float32(0), 1)}, springTactile).
			Children(func() { ui.Icon(c, iconPlay).Size(12, 12).TextColor(white) })
		if it.Source != hub.Fanqie {
			if it.Live {
				liveBadge(c)
			} else if it.Duration > 0 {
				ui.Row(c).Absolute().Bottom(7).Right(6).Height(18).PaddingX(6).Radius(6).
					AlignItems(ui.Center).Background(ui.RGBA(8, 10, 16, 0.74)).
					Border(1, ui.RGBA(255, 255, 255, 0.14)).Children(func() {
					ui.Text(c, tl(clock(it.Duration))).FontSize(10).FontWeight(600).TextColor(ui.RGBA(255, 255, 255, 0.94))
				})
			}
			if it.Progress > 0 && it.Duration > 0 && !it.Live {
				frac := min(1, float32(it.Progress)/float32(it.Duration))
				ui.Box(c).Absolute().Left(0).Right(0).Bottom(0).Height(3.5).Background(ui.RGBA(0, 0, 0, 0.48)).Children(func() {
					ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).Width(hubThumbW * frac).
						Gradient(srcColor.Mix(ui.RGB(255, 255, 255), 0.18), srcColor, 90)
				})
			}
		}
	})
}

func hubItemTitle(it hub.Item) string {
	title := strings.TrimSpace(it.Title)
	if title == "" && it.Author != "" {
		title = "@" + it.Author
	}
	if title == "" {
		title = it.ID
	}
	return title
}

// hubItemSub is the line under the title: the author, and the episode of a
// series.
func hubItemSub(it hub.Item) string {
	var parts []string
	author, episode := hubItemEpisode(it)
	if author != "" && author != strings.TrimSpace(it.Title) {
		parts = append(parts, author)
	}
	if episode != "" {
		parts = append(parts, episode)
	} else if it.Episode > 0 && it.ContentKind != "movie" {
		if it.Source == hub.Fanqie || it.Source == hub.Weread {
			parts = append(parts, fmt.Sprintf("第 %d 章", it.Episode))
		} else {
			parts = append(parts, fmt.Sprintf("第 %d 集", it.Episode))
		}
	}
	return strings.Join(parts, " · ")
}

// hubItemEpisode is an entry's author and, when its season is known, its
// episode: Episode alone counts from 1 in every season. Earlier versions kept
// that episode in Author.
func hubItemEpisode(it hub.Item) (author, episode string) {
	author = strings.TrimSpace(it.Author)
	if e, ok := plugin.ParseEpisodeRef(author); ok && e.Season != plugin.NoSeason {
		author, episode = "", e.String()
	}
	if e, ok := plugin.ParseEpisodeRef(it.EpisodeTitle); ok && e.Season != plugin.NoSeason {
		episode = e.String()
	}
	return author, episode
}

// hubProgressText says how far an entry was watched, as B站's history does.
func hubProgressText(it hub.Item) string {
	if it.Source == hub.Fanqie {
		return ""
	}
	switch {
	case it.Live:
		return "直播"
	case it.Progress <= 0:
		return ""
	case it.Finished():
		return "已看完"
	case it.Duration > 0:
		return "看到 " + clock(it.Progress) + " / " + clock(it.Duration)
	}
	return "看到 " + clock(it.Progress)
}
