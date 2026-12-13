package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	mygonetproxy "github.com/egoist/mygo/netproxy"
	"github.com/egoist/mygo/ui"

	"douyin/internal/hub"
	"douyin/internal/netproxy"
)

// MyDouyin updates itself with MyGo's signed updates: mygo build signs each
// release's archive and manifest with the key whose public half mygo.json
// holds, and they go up with the GitHub release. The app reads the latest
// release's manifest at launch and every few hours, unless the settings
// turn that off, and when asked there; a newer version shows as a compact pill
// in the top-right bar, and clicking it opens the release notes and install
// dialog. A build of go build, which has no key, never checks.
//
// Installing leaves the running app as it is: the new version runs once the
// app relaunches. So the download goes on behind the video once the dialog
// is closed, and the app relaunches only when asked, opening what was
// playing again where it was (#131).

// updateEvery is how often the app checks again while it runs.
const updateEvery = 6 * time.Hour

// release is a newer version, its notes, and how to install it.
type release struct {
	Version string
	Notes   string
	URL     string // GitHub Releases page when unsigned build opens download in browser
	install func(ctx context.Context, progress func(done, total int64)) error
}

// updates is where updating is at, on the main thread like the rest of app.
type updates struct {
	check            func(context.Context) (*release, error) // nil while the build cannot update; a nil release when up to date
	auto             bool                                    // checking by itself (the settings)
	checking         bool
	latest           bool   // the last check found nothing newer
	checkErr         string // why the last check asked for in the settings failed
	found            *release
	dialogOpen       bool // the release notes & install dialog is open
	dismissed        bool // user clicked 稍后再说 for the current found version
	busy             bool // downloading and installing found
	ready            bool // found is installed, and runs once the app relaunches
	progress         float64
	err              string // why installing failed
	changelogOpen    bool   // historical changelog viewer open inside Settings (#474)
	changelogQuery   string
	changelogBox     ui.Handle
	changelogVersion string
}

const forkLatestReleaseAPI = "https://api.github.com/repos/Kian0-cell/MyDouyin/releases/latest"

// watchUpdates checks for a newer version now and every updateEvery. Signed
// builds use mygo.Updater; unsigned builds (e.g. GitHub Actions artifacts)
// fall back to checking Kian0-cell/MyDouyin's GitHub Releases API.
func (a *app) watchUpdates() {
	cleanupOldExecutable()
	if strings.Contains(appVersion(), "-dev") {
		return
	}
	client := &http.Client{Transport: netproxy.WithReleaseMirror(mygonetproxy.Transport().Clone())}
	if mygo.Updater.Enabled() {
		mygo.Updater.SetHTTPClient(client)
		a.upd.check = func(ctx context.Context) (*release, error) {
			u, err := mygo.Updater.Check(ctx)
			if err != nil || u == nil {
				return nil, err
			}
			return &release{Version: u.Version, Notes: strings.TrimSpace(u.Notes), install: u.Install}, nil
		}
	} else {
		a.upd.check = func(ctx context.Context) (*release, error) {
			return checkGitHubLatestRelease(ctx, client, forkLatestReleaseAPI, mygo.App.Version())
		}
	}
	go func() {
		for {
			a.post(func() {
				if a.upd.auto {
					a.checkUpdate(false)
				}
			})
			time.Sleep(updateEvery)
		}
	}()
}

