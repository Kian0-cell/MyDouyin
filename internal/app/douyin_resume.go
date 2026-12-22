package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"douyin/internal/hub"

	"github.com/egoist/mygo/ui"
)

const (
	douyinCheckpointInterval = 15 * time.Second
	douyinResumeNoticeTTL    = 6 * time.Second
)

type douyinResumeNotice struct {
	slot  *slot
	at    time.Duration
	until time.Time
}

// checkpointDouyinSlot persists the playback progress of a Douyin/TikTok VOD
// slot into the cross-mode watch history (hub.Log) so users can see exact
// progress in 观看记录, filter 未看完, and resume right where they left off.
func (a *app) checkpointDouyinSlot(s *slot, force bool) {
	if a.hub == nil || a.hub.Paused() || s == nil || s.v.ID == "" || s.v.Live != nil || s.v.IsAlbum() || isLocalVideo(s.v) {
		return
	}
	pos := s.lastAt
	if cur := s.at(); cur > pos {
		pos = cur
	}
	dur := slotDuration(s)
	if pos < watchedAfter {
		return
	}
	if !force && s.lastHubPos > 0 && (pos-s.lastHubPos).Abs() < douyinCheckpointInterval {
		return
	}
	s.lastHubPos = pos
	a.recordItem(hub.Item{
		Source:   a.shortVideoSource(),
		ID:       s.v.ID,
		Title:    s.v.Desc,
		Author:   s.v.Author,
		UID:      s.v.AuthorUID,
		Cover:    s.v.Cover,
		Duration: dur,
		Progress: pos,
	})
}

// checkpointActiveDouyin flushes the currently visible Douyin/TikTok slot's
// playback position into hub.Log.
func (a *app) checkpointActiveDouyin(force bool) {
	if !a.isShortVideo() {
		return
	}
	if s := a.shownVideo(); s != nil {
		a.checkpointDouyinSlot(s, force)
	}
}

func (a *app) triggerDouyinResumeNotice(s *slot, at time.Duration) {
	if s == nil || at < 3*time.Second {
		return
	}
	a.resumeNotice = &douyinResumeNotice{
		slot:  s,
		at:    at,
		until: a.clockNow().Add(douyinResumeNoticeTTL),
	}
}

// drawDouyinResumeNotice renders a non-intrusive floating pill at the bottom-left
// above the control bar when a video resumes from saved history progress, with a
// one-click "从头播放" button.
func (a *app) drawDouyinResumeNotice(c *ui.Context, p *page) {
	n := a.resumeNotice
	if n == nil || !a.isShortVideo() || p == nil || p.idx >= len(p.list) || p.list[p.idx] != n.slot {
		return
	}
	left := n.until.Sub(a.clockNow())
	if left <= 0 {
		a.resumeNotice = nil
		return
	}
	c.After(left)
	ui.Box(c.Key("dy-resume-banner")).Absolute().Left(18).Bottom(108).ZIndex(23).Children(func() {
		applyLiquidGlassChrome(ui.Row(c).Height(34).Padding(0, 6, 0, 12).Gap(8).Radius(17).AlignItems(ui.Center)).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(pal.accent)
			ui.Text(c, tl("已从 "+formatResumeClock(n.at)+" 续播")).FontSize(12).FontWeight(600).TextColor(pal.text).SingleLine()
			restartBtn := ui.ButtonBase(c.Key("dy-resume-restart")).Height(24).PaddingX(9).Radius(12).Center().
				FocusRing(false).Background(pal.accent.Alpha(0.18)).Border(1, pal.accent.Alpha(0.45)).Label(tl("从头播放"))
			restartBtn.Children(func() {
				ui.Text(c, tl("从头播放")).FontSize(11.5).FontWeight(700).TextColor(pal.accent).SingleLine()
			})
			if restartBtn.Clicked() {
				a.resumeNotice = nil
				a.seek(n.slot, 0)
				n.slot.lastAt = 0
				n.slot.lastHubPos = 0
			}
			if iconButton(c.Key("dy-resume-close"), iconClose, 10, pal.muted, "关闭续播提示").Clicked() {
				a.resumeNotice = nil
			}
		})
	})
}

func formatResumeClock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int(d.Seconds())
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

type hubWatchStats struct {
	TotalCount      int
	TodayCount      int
	UnfinishedCount int
	TotalWatchedDur time.Duration
}

