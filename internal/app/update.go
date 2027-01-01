package app

import (
	"context"
	"encoding/json"
	"errors"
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
	"douyin/internal/media"
	"douyin/internal/netproxy"
	"douyin/internal/xo"
	"net/url"
	"sync"
	"sync/atomic"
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
// playing again where it was (#131). With 自动下载更新 on, a found version
// downloads that way by itself, leaving only 重启更新 to click (#1015).

// updateEvery is how often the app checks again while it runs.
// updateStaleAfter is how long a cached update check stays fresh before
// reopening the update dialog triggers a background refresh.
const (
	updateEvery      = 6 * time.Hour
	updateStaleAfter = 2 * time.Minute
)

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
	autoDownload     bool                                    // downloading a found version by itself (the settings, #1015)
	autoTried        string                                  // the version a download by itself was started for, once
	checking         bool
	latest           bool   // the last check found nothing newer
	checkErr         string // why the last check asked for in the settings failed
	found            *release
	checkedAt        time.Time
	dialogOpen       bool // the release notes & install dialog is open
	dismissed        bool // user clicked 稍后再说 for the current found version
	busy             bool // downloading and installing found
	ready            bool // found is installed, and runs once the app relaunches
	progress         float64
	speedBps         float64 // live download speed in bytes/sec for UI display
	source           string  // selected release mirror source host
	err              string  // why installing failed
	changelogOpen    bool   // historical changelog viewer open inside Settings (#474)
	changelogQuery   string
	changelogBox     ui.Handle
	changelogVersion string
}

const (
	forkLatestReleaseAPI = "https://api.github.com/repos/Kian0-cell/MyDouyin/releases/latest"
	sponsorURL           = "https://github.com/Kian0-cell/MyDouyin"
)

func (a *app) setReleaseSource(host string) {
	netproxy.SetReleaseSource(host)
	a.upd.source = netproxy.ReleaseSource()
}

func releaseSourceLabel(host string) string {
	switch host {
	case "":
		return "自动"
	case "github.com":
		return "GitHub 直连"
	}
	return host
}

func installerName(goos, arch, version string) string {
	switch {
	case version == "":
		return ""
	case goos == "windows":
		return "xodouyin-setup-" + version + "-" + arch + ".exe"
	case goos == "darwin":
		return "xodouyin-" + version + "-" + arch + ".dmg"
	case goos == "linux" && arch == "amd64":
		return "xodouyin_" + version + "_amd64.deb"
	}
	return ""
}

func (a *app) manualUpdateButtons(c *ui.Context) {
	ui.Row(c.Key("manual-update")).Gap(8).AlignItems(ui.Center).Children(func() {
		if ui.Button(c.Key("open-page"), tl("打开下载页")).Clicked() {
			a.openInBrowser("https://github.com/Kian0-cell/MyDouyin/releases/latest")
		}
		if a.upd.found != nil && a.upd.found.Version != "" {
			if ui.Button(c.Key("copy-link"), tl("复制镜像链接")).Clicked() {
				tag := "v" + strings.TrimPrefix(a.upd.found.Version, "v")
				if r2Base := netproxy.DefaultR2ReleaseBase(); r2Base != "" {
					writeClipboardText(r2Base + "/releases/" + url.PathEscape(tag) + "/XoDouyin.exe")
				} else if ok, _, edgeDL := media.EdgeReleaseEndpoints(tag, "XoDouyin.exe"); ok && edgeDL != "" {
					writeClipboardText(edgeDL)
				} else {
					writeClipboardText("https://github.com/Kian0-cell/MyDouyin/releases/download/" + tag + "/XoDouyin.exe")
				}
				a.toast = "已复制 R2 极速下载链接，可粘贴到浏览器下载"
			}
		}
	})
}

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

type githubReleasePayload struct {
	TagName     string `json:"tag_name"`
	Body        string `json:"body"`
	HTMLURL     string `json:"html_url"`
	PublishedAt string `json:"published_at"`
	Assets      []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		R2URL              string `json:"r2_url"`
		R2VersionedURL     string `json:"r2_versioned_url"`
		Size               int64  `json:"size"`
	} `json:"assets"`
}

func fetchGitHubReleasePayload(ctx context.Context, client *http.Client, endpoint string, isEdge bool) (*githubReleasePayload, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "XoDouyin-Updater")
	if isEdge {
		media.AttachEdgeToken(req)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, resp.StatusCode, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var payload githubReleasePayload
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, resp.StatusCode, err
	}
	return &payload, resp.StatusCode, nil
}

