package app

import (
	"context"
	"crypto/tls"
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
		return "mydouyin-setup-" + version + "-" + arch + ".exe"
	case goos == "darwin":
		return "mydouyin-" + version + "-" + arch + ".dmg"
	case goos == "linux" && arch == "amd64":
		return "mydouyin_" + version + "_amd64.deb"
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
				if ok, _, edgeDL := media.EdgeReleaseEndpoints(tag, "XoDouyin.exe"); ok && edgeDL != "" {
					writeClipboardText(edgeDL)
				} else {
					writeClipboardText("https://github.com/Kian0-cell/MyDouyin/releases/download/" + tag + "/XoDouyin.exe")
				}
				a.toast = "已复制安装包的加速链接，可粘贴到浏览器下载"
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
			p, st, e := fetchGitHubReleasePayload(rCtx, directMirrorHTTP1Client, r2Latest, false)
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
	if latest == "" || compareSemver(latest, strings.TrimPrefix(strings.TrimSpace(currentVer), "v")) <= 0 {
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
		archSuffix := "-" + runtime.GOARCH + ".exe"
		for _, asset := range payload.Assets {
			if asset.BrowserDownloadURL == "" {
				continue
			}
			nameLower := strings.ToLower(asset.Name)
			switch {
			case nameLower == "xodouyin.exe":
				exeURL, exeName, exeSize = asset.BrowserDownloadURL, asset.Name, asset.Size
			case nameLower == "mydouyin.exe" && exeURL == "":
				exeURL, exeName, exeSize = asset.BrowserDownloadURL, asset.Name, asset.Size
			case (strings.Contains(nameLower, "setup") && strings.HasSuffix(nameLower, ".exe")) || strings.HasSuffix(nameLower, ".msi"):
				if setupURL == "" || strings.HasSuffix(nameLower, archSuffix) || strings.HasPrefix(nameLower, "xodouyin") {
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
		tagName := strings.TrimSpace(payload.TagName)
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
					return downloadAndReplaceRelease(ctx, dlClient, tagName, exeName, exeURL, exeSize, exe, progress)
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

// directMirrorHTTP1Client is a dedicated HTTP/1.1-only direct client (bypassing
// slow overseas system proxies) with 16 independent TCP connections per host for
// mainland GitHub Release accelerators.
var directMirrorHTTP1Client = &http.Client{
	Transport: &http.Transport{
		Proxy:                 nil,
		ForceAttemptHTTP2:     false,
		TLSNextProto:          make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   16,
		MaxConnsPerHost:       16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 6 * time.Second,
		ReadBufferSize:        256 << 10,
		WriteBufferSize:       64 << 10,
	},
}

// mainlandReleaseAccelerators are verified high-bandwidth HTTP/1.1 Range-capable
// GitHub Release mirrors that participate alongside Edge Turbo in real-bandwidth
// racing (only used when directURL points to github.com).
var mainlandReleaseAccelerators = []string{
	"https://ghfile.geekertao.top/",
	"https://gh.dpik.top/",
	"https://gh-proxy.org/",
}

func cloneHTTP1DownloadClient(base *http.Client) *http.Client {
	if base == nil {
		return nil
	}
	if tr, ok := base.Transport.(*http.Transport); ok && tr != nil {
		c := tr.Clone()
		c.ForceAttemptHTTP2 = false
		c.TLSNextProto = make(map[string]func(authority string, c *tls.Conn) http.RoundTripper)
		c.MaxIdleConns = max(c.MaxIdleConns, 32)
		c.MaxIdleConnsPerHost = max(c.MaxIdleConnsPerHost, 16)
		c.MaxConnsPerHost = max(c.MaxConnsPerHost, 16)
		c.ReadBufferSize = max(c.ReadBufferSize, 256<<10)
		return &http.Client{Transport: c}
	}
	// When base.Transport is wrapped (e.g. netproxy.WithReleaseMirror around
	// mygonetproxy.Transport()), build a fresh proxy-aware HTTP/1.1 multi-TCP
	// transport so system-proxy routes also avoid HTTP/2 HOL blocking.
	if base.Transport != nil {
		c := mygonetproxy.Transport().Clone()
		c.ForceAttemptHTTP2 = false
		c.TLSNextProto = make(map[string]func(authority string, c *tls.Conn) http.RoundTripper)
		c.MaxIdleConns = max(c.MaxIdleConns, 32)
		c.MaxIdleConnsPerHost = max(c.MaxIdleConnsPerHost, 16)
		c.MaxConnsPerHost = max(c.MaxConnsPerHost, 16)
		c.ReadBufferSize = max(c.ReadBufferSize, 256<<10)
		return &http.Client{Transport: c}
	}
	return &http.Client{Transport: base.Transport}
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
	dlDirect := cloneHTTP1DownloadClient(directClient)
	var sources []releaseDownloadSource
	isRealGitHub := false
	if directURL != "" {
		if u, err := url.Parse(directURL); err == nil && strings.EqualFold(u.Hostname(), "github.com") {
			isRealGitHub = true
		}
	}
	if tag != "" && assetName != "" {
		// #1 Fastest source: Cloudflare R2 custom domain (default https://xo.976896.xyz/mydouyin)
		// Only added for real GitHub Releases (never pollutes local httptest unit tests).
		if isRealGitHub {
			if r2Base := netproxy.DefaultR2ReleaseBase(); r2Base != "" {
				r2Versioned := r2Base + "/releases/" + url.PathEscape(tag) + "/" + url.PathEscape(assetName)
				r2Direct := r2Base + "/" + url.PathEscape(assetName)
				sources = append(sources, releaseDownloadSource{
					url:    r2Versioned,
					client: directMirrorHTTP1Client,
					isEdge: false,
				}, releaseDownloadSource{
					url:    r2Direct,
					client: directMirrorHTTP1Client,
					isEdge: false,
				})
				if dlDirect != nil && dlDirect != directMirrorHTTP1Client {
					sources = append(sources, releaseDownloadSource{
						url:    r2Versioned,
						client: dlDirect,
						isEdge: false,
					})
				}
			}
		}
		if enabled, _, edgeDL := media.EdgeReleaseEndpoints(tag, assetName); enabled && edgeDL != "" {
			sources = append(sources, releaseDownloadSource{
				url:    edgeDL,
				client: media.EdgeDownloadClient(),
				isEdge: true,
			})
			// Also add Edge via dlDirect (system proxy aware, HTTP/1.1 multi-conn) so users
			// behind a global proxy whose direct CF route is throttled still get Edge speed.
			if dlDirect != nil && directClient != media.EdgeDownloadClient() {
				sources = append(sources, releaseDownloadSource{
					url:    edgeDL,
					client: dlDirect,
					isEdge: true,
				})
			}
		}
	}
	// Add direct mainland GitHub Release accelerators ONLY for real github.com URLs
	// (keeps local httptest unit tests completely isolated).
	if directURL != "" {
		if u, err := url.Parse(directURL); err == nil && strings.EqualFold(u.Hostname(), "github.com") {
			for _, prefix := range mainlandReleaseAccelerators {
				sources = append(sources, releaseDownloadSource{
					url:    prefix + directURL,
					client: directMirrorHTTP1Client,
					isEdge: false,
				})
			}
		}
		sources = append(sources, releaseDownloadSource{
			url:    directURL,
			client: dlDirect,
			isEdge: false,
		})
	}
	return sources
}

const (
	updateParallelMinBytes  = 2 << 20 // 2 MiB threshold for parallel Range download
	updateParallelChunkSize = 1 << 20 // 1 MiB per Range request for finer load balancing & smoother progress
	updateParallelWorkers   = 12      // 12 independent HTTP/1.1 TCP streams to saturate cross-ocean links
	updateReadStallTimeout  = 8 * time.Second
	updateSlowCheckAfter    = 5 * time.Second
	updateSlowMinBytesSec   = 48 << 10  // 48 KiB/s floor before aborting a throttled route when backups exist
	updateProbeBytes        = 512 << 10 // 512 KiB real data-plane bandwidth race window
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
// Range GET so routes are ranked by true sustained throughput. Once the fastest
// route finishes, it waits up to 700ms to collect a second fast healthy route so
// downloadParallelRanges can swarm across multiple high-speed origins at once.
func probeReleaseDownload(ctx context.Context, sources []releaseDownloadSource) (total int64, acceptRanges bool, ranked []int) {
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
	var grace <-chan time.Time
	received := 0
	for received < len(sources) {
		select {
		case res := <-ch:
			received++
			if res.ok {
				winners = append(winners, res)
				if len(winners) == 1 {
					// Give fast peer mirrors up to 700ms to join the swarm.
					t := time.NewTimer(700 * time.Millisecond)
					defer t.Stop()
					grace = t.C
				}
				if len(winners) >= 3 {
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
	ranked = make([]int, 0, len(winners))
	for _, w := range winners {
		ranked = append(ranked, w.idx)
	}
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
	type seg struct{ start, end int64 }
	var segs []seg
	for off := int64(0); off < total; off += updateParallelChunkSize {
		end := min(off+updateParallelChunkSize, total) - 1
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
					// Swarm across top-2 verified fast origins (70% primary, 30% peer)
					// on first attempt so aggregate bandwidth exceeds any single CDN cap.
					if attempt == 0 && swarmCount >= 2 && workerID%3 == 2 && failCounts[1].Load() < 2 {
						baseIdx = (pIdx + 1) % len(sources)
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

	probedTotal, acceptRanges, ranked := probeReleaseDownload(ctx, sources)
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
					if u.speedBps >= 1024 {
						if u.speedBps >= 1<<20 {
							status = fmt.Sprintf("正在下载更新 · 多路加速 %.1f MB/s", u.speedBps/(1<<20))
						} else {
							status = fmt.Sprintf("正在下载更新 · 多路加速 %.0f KB/s", u.speedBps/1024)
						}
					}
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