func computeHubWatchStats(items []hub.Item, filter hub.Source, now time.Time) hubWatchStats {
	var st hubWatchStats
	y, m, d := now.Date()
	todayStart := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	for _, it := range items {
		if filter != "" && it.Source != filter {
			continue
		}
		st.TotalCount++
		if !it.WatchedAt.IsZero() && !it.WatchedAt.Before(todayStart) {
			st.TodayCount++
		}
		if it.Unfinished() {
			st.UnfinishedCount++
		}
		if it.Progress > 0 {
			st.TotalWatchedDur += it.Progress
		} else if it.Duration > 0 && !it.Live {
			st.TotalWatchedDur += it.Duration
		}
	}
	return st
}

func formatTotalWatchDur(d time.Duration) string {
	mins := int(d.Minutes())
	if mins < 1 {
		return "< 1 分钟"
	}
	if mins < 60 {
		return fmt.Sprintf("%d 分钟", mins)
	}
	h := mins / 60
	rm := mins % 60
	if rm == 0 {
		return fmt.Sprintf("%d 小时", h)
	}
	return fmt.Sprintf("%d 小时 %d 分", h, rm)
}

type watchedAuthorStat struct {
	Name  string
	Count int
}

// topWatchedAuthors returns up to limit most frequently watched creators in items
// (respecting the active source filter) for one-click history filtering.
func topWatchedAuthors(items []hub.Item, filter hub.Source, limit int) []watchedAuthorStat {
	if limit <= 0 || len(items) == 0 {
		return nil
	}
	counts := make(map[string]int, 16)
	order := make([]string, 0, 16)
	for _, it := range items {
		if filter != "" && it.Source != filter {
			continue
		}
		name := strings.TrimSpace(it.Author)
		if name == "" {
			continue
		}
		if _, ok := counts[name]; !ok {
			order = append(order, name)
		}
		counts[name]++
	}
	out := make([]watchedAuthorStat, 0, len(order))
	for _, name := range order {
		if counts[name] >= 2 {
			out = append(out, watchedAuthorStat{Name: name, Count: counts[name]})
		}
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].Count > out[i].Count {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// exportHubHistoryMarkdown writes the currently filtered watch history to a
// Markdown file alongside the user's downloads/settings folder and shows a toast.
func (a *app) exportHubHistoryMarkdown() {
	u := &a.hubUI
	if len(u.items) == 0 {
		a.toast = "暂无观看记录可导出"
		return
	}
	dir := ""
	if a.settingsFile != "" {
		dir = filepath.Dir(a.settingsFile)
	}
	if home, err := os.UserHomeDir(); err == nil {
		dl := filepath.Join(home, "Downloads")
		if st, err := os.Stat(dl); err == nil && st.IsDir() {
			dir = dl
		}
	}
	if dir == "" {
		dir = os.TempDir()
	}
	name := fmt.Sprintf("XoDouyin-观看记录-%s.md", time.Now().Format("20060102-150405"))
	path := filepath.Join(dir, name)

	var sb strings.Builder
	sb.WriteString("# XoDouyin 观看历史记录\n\n")
	sb.WriteString(fmt.Sprintf("- 导出时间：%s\n", time.Now().Format("2006-01-02 15:04:05")))
	count := 0
	for _, it := range u.items {
		if u.filter != "" && it.Source != u.filter {
			continue
		}
		if u.unfinished && !it.Unfinished() {
			continue
		}
		if u.longOnly && it.Duration < 3*time.Minute {
			continue
		}
		count++
	}
	sb.WriteString(fmt.Sprintf("- 记录条数：%d\n\n", count))
	sb.WriteString("| 平台 | 标题 | 作者 | 进度 | 观看时间 |\n")
	sb.WriteString("| --- | --- | --- | --- | --- |\n")
	for _, it := range u.items {
		if u.filter != "" && it.Source != u.filter {
			continue
		}
		if u.unfinished && !it.Unfinished() {
			continue
		}
		if u.longOnly && it.Duration < 3*time.Minute {
			continue
		}
		title := strings.ReplaceAll(hubItemTitle(it), "|", "｜")
		author := strings.ReplaceAll(it.Author, "|", "｜")
		if author == "" {
			author = "-"
		}
		prog := hubProgressText(it)
		if prog == "" {
			prog = "-"
		}
		when := "-"
		if !it.WatchedAt.IsZero() {
			when = it.WatchedAt.Format("2006-01-02 15:04")
		}
		sb.WriteString(fmt.Sprintf("| %s | %s | %s | %s | %s |\n", a.hubSourceLabel(it.Source), title, author, prog, when))
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		a.toast = "导出失败：" + err.Error()
		return
	}
	a.toast = fmt.Sprintf("已导出 %d 条观看记录到 %s", count, name)
}