func checkGitHubLatestRelease(ctx context.Context, client *http.Client, apiURL, currentVer string) (*release, error) {
	var payload *githubReleasePayload
	var err error
	var status int

	if apiURL == forkLatestReleaseAPI {
		// Race Cloudflare R2 (xo.976896.xyz/mydouyin/release-latest.json),
		// Edge Turbo /gh/latest, and api.github.com so Mainland & global users
		// get instant release discovery without GitHub API rate limits.
		type checkRes struct {
			p      *githubReleasePayload
			status int
			err    error
		}
		raceCtx, cancelRace := context.WithCancel(ctx)
		defer cancelRace()
		r2Latest := netproxy.DefaultR2ReleaseBase() + "/release-latest.json"
		enabledEdge, edgeLatest, _ := media.EdgeReleaseEndpoints("", "")
		useProxyEdge := client != nil && client != media.EdgeHTTPClient()

		racers := 2 // R2 direct + GitHub API
		if enabledEdge && edgeLatest != "" {
			racers++
			if useProxyEdge {
				racers++
			}
		}
		ch := make(chan checkRes, racers)
		go func() {
			rCtx, rCancel := context.WithTimeout(raceCtx, 4500*time.Millisecond)
			defer rCancel()
			p, st, e := fetchGitHubReleasePayload(rCtx, directMirrorHTTP2Client, r2Latest, false)
			ch <- checkRes{p, st, e}
		}()
		if enabledEdge && edgeLatest != "" {
			go func() {
				eCtx, eCancel := context.WithTimeout(raceCtx, 4500*time.Millisecond)
				defer eCancel()
				p, st, e := fetchGitHubReleasePayload(eCtx, media.EdgeHTTPClient(), edgeLatest, true)
				ch <- checkRes{p, st, e}
			}()
			if useProxyEdge {
				go func() {
					eCtx, eCancel := context.WithTimeout(raceCtx, 4500*time.Millisecond)
					defer eCancel()
					p, st, e := fetchGitHubReleasePayload(eCtx, client, edgeLatest, true)
					ch <- checkRes{p, st, e}
				}()
			}
		}
		go func() {
			p, st, e := fetchGitHubReleasePayload(raceCtx, client, apiURL, false)
			ch <- checkRes{p, st, e}
		}()
		for i := 0; i < racers; i++ {
			res := <-ch
			if res.err == nil && res.p != nil && res.p.TagName != "" {
				payload, status, err = res.p, res.status, nil
				cancelRace()
				break
			}
			if i == 0 {
				payload, status, err = res.p, res.status, res.err
			} else if payload == nil && (res.err == nil || err == nil) {
				payload, status, err = res.p, res.status, res.err
			}
		}
	}
	if payload == nil && err == nil && status != http.StatusNotFound {
		payload, status, err = fetchGitHubReleasePayload(ctx, client, apiURL, false)
	}
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound || payload == nil {
		return nil, nil
	}

	latest := strings.TrimPrefix(strings.TrimSpace(payload.TagName), "v")
	tagName := strings.TrimSpace(payload.TagName)
	xoDLLURL, xoDLLName, xoDLLSize := findXoCoreDLLAsset(payload)
	if latest == "" || compareSemver(latest, strings.TrimPrefix(strings.TrimSpace(currentVer), "v")) <= 0 {
		if runtime.GOOS == "windows" && xoDLLURL != "" && !xo.Default().Active() {
			maybeBackfillXoCoreDLL(client, tagName, xoDLLName, xoDLLURL, xoDLLSize)
		}
		return nil, nil
	}
	rel := &release{
		Version: latest,
		Notes:   strings.TrimSpace(payload.Body),
		URL:     strings.TrimSpace(payload.HTMLURL),
	}
	if runtime.GOOS == "windows" {
		var exeURL, exeName, setupURL, setupName string
		var exeSize, setupSize int64
		var setupIsXo bool
		archSuffix := "-" + runtime.GOARCH + ".exe"
		for _, asset := range payload.Assets {
			dlURL := strings.TrimSpace(asset.BrowserDownloadURL)
			if dlURL == "" {
				dlURL = strings.TrimSpace(asset.R2VersionedURL)
			}
			if dlURL == "" {
				dlURL = strings.TrimSpace(asset.R2URL)
			}
			if dlURL == "" {
				continue
			}
			nameLower := strings.ToLower(asset.Name)
			switch {
			case nameLower == "xodouyin.exe":
				exeURL, exeName, exeSize = dlURL, asset.Name, asset.Size
			case nameLower == "mydouyin.exe" && exeURL == "":
				exeURL, exeName, exeSize = dlURL, asset.Name, asset.Size
			case (strings.Contains(nameLower, "setup") && strings.HasSuffix(nameLower, ".exe")) || strings.HasSuffix(nameLower, ".msi"):
				isXo := strings.HasPrefix(nameLower, "xodouyin")
				archOK := strings.HasSuffix(nameLower, archSuffix) || strings.HasSuffix(nameLower, ".msi")
				if setupURL == "" || (isXo && !setupIsXo) || (isXo == setupIsXo && archOK) {
					setupURL, setupName, setupSize, setupIsXo = dlURL, asset.Name, asset.Size, isXo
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
				exeDir := filepath.Dir(exe)
				if exeURL != "" && canWriteDir(exeDir) {
					if err := downloadAndReplaceRelease(ctx, dlClient, tagName, exeName, exeURL, exeSize, exe, progress); err != nil {
						return err
					}
					if xoDLLURL != "" {
						if derr := syncXoCoreDLL(ctx, dlClient, tagName, xoDLLName, xoDLLURL, xoDLLSize, exeDir); derr != nil {
							log.Printf("update: xo_core.dll sidecar sync skipped (%v)", derr)
						}
					}
					return nil
				}
				if setupURL != "" {
					return downloadAndRunInstallerRelease(ctx, dlClient, tagName, setupURL, setupName, setupSize, progress)
				}
				return downloadAndReplaceRelease(ctx, dlClient, tagName, exeName, exeURL, exeSize, exe, progress)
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

var xoCoreBackfillTried atomic.Bool

func findXoCoreDLLAsset(payload *githubReleasePayload) (dlURL, name string, size int64) {
	if payload == nil {
		return "", "", 0
	}
	for _, asset := range payload.Assets {
		if !strings.EqualFold(strings.TrimSpace(asset.Name), "xo_core.dll") {
			continue
		}
		u := strings.TrimSpace(asset.BrowserDownloadURL)
		if u == "" {
			u = strings.TrimSpace(asset.R2VersionedURL)
		}
		if u == "" {
			u = strings.TrimSpace(asset.R2URL)
		}
		if u != "" {
			return u, asset.Name, asset.Size
		}
	}
	return "", "", 0
}

// maybeBackfillXoCoreDLL silently fetches xo_core.dll from Cloudflare R2 once
// per session when Windows is already on the latest version but xo_core.dll is
// missing beside XoDouyin.exe, so the next launch activates Xo Rust Core automatically.
func maybeBackfillXoCoreDLL(client *http.Client, tag, assetName, directURL string, expectedSize int64) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	exeDir := filepath.Dir(exe)
	if _, err := os.Stat(filepath.Join(exeDir, "xo_core.dll")); err == nil {
		return
	}
	if !canWriteDir(exeDir) || !xoCoreBackfillTried.CompareAndSwap(false, true) {
		return
	}
	dlClient := &http.Client{Transport: client.Transport}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := syncXoCoreDLL(ctx, dlClient, tag, assetName, directURL, expectedSize, exeDir); err != nil {
			log.Printf("update: background xo_core.dll backfill skipped (%v)", err)
		} else {
			log.Printf("update: synced xo_core.dll (%s) from R2 into %s; Xo Rust Core will activate on next launch", tag, exeDir)
		}
	}()
}

// syncXoCoreDLL downloads xo_core.dll via Cloudflare R2 + multi-origin swarm,
// verifies exact size & PE MZ header, and atomically swaps it beside XoDouyin.exe
// (renaming any currently loaded DLL to xo_core.dll.old, or leaving xo_core.dll.new
// staged for applyPendingDLLUpdate on next startup if locked).
func syncXoCoreDLL(ctx context.Context, client *http.Client, tag, assetName, directURL string, expectedSize int64, exeDir string) error {
	if exeDir == "" || directURL == "" {
		return nil
	}
	if assetName == "" {
		assetName = "xo_core.dll"
	}
	stagedPath := filepath.Join(exeDir, "xo_core.dll.new")
	if err := downloadAssetToPath(ctx, client, tag, assetName, directURL, expectedSize, stagedPath, true, nil); err != nil {
		_ = os.Remove(stagedPath)
		return err
	}
	installStagedXoCoreDLL(exeDir)
	return nil
}

func installStagedXoCoreDLL(exeDir string) {
	stagedPath := filepath.Join(exeDir, "xo_core.dll.new")
	livePath := filepath.Join(exeDir, "xo_core.dll")
	oldPath := filepath.Join(exeDir, "xo_core.dll.old")
	_ = os.Remove(oldPath)
	if _, err := os.Stat(livePath); err == nil {
		if err := os.Rename(livePath, oldPath); err != nil {
			// Still locked; keep xo_core.dll.new staged so applyPendingDLLUpdate promotes it before LoadLibrary on next launch.
			return
		}
	}
	if err := os.Rename(stagedPath, livePath); err != nil {
		_ = os.Rename(oldPath, livePath)
		return
	}
	_ = os.Remove(oldPath)
}

type releaseDownloadSource struct {
	url    string
	client *http.Client
	isEdge bool
}

func parseGitHubReleaseAsset(rawURL string) (tag, file string) {
	u, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(u.Hostname(), "github.com") {
		return "", ""
	}
	const marker = "/releases/download/"
	idx := strings.Index(u.Path, marker)
	if idx < 0 {
		return "", ""
	}
	rest := u.Path[idx+len(marker):]
	t, f, ok := strings.Cut(rest, "/")
	if !ok || t == "" || f == "" || strings.Contains(f, "/") {
		return "", ""
	}
	tDec, _ := url.PathUnescape(t)
	fDec, _ := url.PathUnescape(f)
	if tDec == "" {
		tDec = t
	}
	if fDec == "" {
		fDec = f
	}
	return tDec, fDec
}

// directMirrorHTTP2Client is a dedicated HTTP/2-enabled direct client
// (bypassing slow/stale system proxies) for Cloudflare R2 (xo.976896.xyz) and
// mainland GitHub Release accelerators. HTTP/2 multiplexing eliminates repeated
// TLS handshakes and TCP slow-start across concurrent Range chunks.
var directMirrorHTTP2Client = &http.Client{
	Transport: &http.Transport{
		Proxy:                 nil,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   16,
		MaxConnsPerHost:       16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 7 * time.Second,
		ReadBufferSize:        256 << 10,
		WriteBufferSize:       64 << 10,
	},
}

// mainlandReleaseAccelerators are verified HTTP/2 Range-capable GitHub Release
// mirrors that race and swarm alongside Cloudflare R2 (xo.976896.xyz).
var mainlandReleaseAccelerators = []string{
	"https://gh-proxy.org/",
	"https://wget.la/",
	"https://ghfile.geekertao.top/",
	"https://ghproxy.net/",
}

func cloneHTTP2DownloadClient(base *http.Client) *http.Client {
	if base == nil {
		return nil
	}
	if tr, ok := base.Transport.(*http.Transport); ok && tr != nil {
		c := tr.Clone()
		c.ForceAttemptHTTP2 = true
		c.TLSNextProto = nil
		c.MaxIdleConns = max(c.MaxIdleConns, 32)
		c.MaxIdleConnsPerHost = max(c.MaxIdleConnsPerHost, 16)
		c.MaxConnsPerHost = max(c.MaxConnsPerHost, 16)
		c.ReadBufferSize = max(c.ReadBufferSize, 256<<10)
		return &http.Client{Transport: c}
	}
	if base.Transport != nil {
		c := mygonetproxy.Transport().Clone()
		c.ForceAttemptHTTP2 = true
		c.TLSNextProto = nil
		c.MaxIdleConns = max(c.MaxIdleConns, 32)
		c.MaxIdleConnsPerHost = max(c.MaxIdleConnsPerHost, 16)
		c.MaxConnsPerHost = max(c.MaxConnsPerHost, 16)
		c.ReadBufferSize = max(c.ReadBufferSize, 256<<10)
		return &http.Client{Transport: c}
	}
	return &http.Client{Transport: base.Transport}
}

func sourceHostKey(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Hostname() != "" {
		return strings.ToLower(u.Hostname())
	}
	return rawURL
}

func buildReleaseDownloadSources(directClient *http.Client, tag, assetName, directURL string) []releaseDownloadSource {
	if tag == "" || assetName == "" {
		t, f := parseGitHubReleaseAsset(directURL)
		if tag == "" {
			tag = t
		}
		if assetName == "" {
			assetName = f
		}
	}
	dlDirect := cloneHTTP2DownloadClient(directClient)
	r2Base := netproxy.DefaultR2ReleaseBase()
	r2Host := sourceHostKey(r2Base)

	var isRealRelease bool
	var canonicalGH string
	if directURL != "" {
		if u, err := url.Parse(directURL); err == nil {
			h := strings.ToLower(u.Hostname())
			switch {
			case h == "github.com":
				isRealRelease = true
				canonicalGH = directURL
			case r2Host != "" && h == r2Host:
				isRealRelease = true
			}
		}
	}
	if isRealRelease && canonicalGH == "" && tag != "" && assetName != "" {
		canonicalGH = "https://github.com/Kian0-cell/MyDouyin/releases/download/" + url.PathEscape(tag) + "/" + url.PathEscape(assetName)
	}

	var sources []releaseDownloadSource
	seenURL := make(map[string]bool)
	addSrc := func(raw string, cli *http.Client, isEdge bool) {
		if raw == "" || cli == nil {
			return
		}
		key := fmt.Sprintf("%p|%s", cli, raw)
		if seenURL[key] {
			return
		}
		seenURL[key] = true
		sources = append(sources, releaseDownloadSource{url: raw, client: cli, isEdge: isEdge})
	}

	if tag != "" && assetName != "" {
		// #1 Primary origin: Cloudflare R2 custom domain (default https://xo.976896.xyz/mydouyin)
		// over direct HTTP/2 (only one primary R2 entry in the initial race so other
		// distinct fast origins like gh-proxy.org can also join the multi-host swarm).
		if isRealRelease && r2Base != "" {
			r2Versioned := r2Base + "/releases/" + url.PathEscape(tag) + "/" + url.PathEscape(assetName)
			addSrc(r2Versioned, directMirrorHTTP2Client, false)
		}
		// #2 Mainland HTTP/2 GitHub Release accelerators (distinct hosts for true multi-origin Swarm).
		if isRealRelease && canonicalGH != "" {
			for _, prefix := range mainlandReleaseAccelerators {
				addSrc(prefix+canonicalGH, directMirrorHTTP2Client, false)
			}
		}
		// #3 Optional user-configured Edge Turbo Worker.
		if enabled, _, edgeDL := media.EdgeReleaseEndpoints(tag, assetName); enabled && edgeDL != "" {
			addSrc(edgeDL, media.EdgeDownloadClient(), true)
			if dlDirect != nil && directClient != media.EdgeDownloadClient() {
				addSrc(edgeDL, dlDirect, true)
			}
		}
		// #4 Secondary R2 fallback (proxy-routed versioned R2; never mix unversioned
		// latest key when tag != "" so a stale CDN object can never cause size mismatch).
		if isRealRelease && r2Base != "" {
			r2Versioned := r2Base + "/releases/" + url.PathEscape(tag) + "/" + url.PathEscape(assetName)
			if dlDirect != nil && dlDirect != directMirrorHTTP2Client {
				addSrc(r2Versioned, dlDirect, false)
			}
		}
	}
	if directURL != "" {
		addSrc(directURL, dlDirect, false)
	}
	return sources
}

const (
	updateParallelMinBytes    = 2 << 20  // 2 MiB threshold for parallel Range download
	updateParallelChunkSize   = 1 << 20  // 1 MiB chunks for compact payloads (< 16 MiB)
	updateParallelLargeChunk  = 2 << 20  // 2 MiB chunks for full desktop installers (>= 16 MiB)
	updateParallelWorkers     = 8        // 8 concurrent HTTP/2 streams across top-2 distinct hosts
	updateReadStallTimeout    = 7 * time.Second
	updateSlowCheckAfter      = 4 * time.Second
	updateSlowMinBytesSec     = 180 << 10 // 180 KiB/s floor before aborting a throttled route when backups exist
	updateProbeBytes          = 512 << 10 // 512 KiB real data-plane bandwidth race window
)

var errSlowDownloadRoute = errors.New("download route severely throttled")

func parseContentRangeTotal(hdr string) int64 {
	// Format: "bytes 0-524287/54086144"
	idx := strings.LastIndexByte(hdr, '/')
	if idx < 0 || idx+1 >= len(hdr) {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(hdr[idx+1:]), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// probeReleaseDownload races all candidate download sources with a real 512 KiB
// Range GET so routes are ranked by true sustained throughput. Any source whose
// reported total size disagrees with expectedSize (e.g. stale CDN cache from an
// older version) is rejected immediately so it can never cause size mismatch.
func probeReleaseDownload(ctx context.Context, sources []releaseDownloadSource, expectedSize int64) (total int64, acceptRanges bool, ranked []int) {
	if len(sources) == 0 {
		return 0, false, nil
	}
	type probeRes struct {
		idx          int
		total        int64
		acceptRanges bool
		bps          float64
		ok           bool
	}
	pCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	ch := make(chan probeRes, len(sources))
	for idx, src := range sources {
		go func(i int, s releaseDownloadSource) {
			started := time.Now()
			req, err := http.NewRequestWithContext(pCtx, http.MethodGet, s.url, nil)
			if err != nil {
				ch <- probeRes{idx: i}
				return
			}
			req.Header.Set("User-Agent", "XoDouyin-Updater")
			req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", updateProbeBytes-1))
			if s.isEdge {
				media.AttachEdgeToken(req)
			}
			resp, err := s.client.Do(req)
			if err != nil {
				ch <- probeRes{idx: i}
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
				ch <- probeRes{idx: i}
				return
			}
			var size int64
			ar := false
			if resp.StatusCode == http.StatusPartialContent {
				ar = true
				size = parseContentRangeTotal(resp.Header.Get("Content-Range"))
			}
			if size <= 0 && resp.ContentLength > 0 && resp.StatusCode == http.StatusOK {
				size = resp.ContentLength
				ar = strings.EqualFold(strings.TrimSpace(resp.Header.Get("Accept-Ranges")), "bytes")
			}
			if expectedSize > 0 && size > 0 && size != expectedSize {
				// Reject stale CDN cache / mismatched version immediately.
				ch <- probeRes{idx: i}
				return
			}
			n, rerr := io.CopyN(io.Discard, resp.Body, updateProbeBytes)
			elapsed := time.Since(started).Seconds()
			if elapsed < 0.001 {
				elapsed = 0.001
			}
			if n > 0 && (rerr == nil || rerr == io.EOF) && size > 0 {
				ch <- probeRes{idx: i, total: size, acceptRanges: ar, bps: float64(n) / elapsed, ok: true}
				return
			}
			ch <- probeRes{idx: i}
		}(idx, src)
	}

	var winners []probeRes
	distinctHosts := make(map[string]bool)
	var grace <-chan time.Time
	received := 0
	for received < len(sources) {
		select {
		case res := <-ch:
			received++
			if res.ok {
				winners = append(winners, res)
				distinctHosts[sourceHostKey(sources[res.idx].url)] = true
				if len(winners) == 1 {
					// Give fast peer mirrors on distinct hosts up to 900ms to join the H2 swarm.
					t := time.NewTimer(900 * time.Millisecond)
					defer t.Stop()
					grace = t.C
				}
				if len(distinctHosts) >= 3 {
					cancel()
					received = len(sources)
				}
			}
		case <-grace:
			cancel()
			received = len(sources)
		}
	}
	if len(winners) == 0 {
		return 0, false, nil
	}
	slices.SortFunc(winners, func(a, b probeRes) int {
		if a.bps > b.bps {
			return -1
		}
		if a.bps < b.bps {
			return 1
		}
		return 0
	})
	// Place the fastest distinct hosts first so Swarm spreads streams across
	// independent origins (e.g. xo.976896.xyz R2 + gh-proxy.org) instead of
	// double-hitting a single host.
	ranked = make([]int, 0, len(winners))
	pickedHost := make(map[string]bool, len(winners))
	var sameHostTail []int
	for _, w := range winners {
		h := sourceHostKey(sources[w.idx].url)
		if !pickedHost[h] {
			pickedHost[h] = true
			ranked = append(ranked, w.idx)
		} else {
			sameHostTail = append(sameHostTail, w.idx)
		}
	}
	ranked = append(ranked, sameHostTail...)
	return winners[0].total, winners[0].acceptRanges, ranked
}

// readWithStallWatchdog reads from body while cancelling the request if no bytes
// arrive for updateReadStallTimeout, or if sustained throughput stays below
// updateSlowMinBytesSec after updateSlowCheckAfter when allowSlowAbort is set.
func readWithStallWatchdog(reqCancel context.CancelFunc, body io.Reader, buf []byte, allowSlowAbort bool, onBytes func([]byte) error) error {
	started := time.Now()
	var readBytes int64
	for {
		timer := time.AfterFunc(updateReadStallTimeout, reqCancel)
		n, err := body.Read(buf)
		timer.Stop()
		if n > 0 {
			readBytes += int64(n)
			if werr := onBytes(buf[:n]); werr != nil {
				return werr
			}
			if allowSlowAbort {
				if elapsed := time.Since(started); elapsed >= updateSlowCheckAfter {
					if float64(readBytes)/elapsed.Seconds() < updateSlowMinBytesSec {
						reqCancel()
						return errSlowDownloadRoute
					}
				}
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func downloadParallelRanges(ctx context.Context, sources []releaseDownloadSource, swarmCount int, total int64, f *os.File, progress func(done, total int64)) error {
	if err := f.Truncate(total); err != nil {
		return err
	}
	chunkSize := int64(updateParallelChunkSize)
	if total >= 16<<20 {
		chunkSize = updateParallelLargeChunk
	}
	type seg struct{ start, end int64 }
	var segs []seg
	for off := int64(0); off < total; off += chunkSize {
		end := min(off+chunkSize, total) - 1
		segs = append(segs, seg{off, end})
	}
	work := make(chan seg, len(segs))
	for _, s := range segs {
		work <- s
	}
	close(work)

	var (
		done       atomic.Int64
		primaryIdx atomic.Int32
		failCounts = make([]atomic.Int32, len(sources))
		firstErr   error
		errOnce    sync.Once
		wg         sync.WaitGroup
	)
	runCtx, cancelAll := context.WithCancel(ctx)
	defer cancelAll()

	workers := min(updateParallelWorkers, len(segs))
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			buf := make([]byte, 64<<10)
			for s := range work {
				if runCtx.Err() != nil {
					return
				}
				var segErr error
				// Retry failed/stalled segment up to 4 attempts, cycling across available sources.
				// If the active primary source fails twice, promote the next healthy source globally
				// so remaining chunks never stall repeatedly on a dead route.
				curOff := s.start
				for attempt := 0; attempt < 4 && curOff <= s.end; attempt++ {
					pIdx := int(primaryIdx.Load())
					baseIdx := pIdx
					// Swarm across top-2 distinct verified fast H2 origins (50/50 split)
					// on first attempt so aggregate bandwidth exceeds any single CDN cap.
					if attempt == 0 && swarmCount >= 2 && workerID%2 == 1 {
						peerIdx := (pIdx + 1) % len(sources)
						if failCounts[peerIdx].Load() < 2 {
							baseIdx = peerIdx
						}
					}
					srcIdx := (baseIdx + attempt) % len(sources)
					src := sources[srcIdx]
					reqCtx, reqCancel := context.WithCancel(runCtx)
					req, rerr := http.NewRequestWithContext(reqCtx, http.MethodGet, src.url, nil)
					if rerr != nil {
						reqCancel()
						segErr = rerr
						continue
					}
					req.Header.Set("User-Agent", "XoDouyin-Updater")
					req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", curOff, s.end))
					if src.isEdge {
						media.AttachEdgeToken(req)
					}
					hdrTimer := time.AfterFunc(updateReadStallTimeout, reqCancel)
					resp, derr := src.client.Do(req)
					hdrTimer.Stop()
					if derr != nil {
						reqCancel()
						segErr = derr
						if len(sources) > 1 && failCounts[srcIdx].Add(1) >= 2 && srcIdx == pIdx {
							primaryIdx.CompareAndSwap(int32(pIdx), int32((pIdx+1)%len(sources)))
						}
						continue
					}
					if resp.StatusCode != http.StatusPartialContent && !(curOff == 0 && resp.StatusCode == http.StatusOK) {
						_ = resp.Body.Close()
						reqCancel()
						segErr = fmt.Errorf("HTTP %d", resp.StatusCode)
						if len(sources) > 1 && failCounts[srcIdx].Add(1) >= 2 && srcIdx == pIdx {
							primaryIdx.CompareAndSwap(int32(pIdx), int32((pIdx+1)%len(sources)))
						}
						continue
					}
					segErr = readWithStallWatchdog(reqCancel, resp.Body, buf, len(sources) > 1 && attempt < 3, func(p []byte) error {
						need := s.end - curOff + 1
						if int64(len(p)) > need {
							p = p[:need]
						}
						if len(p) == 0 {
							return io.EOF
						}
						if _, werr := f.WriteAt(p, curOff); werr != nil {
							return werr
						}
						curOff += int64(len(p))
						d := done.Add(int64(len(p)))
						if progress != nil {
							progress(min(d, total), total)
						}
						if curOff > s.end {
							return io.EOF
						}
						return nil
					})
					_ = resp.Body.Close()
					reqCancel()
					if segErr == nil || segErr == io.EOF {
						if curOff > s.end {
							segErr = nil
							break
						}
					} else if len(sources) > 1 && failCounts[srcIdx].Add(1) >= 2 && srcIdx == pIdx {
						primaryIdx.CompareAndSwap(int32(pIdx), int32((pIdx+1)%len(sources)))
					}
				}
				if curOff <= s.end {
					if segErr == nil {
						segErr = fmt.Errorf("incomplete range [%d..%d]", curOff, s.end)
					}
					errOnce.Do(func() {
						firstErr = segErr
						cancelAll()
					})
					return
				}
			}
		}(w)
	}
	wg.Wait()
	return firstErr
}

func downloadAssetToPath(ctx context.Context, directClient *http.Client, tag, assetName, directURL string, expectedSize int64, dstPath string, verifyPE bool, progress func(done, total int64)) error {
	sources := buildReleaseDownloadSources(directClient, tag, assetName, directURL)
	if len(sources) == 0 {
		return fmt.Errorf("missing download URL")
	}

	_ = os.Remove(dstPath)
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		_ = f.Close()
		if cleanup {
			_ = os.Remove(dstPath)
		}
	}()

	probedTotal, acceptRanges, ranked := probeReleaseDownload(ctx, sources, expectedSize)
	swarmCount := 1
	if len(ranked) > 0 {
		ordered := make([]releaseDownloadSource, 0, len(sources))
		seen := make([]bool, len(sources))
		for _, idx := range ranked {
			if idx >= 0 && idx < len(sources) && !seen[idx] {
				ordered = append(ordered, sources[idx])
				seen[idx] = true
			}
		}
		swarmCount = min(2, len(ordered))
		for i, s := range sources {
			if !seen[i] {
				ordered = append(ordered, s)
			}
		}
		sources = ordered
	}
	if probedTotal <= 0 {
		probedTotal = expectedSize
	}

	downloadedOK := false
	if probedTotal >= updateParallelMinBytes && acceptRanges {
		if err := downloadParallelRanges(ctx, sources, swarmCount, probedTotal, f, progress); err == nil {
			downloadedOK = true
		} else if _, rerr := f.Seek(0, io.SeekStart); rerr == nil {
			_ = f.Truncate(0)
		}
	}

	var total int64 = probedTotal
	if !downloadedOK {
		buf := make([]byte, 64<<10)
		var lastErr error
		var done int64
		for idx, src := range sources {
			reqCtx, reqCancel := context.WithCancel(ctx)
			req, rerr := http.NewRequestWithContext(reqCtx, http.MethodGet, src.url, nil)
			if rerr != nil {
				reqCancel()
				lastErr = rerr
				continue
			}
			req.Header.Set("User-Agent", "XoDouyin-Updater")
			if src.isEdge {
				media.AttachEdgeToken(req)
			}
			if done > 0 && acceptRanges {
				req.Header.Set("Range", fmt.Sprintf("bytes=%d-", done))
			} else if done > 0 {
				done = 0
				_, _ = f.Seek(0, io.SeekStart)
				_ = f.Truncate(0)
			}
			resp, derr := src.client.Do(req)
			if derr != nil {
				reqCancel()
				lastErr = derr
				continue
			}
			if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
				_ = resp.Body.Close()
				reqCancel()
				lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
				continue
			}
			if done > 0 && resp.StatusCode == http.StatusOK {
				// Server ignored Range: restart cleanly from offset 0.
				done = 0
				_, _ = f.Seek(0, io.SeekStart)
				_ = f.Truncate(0)
			}
			if total <= 0 && resp.ContentLength > 0 {
				total = done + resp.ContentLength
			}
			rerr = readWithStallWatchdog(reqCancel, resp.Body, buf, idx+1 < len(sources), func(p []byte) error {
				if _, werr := f.Write(p); werr != nil {
					return werr
				}
				done += int64(len(p))
				if progress != nil {
					progress(done, total)
				}
				return nil
			})
			_ = resp.Body.Close()
			reqCancel()
			if rerr == nil && (total <= 0 || done == total) {
				downloadedOK = true
				break
			}
			lastErr = rerr
			if idx+1 < len(sources) {
				acceptRanges = true // allow backup source to attempt resume if it supports ranges
			}
		}
		if !downloadedOK {
			if lastErr != nil {
				return lastErr
			}
			return fmt.Errorf("download failed")
		}
	}

	st, err := f.Stat()
	if err != nil {
		return err
	}
	if expectedSize > 0 && st.Size() != expectedSize {
		return fmt.Errorf("size mismatch: got %d, want %d", st.Size(), expectedSize)
	}
	if verifyPE && runtime.GOOS == "windows" {
		var hdr [2]byte
		if n, rerr := f.ReadAt(hdr[:], 0); rerr != nil || n < 2 || hdr[0] != 'M' || hdr[1] != 'Z' {
			return fmt.Errorf("invalid executable payload")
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

func downloadAndRunInstaller(ctx context.Context, client *http.Client, url, name string, expectedSize int64, progress func(done, total int64)) error {
	return downloadAndRunInstallerRelease(ctx, client, "", url, name, expectedSize, progress)
}

func downloadAndRunInstallerRelease(ctx context.Context, client *http.Client, tag, url, name string, expectedSize int64, progress func(done, total int64)) error {
	if name == "" {
		name = "xodouyin-setup.exe"
	}
	dst := filepath.Join(os.TempDir(), name)
	if err := downloadAssetToPath(ctx, client, tag, name, url, expectedSize, dst, true, progress); err != nil {
		return err
	}
	return exec.Command(dst).Start()
}

func downloadToFile(ctx context.Context, client *http.Client, url string, expectedSize int64, dst string, progress func(done, total int64)) error {
	return downloadAssetToPath(ctx, client, "", "", url, expectedSize, dst, false, progress)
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
	return downloadAndReplaceRelease(ctx, client, "", "", url, expectedSize, targetPath, progress)
}

func downloadAndReplaceRelease(ctx context.Context, client *http.Client, tag, assetName, url string, expectedSize int64, targetPath string, progress func(done, total int64)) error {
	tmpPath := targetPath + ".new"
	if err := downloadAssetToPath(ctx, client, tag, assetName, url, expectedSize, tmpPath, true, progress); err != nil {
		return err
	}
	oldPath := targetPath + ".old"
	_ = os.Remove(oldPath)
	if err := os.Rename(targetPath, oldPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Rename(oldPath, targetPath)
		_ = os.Remove(tmpPath)
		return err
	}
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
	if u.check == nil || u.busy || u.checking {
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
			if u.busy {
				return
			}
			switch {
			case err != nil:
				if manual {
					u.checkErr = "检查失败：" + err.Error()
				}
			case r == nil:
				u.checkedAt = time.Now()
				u.found, u.ready, u.err, u.latest, u.dialogOpen = nil, false, "", true, false
			default:
				u.checkedAt = time.Now()
				prev := ""
				if u.found != nil {
					prev = u.found.Version
				}
				if r.Version != prev {
					u.ready = false
				}
				u.found, u.err, u.latest = r, "", false
				if manual || r.Version != prev {
					u.dismissed = false
				}
				a.autoDownloadUpdate()
			}
		})
	}()
}

// autoDownloadUpdate starts downloading the found version behind the video
// when the settings ask for it, so all that is left is 重启更新 (#1015). It
// tries a version once: a failed download waits in the pill for a retry.
func (a *app) autoDownloadUpdate() {
	u := &a.upd
	r := u.found
	if !u.autoDownload || r == nil || r.install == nil || u.busy || u.ready || u.autoTried == r.Version {
		return
	}
	u.autoTried = r.Version
	a.downloadUpdate(true)
}

func (a *app) openUpdateDialog() {
	u := &a.upd
	u.dialogOpen = true
	if !u.busy && !u.checking && (u.checkedAt.IsZero() || time.Since(u.checkedAt) > updateStaleAfter) {
		a.checkUpdate(false)
	}
}

// percent is a share from 0 to 1 as people read it.
func percent(f float64) string { return fmt.Sprintf("%d%%", int(f*100)) }

// installUpdate re-checks the update feed so clicking update always jumps
// straight to the newest release instead of installing a stale cached version,
// then downloads and stages it in place.
func (a *app) installUpdate() { a.downloadUpdate(false) }

// downloadUpdate is installUpdate; silent is a download the app started by
// itself, which leaves the relaunch to 重启更新 even with the dialog open.
func (a *app) downloadUpdate(silent bool) {
	u := &a.upd
	r := u.found
	if r == nil || u.busy {
		return
	}
	check := u.check
	u.busy, u.progress, u.speedBps, u.err, u.dismissed = true, 0, 0, "", false
	go func() {
		if check != nil {
			checkCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			latest, err := check(checkCtx)
			cancel()
			if err != nil {
				a.post(func() {
					u.busy = false
					u.err = "更新没装上：" + err.Error()
				})
				return
			}
			if latest == nil {
				a.post(func() {
					u.busy, u.found, u.ready, u.latest, u.err, u.dialogOpen = false, nil, false, true, "", false
					u.checkedAt = time.Now()
					a.toast = "已是最新版本"
				})
				return
			}
			changed := latest.Version != r.Version || latest.Notes != r.Notes
			r = latest
			if changed {
				a.post(func() {
					u.found = latest
					u.ready = false
					u.checkedAt = time.Now()
				})
			}
		}
		// No deadline over the whole install: on a slow network a download
		// that keeps arriving may take longer than any fixed one (#286).
		// mygo gives up on headers that do not come and on a body that stops.
		shown := -1
		dlStarted := time.Now()
		lastSpeedTick := dlStarted
		var lastSpeedBytes int64
		err := r.install(context.Background(), func(done, total int64) {
			if total <= 0 {
				return
			}
			now := time.Now()
			pct := int(done * 100 / total)
			var bps float64
			if dt := now.Sub(lastSpeedTick).Seconds(); dt >= 0.45 && done > lastSpeedBytes {
				bps = float64(done-lastSpeedBytes) / dt
				lastSpeedTick = now
				lastSpeedBytes = done
			} else if dt := now.Sub(dlStarted).Seconds(); dt >= 0.25 && done > 0 && bps == 0 && pct != shown {
				bps = float64(done) / dt
			}
			if pct != shown || bps > 0 {
				shown = pct
				pVal := float64(pct) / 100
				sVal := bps
				a.post(func() {
					u.progress = pVal
					if sVal > 0 {
						u.speedBps = sVal
					}
				})
			}
		})
		a.post(func() {
			u.busy = false
			if err != nil {
				u.err = "更新没装上：" + err.Error()
				return
			}
			u.found = r
			u.checkedAt = time.Now()
			u.ready = true
			if u.dialogOpen && !silent { // waited for in the dialog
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

const (
	relaunchNote  = "画面卡住、花屏或绿屏时可用，重启后回到正在看的长视频和进度"
	githubRepoURL = "https://github.com/Kian0-cell/MyDouyin"
)

var (
	iconAfdian = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="#946CE6" d="M9 14.234a.567.567 0 1 0 0 1.134.567.567 0 0 0 0-1.134m5.351 1.705a.567.567 0 1 0 0 1.135.567.567 0 0 0 0-1.135m8.401 1.436c-.189.095-.461.1-.713.013-.169-.06-.352-.116-.534-.172-.339-.104-.904-.276-1.011-.407a.533.533 0 1 0-.853.643c.059.08.139.146.22.209-.816 1.131-4.398 3.382-9.464 2.273-2.283-.5-3.819-1.413-4.444-2.639-.451-.885-.348-1.797-.133-2.293.62-1.29 5.097-4.261 7.955-5.943a.537.537 0 0 0 .188-.733c-.149-.254-.49-.356-.73-.189-.231.135-1.015.601-2.015 1.236-.338-.227-.923-.508-1.86-.6-1.486-.148-4.92-.805-6.029-1.275C2.535 7.162.731 6.27 1.131 5.267c.092-.234.527-.613 1.47-.974a8.5 8.5 0 0 1 1.995-.492l-.212.103c-.642.312-1.343.662-1.813 1.075-.034-.022-.07-.044-.094-.069a.527.527 0 0 0-.754-.017.533.533 0 0 0-.017.756c.19.2.471.35.829.465l.039.014c1.245.383 3.458.336 6.578.211 1.345-.052 2.615-.102 3.674-.082 3.512.07 6.152 1.469 8.07 4.279 1.178 1.725.753 3.426.079 4.903a1.4 1.4 0 0 1-.231-.222.54.54 0 0 0-.75-.085.535.535 0 0 0-.086.751c.109.137.665.778 1.355.724l.037-.002c.021-.003.042.001.064-.003.472-.086.768-.063 1.045.111.367.232.547.37.511.485-.021.073-.076.125-.168.177M8.19 11.418l-.315.231a1.6 1.6 0 0 1-.243-.32c.123-.038.33.007.558.089m14.733 4.356a1.9 1.9 0 0 0-.81-.27c.632-1.544 1.034-3.565-.336-5.572-2.096-3.072-5.101-4.668-8.93-4.744-1.091-.022-2.377.029-3.737.083-1.58.063-3.683.145-5.112.027.285-.155.588-.304.851-.431 1.006-.49 1.797-.872 1.535-1.548-.137-.396-.547-.603-1.219-.618C3.748 2.669.688 3.489.138 4.872c-.31.779-.361 2.282 2.775 3.61 1.29.548 4.934 1.216 6.341 1.355.397.039.701.119.931.205a75 75 0 0 0-.986.664c-.577-.329-1.521-.718-2.226-.237a.94.94 0 0 0-.435.768c-.01.385.224.763.486 1.066-1.038.83-1.877 1.634-2.175 2.253-.332.762-.467 2.008.153 3.224.786 1.544 2.524 2.62 5.166 3.199 3.454.755 6.437.075 8.411-.966 1.099-.579 1.878-1.27 2.257-1.887l.356.113c.169.051.338.103.496.159.522.181 1.1.157 1.545-.068l.025-.013c.336-.177.577-.46.683-.803.285-.922-.528-1.432-1.018-1.74"/></svg>`))
	iconGitHub = fillIcon(`<path d="M12 .5C5.65.5.5 5.65.5 12c0 5.08 3.29 9.39 7.86 10.91.57.1.78-.25.78-.55v-2.16c-3.2.7-3.87-1.36-3.87-1.36-.52-1.33-1.28-1.68-1.28-1.68-1.05-.72.08-.7.08-.7 1.16.08 1.77 1.19 1.77 1.19 1.03 1.76 2.7 1.25 3.36.96.1-.75.4-1.25.73-1.54-2.55-.29-5.23-1.28-5.23-5.68 0-1.25.45-2.28 1.18-3.08-.12-.29-.51-1.46.11-3.04 0 0 .97-.31 3.16 1.18a10.9 10.9 0 0 1 5.76 0c2.19-1.49 3.16-1.18 3.16-1.18.62 1.58.23 2.75.11 3.04.74.8 1.18 1.83 1.18 3.08 0 4.41-2.69 5.38-5.25 5.67.42.36.79 1.07.79 2.15v3.19c0 .31.21.66.79.55A11.51 11.51 0 0 0 23.5 12C23.5 5.65 18.35.5 12 .5z"/>`)
)

// relaunch restarts the app, into the update if one is installed, and opens
// the video the window plays again (#1869).
func (a *app) relaunch() { a.relaunchUpdated() }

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
		ui.Text(c, tl(text)).FontSize(12).FontWeight(boldWeight(600)).TextColor(pal.strong).SingleLine()
	})
	if b.Clicked() {
		if u.dialogOpen {
			u.dialogOpen = false
		} else {
			a.openUpdateDialog()
		}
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
		applyLiquidGlassPanel(panel.Width(420).Padding(18, 20, 20, 20).Gap(12).Radius(18).Clip()).Label(tl("发现新版本"))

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
			ui.Text(c, tl(title)).FontSize(16).FontWeight(boldWeight(700)).TextColor(pal.strong).Grow(1)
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
				ui.Text(c, tl("更新内容")).FontSize(12).FontWeight(boldWeight(600)).TextColor(pal.muted)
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
					if u.speedBps >= 1024 {
						if u.speedBps >= 1<<20 {
							status = fmt.Sprintf("正在下载更新 · H2 多源加速 %.1f MB/s", u.speedBps/(1<<20))
						} else {
							status = fmt.Sprintf("正在下载更新 · H2 多源加速 %.0f KB/s", u.speedBps/1024)
						}
					}
					right := percent(u.progress)
					if u.progress >= 1 {
						status = "正在安装更新"
						right = ""
					}
					ui.Text(c, tl(status)).FontSize(12).TextColor(pal.muted).Grow(1)
					if right != "" {
						ui.Text(c, tl(right)).FontSize(12).FontWeight(boldWeight(600)).TextColor(pal.strong)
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
				ui.Text(c, tl(btnText)).FontSize(13).FontWeight(boldWeight(600)).TextColor(onOff(u.busy, pal.faint, white))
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