func checkGitHubLatestRelease(ctx context.Context, client *http.Client, apiURL, currentVer string) (*release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "MyDouyin-Fork-Updater")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var payload struct {
		TagName     string `json:"tag_name"`
		Body        string `json:"body"`
		HTMLURL     string `json:"html_url"`
		PublishedAt string `json:"published_at"`
		Assets      []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
			Size               int64  `json:"size"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	latest := strings.TrimPrefix(strings.TrimSpace(payload.TagName), "v")
	if latest == "" || compareSemver(latest, strings.TrimPrefix(strings.TrimSpace(currentVer), "v")) <= 0 {
		return nil, nil
	}
	rel := &release{
		Version: latest,
		Notes:   strings.TrimSpace(payload.Body),
		URL:     strings.TrimSpace(payload.HTMLURL),
	}
	if runtime.GOOS == "windows" {
		var exeURL, setupURL, setupName string
		var exeSize, setupSize int64
		archSuffix := "-" + runtime.GOARCH + ".exe"
		for _, asset := range payload.Assets {
			if asset.BrowserDownloadURL == "" {
				continue
			}
			nameLower := strings.ToLower(asset.Name)
			switch {
			case nameLower == "xodouyin.exe":
				exeURL, exeSize = asset.BrowserDownloadURL, asset.Size
			case nameLower == "mydouyin.exe" && exeURL == "":
				exeURL, exeSize = asset.BrowserDownloadURL, asset.Size
			case (strings.HasPrefix(nameLower, "xodouyin-setup-") || strings.HasPrefix(nameLower, "mydouyin-setup-")) && strings.HasSuffix(nameLower, ".exe"):
				if setupURL == "" || strings.HasSuffix(nameLower, archSuffix) || strings.HasPrefix(nameLower, "xodouyin-setup-") {
					setupURL, setupName, setupSize = asset.BrowserDownloadURL, asset.Name, asset.Size
				}
			}
		}
		if exeURL == "" && setupURL == "" {
			if pub, err := time.Parse(time.RFC3339, strings.TrimSpace(payload.PublishedAt)); err == nil && time.Since(pub) < 20*time.Minute {
				// Release was just created (e.g. iOS job finished first); wait for Windows assets before prompting.
				return nil, nil
			}
		}
		if exeURL != "" || setupURL != "" {
			dlClient := &http.Client{Transport: client.Transport}
			rel.install = func(ctx context.Context, progress func(done, total int64)) error {
				exe, err := os.Executable()
				if err != nil {
					return err
				}
				if resolved, err := filepath.EvalSymlinks(exe); err == nil {
					exe = resolved
				}
				if exeURL != "" && canWriteDir(filepath.Dir(exe)) {
					return downloadAndReplaceFile(ctx, dlClient, exeURL, exeSize, exe, progress)
				}
				if setupURL != "" {
					return downloadAndRunInstaller(ctx, dlClient, setupURL, setupName, setupSize, progress)
				}
				return downloadAndReplaceFile(ctx, dlClient, exeURL, exeSize, exe, progress)
			}
		}
	}
	return rel, nil
}

func canWriteDir(dir string) bool {
	f, err := os.CreateTemp(dir, ".mydouyin-write-check-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func downloadAndRunInstaller(ctx context.Context, client *http.Client, url, name string, expectedSize int64, progress func(done, total int64)) error {
	if name == "" {
		name = "mydouyin-setup.exe"
	}
	dst := filepath.Join(os.TempDir(), name)
	if err := downloadToFile(ctx, client, url, expectedSize, dst, progress); err != nil {
		return err
	}
	return exec.Command(dst).Start()
}

func downloadToFile(ctx context.Context, client *http.Client, url string, expectedSize int64, dst string, progress func(done, total int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "MyDouyin-Fork-Updater")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	total := resp.ContentLength
	if total <= 0 {
		total = expectedSize
	}
	_ = os.Remove(dst)
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		_ = f.Close()
		if cleanup {
			_ = os.Remove(dst)
		}
	}()
	buf := make([]byte, 64<<10)
	var done int64
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			done += int64(n)
			if progress != nil {
				progress(done, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	if progress != nil && total > 0 {
		progress(total, total)
	}
	cleanup = false
	return nil
}

func cleanupOldExecutable() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	_ = os.Remove(exe + ".old")
}

func downloadAndReplaceFile(ctx context.Context, client *http.Client, url string, expectedSize int64, targetPath string, progress func(done, total int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "MyDouyin-Fork-Updater")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	total := resp.ContentLength
	if total <= 0 {
		total = expectedSize
	}

	tmpPath := targetPath + ".new"
	_ = os.Remove(tmpPath)
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	cleanupTmp := true
	defer func() {
		_ = f.Close()
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	buf := make([]byte, 64<<10)
	var done int64
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			done += int64(n)
			if progress != nil {
				progress(done, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	if progress != nil && total > 0 {
		progress(total, total)
	}

	oldPath := targetPath + ".old"
	_ = os.Remove(oldPath)
	if err := os.Rename(targetPath, oldPath); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Rename(oldPath, targetPath)
		return err
	}
	cleanupTmp = false
	return nil
}

func compareSemver(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(pa), len(pb)); i++ {
		var va, vb int
		if i < len(pa) {
			va, _ = strconv.Atoi(strings.SplitN(pa[i], "-", 2)[0])
		}
		if i < len(pb) {
			vb, _ = strconv.Atoi(strings.SplitN(pb[i], "-", 2)[0])
		}
		if va != vb {
			if va > vb {
				return 1
			}
			return -1
		}
	}
	return 0
}

// checkUpdate asks whether there is a newer version. manual is the settings
// asking, which are told why it failed; the app's own check is quiet, the
// next one comes in updateEvery.
func (a *app) checkUpdate(manual bool) {
	u := &a.upd
	if u.check == nil || u.busy || u.ready || u.checking {
		return
	}
	check := u.check
	u.checking, u.checkErr = true, ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		r, err := check(ctx)
		a.post(func() {
			u.checking = false
			switch {
			case err != nil:
				if manual {
					u.checkErr = "检查失败：" + err.Error()
				}
			case r == nil:
				u.latest = true
			case !u.busy:
				prev := ""
				if u.found != nil {
					prev = u.found.Version
				}
				u.found, u.err, u.latest = r, "", false
				if manual || r.Version != prev {
					u.dismissed = false
				}
			}
		})
	}()
}

// percent is a share from 0 to 1 as people read it.
func percent(f float64) string { return fmt.Sprintf("%d%%", int(f*100)) }

// installUpdate downloads the version found, checks it and puts it in place,
// then starts it.
func (a *app) installUpdate() {
	u := &a.upd
	r := u.found
	if r == nil || u.busy {
		return
	}
	u.busy, u.progress, u.err, u.dismissed = true, 0, "", false
	go func() {
		// No deadline over the whole install: on a slow network a download
		// that keeps arriving may take longer than any fixed one (#286).
		// mygo gives up on headers that do not come and on a body that stops.
		shown := -1
		err := r.install(context.Background(), func(done, total int64) {
			if total <= 0 {
				return
			}
			if pct := int(done * 100 / total); pct != shown { // a frame a percent, not a chunk
				shown = pct
				a.post(func() { u.progress = float64(pct) / 100 })
			}
		})
		a.post(func() {
			u.busy = false
			if err != nil {
				u.err = "更新没装上：" + err.Error()
				return
			}
			u.ready = true
			if u.dialogOpen { // waited for in the dialog
				a.relaunchUpdated()
				return
			}
			a.toast = "v" + r.Version + " 已下载好，点右上角「重启更新」完成更新"
		})
	}()
}

// resumeFlag is the argument that has a relaunched app open an item of the
// hub's timeline, by its Key, at where it stopped.
const resumeFlag = "--resume="

// relaunchApp starts the updated build; tests may replace it to observe
// pre-relaunch flushing without spawning a subprocess.
var relaunchApp = mygo.App.Relaunch

// relaunchUpdated starts the installed update, which opens the video the
// window plays again. Flush pending debounced settings before relaunching so
// a quick exit or stopGrace timeout cannot drop recent changes (#504).
func (a *app) relaunchUpdated() {
	if err := a.flushSettings(); err != nil {
		log.Printf("settings: flush before relaunch: %v", err)
	}
	relaunchApp(a.resumeArgs(os.Args[1:])...)
}

// resumeArgs are the arguments args become for a relaunch: with resumeFlag
// naming the video the window plays, a long video's player, whose position
// the hub keeps. A short-video feed or a live room comes back as its mode only.
func (a *app) resumeArgs(args []string) []string {
	args = slices.DeleteFunc(slices.Clone(args), func(s string) bool { return strings.HasPrefix(s, resumeFlag) })
	if !a.isShortVideo() && a.showsPlayer() && !a.biliLivePlaying() && !a.tvLivePlaying() {
		a.hubCheckpointActive()
		if it := a.hubLast; it.ID != "" && !it.Live && it.Source == a.currentHubSource() {
			args = append(args, resumeFlag+it.Key())
		}
	}
	if a.hub != nil {
		_ = a.hub.Flush()
	}
	return args
}

// resumeLaunch opens the item that args name with resumeFlag, as a relaunch
// for an update passes it, where the hub's timeline has it.
func (a *app) resumeLaunch(args []string) {
	for _, arg := range args {
		key, ok := strings.CutPrefix(arg, resumeFlag)
		src, id, ok2 := strings.Cut(key, ":")
		if !ok || !ok2 || a.hub == nil {
			continue
		}
		if it, found := a.hub.Get(hub.Source(src), id); found {
			a.hubOpenItem(it)
		}
		return
	}
}

func (a *app) showUpdatePill() bool {
	u := &a.upd
	return u.found != nil && (!u.dismissed || u.busy || u.ready || u.err != "")
}

// updatePill sits in the top-right title bar when a newer version is available
// so it never overlaps the video player or its bottom controls.
func (a *app) updatePill(c *ui.Context) {
	if !a.showUpdatePill() {
		return
	}
	u := &a.upd
	w, _ := c.Size()
	compact := w > 0 && w < 1200
	text := "新版本 v" + u.found.Version
	if compact {
		text = "新版本"
	}
	switch {
	case u.busy && u.progress < 1:
		text = "下载 " + percent(u.progress)
	case u.busy:
		text = "安装中…"
	case u.ready:
		text = "重启更新"
	case u.err != "":
		text = "更新失败"
	}

	b := ui.ButtonBase(c.Key("update-pill")).Height(32).Padding(0, 11, 0, 9).Gap(6).Radius(16).
		AlignItems(ui.Center).FocusRing(false).Label(tl("有新版本 v" + u.found.Version))
	bg := onOff(b.Hovered() || u.dialogOpen, pal.pillHoverBg, pal.pillBg)
	bd := pal.accent.Alpha(onOff(b.Hovered() || u.dialogOpen, float32(0.75), float32(0.45)))
	b.Background(bg).Border(1, bd).Children(func() {
		ui.Box(c).Size(7, 7).Radius(4).Background(pal.accent)
		ui.Text(c, tl(text)).FontSize(12).FontWeight(600).TextColor(pal.strong).SingleLine()
	})
	if b.Clicked() {
		u.dialogOpen = !u.dialogOpen
	}
}

// updateDialog shows the found release's version, release notes, download
// progress, and install / dismiss controls over the window.
func (a *app) updateDialog(c *ui.Context) {
	u := &a.upd
	if !u.dialogOpen || u.found == nil {
		u.dialogOpen = false
		return
	}
	r := u.found
	ui.DialogBase(c.Key("update-dialog"), &u.dialogOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.45))
		panel.Width(400).Padding(18, 20, 20, 20).Gap(12).Radius(14).Background(pal.popover).
			Border(1, pal.popoverBd).Shadow(0, 10, 30, -6, pal.cardShadow).Label(tl("发现新版本"))

		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(9, 9).Radius(5).Background(pal.accent)
			title := "发现新版本 v" + r.Version
			switch {
			case u.busy && u.progress < 1:
				title = "正在下载 v" + r.Version
			case u.busy:
				title = "正在安装 v" + r.Version
			case u.ready:
				title = "v" + r.Version + " 已下载好"
			}
			ui.Text(c, tl(title)).FontSize(16).FontWeight(700).TextColor(pal.strong).Grow(1)
			if cur := mygo.App.Version(); cur != "" {
				ui.Text(c, tl("当前 v"+cur)).FontSize(11.5).TextColor(pal.faint)
			}
			if iconButton(c.Key("close-update"), iconClose, 16, pal.muted, "关闭更新窗口").Clicked() {
				u.dialogOpen = false
			}
		})

		lines := parseReleaseNotes(r.Notes)
		if len(lines) > 0 {
			ui.Column(c).Gap(6).Padding(10, 12).Radius(10).Background(pal.hover).Children(func() {
				ui.Text(c, tl("更新内容")).FontSize(12).FontWeight(600).TextColor(pal.muted)
				ui.Scroll(c.Key("update-notes")).MaxHeight(180).Gap(6).Children(func() {
					for i, line := range lines {
						ui.Row(c.Key(i)).Gap(8).AlignItems(ui.Start).Children(func() {
							ui.Box(c).Size(5, 5).Radius(3).Background(pal.accent).Margin(6, 0, 0, 0)
							ui.Text(c, tl(line)).FontSize(12.5).TextColor(pal.text).Grow(1).Shrink(1).MinWidth(0)
						})
					}
				})
			})
		} else {
			ui.Text(c, tl("包含最新功能改进与问题修复，点击下方按钮下载并重启应用。")).FontSize(13).TextColor(pal.muted)
		}

		if u.ready {
			ui.Text(c, tl("重启后生效，正在播的长视频会从当前位置接着播；不重启就在下次打开时生效。")).FontSize(12).TextColor(pal.muted)
		} else if u.busy {
			ui.Column(c).Gap(6).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					status := "正在下载更新，可以放到后台继续看视频"
					right := percent(u.progress)
					if u.progress >= 1 {
						status = "正在安装更新"
						right = ""
					}
					ui.Text(c, tl(status)).FontSize(12).TextColor(pal.muted).Grow(1)
					if right != "" {
						ui.Text(c, tl(right)).FontSize(12).FontWeight(600).TextColor(pal.strong)
					}
				})
				const trackW = float32(360)
				fillW := max(float32(0), min(trackW, trackW*float32(u.progress)))
				ui.Box(c).Width(trackW).Height(6).Radius(3).Clip().Background(pal.hover).Children(func() {
					if fillW > 0 {
						ui.Box(c).Width(fillW).Height(6).Radius(3).Background(pal.accent)
					}
				})
			})
		} else if u.err != "" {
			ui.Text(c, tl(u.err)).FontSize(12).TextColor(pal.accent).MaxLines(3)
		}

		ui.Row(c).Gap(8).Justify(ui.End).AlignItems(ui.Center).Margin(4, 0, 0, 0).Children(func() {
			if len(embeddedChangelogReleases()) > 0 {
				histBtn := ui.ButtonBase(c.Key("update-changelog")).Height(32).PaddingX(10).Radius(8).Center().FocusRing(false).Label(tl("历史更新日志"))
				histBtn.Background(onOff(histBtn.Hovered(), pal.hover, ui.Color{})).Children(func() {
					ui.Text(c, tl("历史日志")).FontSize(12.5).TextColor(pal.muted)
				})
				if histBtn.Clicked() {
					a.openChangelog()
				}
				ui.Spacer(c)
			}
			// The second button: put off, or sent behind the video while it downloads.
			laterText := "稍后再说"
			switch {
			case u.busy:
				laterText = "后台下载"
			case u.ready:
				laterText = "稍后重启"
			}
			later := ui.ButtonBase(c.Key("update-later")).Height(32).PaddingX(14).Radius(8).Center().FocusRing(false).Label(tl(laterText))
			later.Background(onOff(later.Hovered(), pal.hover, ui.Color{})).Children(func() {
				ui.Text(c, tl(laterText)).FontSize(13).TextColor(pal.muted)
			})
			if later.Clicked() {
				u.dialogOpen = false
				u.dismissed = !u.busy && !u.ready
			}
			btnText := "更新并重启"
			switch {
			case r.install == nil && r.URL != "":
				btnText = "前往下载"
			case u.busy && u.progress < 1:
				btnText = "下载中…"
			case u.busy:
				btnText = "安装中…"
			case u.ready:
				btnText = "立即重启"
			case u.err != "":
				btnText = "重试更新"
			}
			primary := ui.ButtonBase(c.Key("update-install")).Height(32).PaddingX(16).Radius(8).Center().FocusRing(false).
				Label(tl(btnText)).Disabled(u.busy)
			primary.Background(onOff(u.busy, pal.hover, onOff(primary.Hovered(), pal.accent.Alpha(0.9), pal.accent))).Children(func() {
				ui.Text(c, tl(btnText)).FontSize(13).FontWeight(600).TextColor(onOff(u.busy, pal.faint, white))
			})
			if primary.Clicked() {
				switch {
				case r.install == nil && r.URL != "":
					c.OpenURL(r.URL)
					u.dialogOpen = false
				case u.ready:
					a.relaunchUpdated()
				default:
					a.installUpdate()
				}
			}
		})
	})
}

func parseReleaseNotes(raw string) []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		s = strings.TrimLeft(s, "-*• ")
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}
