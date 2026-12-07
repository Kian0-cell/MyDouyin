package media

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Built-in Cloudflare Workers Edge Turbo v4 node & token.
// DefaultEdgeToken is a var so release builds can override it via:
//   -ldflags "-X douyin/internal/media.DefaultEdgeToken=<secret>"
const (
	DefaultEdgeBaseURL   = "https://edge.661299.xyz"
	DefaultEdgeVideoMode = "smart" // "off" | "smart" | "all"
)

var DefaultEdgeToken = "xiaoxi1209"

var (
	edgeMu        sync.RWMutex
	edgeEnabled   = true
	edgeBaseURL   = initEdgeBaseURL()
	edgeToken     = initEdgeToken()
	edgeVideoMode = DefaultEdgeVideoMode
	edgeHost      = parseHost(edgeBaseURL)

	edgeVideoHits    atomic.Int64
	edgeFailoverHits atomic.Int64

	// Whitelisted hosts matching Edge Turbo v4 /media allowlist.
	edgeMediaSuffixes = []string{
		"douyinvod.com", "douyincdn.com", "zjcdn.com", "bytecdn.cn", "snssdk.com", "ixigua.com",
		"bilivideo.com", "bilivideo.cn", "akamaized.net", "hdslb.com",
		"googlevideo.com",
		"tiktokcdn.com", "tiktokcdn-us.com", "tiktokv.com",
		"fqnovelvod.com", "fqnovel.com",
	}

	// Overseas / cross-ISP media hosts accelerated proactively in "smart" mode.
	edgeOverseasMediaSuffixes = []string{
		"googlevideo.com",
		"tiktokcdn.com", "tiktokcdn-us.com", "tiktokv.com",
		"akamaized.net",
	}

	// Dedicated transport using raw net.Dialer so calls to the edge node never
	// recurse into lookupMediaIPs.
	edgeHTTPClient = &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   3 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:   true,
			MaxIdleConns:        32,
			MaxIdleConnsPerHost: 16,
			IdleConnTimeout:     90 * time.Second,
			TLSHandshakeTimeout: 4 * time.Second,
			ReadBufferSize:      64 << 10,
			WriteBufferSize:     64 << 10,
		},
		Timeout: 12 * time.Second,
	}

	// Streaming client for /media without whole-request timeout (idleBody guards stalls).
	edgeMediaClient = &http.Client{
		Transport: edgeHTTPClient.Transport,
	}
)

func initEdgeBaseURL() string {
	if env := strings.TrimSpace(os.Getenv("MYDOUYIN_EDGE_URL")); env != "" {
		return strings.TrimRight(env, "/")
	}
	return DefaultEdgeBaseURL
}

func initEdgeToken() string {
	if env, ok := os.LookupEnv("MYDOUYIN_EDGE_TOKEN"); ok {
		return strings.TrimSpace(env)
	}
	return DefaultEdgeToken
}

func parseHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func hostMatchesSuffix(host string, suffixes []string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	for _, s := range suffixes {
		if h == s || strings.HasSuffix(h, "."+s) {
			return true
		}
	}
	return false
}

// EdgeConfigSnapshot holds the active Edge Turbo v4 runtime configuration.
type EdgeConfigSnapshot struct {
	Enabled      bool   `json:"enabled"`
	BaseURL      string `json:"baseUrl"`
	Token        string `json:"token"`
	VideoMode    string `json:"videoMode"` // off | smart | all
	CachedHosts  int    `json:"cachedHosts"`
	VideoHits    int64  `json:"videoHits"`
	FailoverHits int64  `json:"failoverHits"`
}

// EdgeStatusResult is returned by EdgePing.
type EdgeStatusResult struct {
	Enabled      bool   `json:"enabled"`
	BaseURL      string `json:"baseUrl"`
	VideoMode    string `json:"videoMode"`
	OK           bool   `json:"ok"`
	Colo         string `json:"colo"`
	Country      string `json:"country"`
	City         string `json:"city"`
	ISP          string `json:"isp"`
	LatencyMs    int64  `json:"latencyMs"`
	CachedHosts  int    `json:"cachedHosts"`
	VideoHits    int64  `json:"videoHits"`
	FailoverHits int64  `json:"failoverHits"`
	Error        string `json:"error,omitempty"`
}

// EdgeSpeedResult is returned by EdgeSpeedTest.
type EdgeSpeedResult struct {
	OK        bool    `json:"ok"`
	Bytes     int64   `json:"bytes"`
	ElapsedMs int64   `json:"elapsedMs"`
	MBps      float64 `json:"mbps"`
	Colo      string  `json:"colo"`
	Error     string  `json:"error,omitempty"`
}

// EdgePlatformProbe is one platform health check entry.
type EdgePlatformProbe struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Status int    `json:"status"`
	Ms     int64  `json:"ms"`
}

// EdgePlatformsResult is returned by EdgePlatformsHealth.
type EdgePlatformsResult struct {
	OK        bool                `json:"ok"`
	Colo      string              `json:"colo"`
	Platforms []EdgePlatformProbe `json:"platforms"`
	Error     string              `json:"error,omitempty"`
}

// EdgeExpandResult is returned by EdgeExpandShortLink.
type EdgeExpandResult struct {
	OK          bool   `json:"ok"`
	Input       string `json:"input"`
	Expanded    string `json:"expanded"`
	ExtractedID string `json:"extractedId"`
	Error       string `json:"error,omitempty"`
}

// GetEdgeConfig returns the current Edge Turbo v4 configuration.
func GetEdgeConfig() EdgeConfigSnapshot {
	edgeMu.RLock()
	en, base, tok, vm := edgeEnabled, edgeBaseURL, edgeToken, edgeVideoMode
	edgeMu.RUnlock()
	mediaDNSMu.RLock()
	n := len(mediaDNSCache)
	mediaDNSMu.RUnlock()
	return EdgeConfigSnapshot{
		Enabled:      en,
		BaseURL:      base,
		Token:        tok,
		VideoMode:    vm,
		CachedHosts:  n,
		VideoHits:    edgeVideoHits.Load(),
		FailoverHits: edgeFailoverHits.Load(),
	}
}

// SetEdgeConfig updates Edge Turbo v4 settings at runtime.
func SetEdgeConfig(enabled bool, baseURL, token, videoMode string) EdgeConfigSnapshot {
	cleaned := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if cleaned == "" {
		cleaned = DefaultEdgeBaseURL
	}
	vm := strings.ToLower(strings.TrimSpace(videoMode))
	switch vm {
	case "off", "smart", "all":
	default:
		vm = DefaultEdgeVideoMode
	}
	edgeMu.Lock()
	edgeEnabled = enabled
	edgeBaseURL = cleaned
	edgeHost = parseHost(cleaned)
	if token != "" {
		edgeToken = strings.TrimSpace(token)
	}
	edgeVideoMode = vm
	edgeMu.Unlock()
	return GetEdgeConfig()
}

func currentEdge() (bool, string, string) {
	edgeMu.RLock()
	defer edgeMu.RUnlock()
	return edgeEnabled, edgeBaseURL, edgeHost
}

func currentEdgeFull() (enabled bool, base, host, token, videoMode string) {
	edgeMu.RLock()
	defer edgeMu.RUnlock()
	return edgeEnabled, edgeBaseURL, edgeHost, edgeToken, edgeVideoMode
}

func attachEdgeToken(req *http.Request, token string) {
	if token != "" {
		req.Header.Set("X-Edge-Token", token)
	}
}

// canEdgeAccelerateMedia checks whether req is eligible for Edge Turbo v4 /media.
func canEdgeAccelerateMedia(req *http.Request) (proactive bool, allowFailover bool) {
	if req == nil || req.URL == nil {
		return false, false
	}
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		return false, false
	}
	enabled, base, eHost, _, vm := currentEdgeFull()
	if !enabled || base == "" || vm == "off" {
		return false, false
	}
	h := strings.ToLower(req.URL.Hostname())
	if h == "" || h == eHost || h == "localhost" || net.ParseIP(h) != nil {
		return false, false
	}
	if !hostMatchesSuffix(h, edgeMediaSuffixes) {
		return false, false
	}
	if vm == "all" {
		return true, true
	}
	// "smart": proactive for overseas/cross-ISP hosts, automatic failover for all whitelisted CDNs
	return hostMatchesSuffix(h, edgeOverseasMediaSuffixes), true
}

// doEdgeMediaFetch forwards a video Range/GET/HEAD request through Edge Turbo v4 /media.
func doEdgeMediaFetch(ctx context.Context, orig *http.Request, isFailover bool) (*http.Response, error) {
	_, base, _, tok, _ := currentEdgeFull()
	edgeURL := base + "/media?url=" + url.QueryEscape(orig.URL.String())
	eReq, err := http.NewRequestWithContext(ctx, orig.Method, edgeURL, nil)
	if err != nil {
		return nil, err
	}
	if rng := orig.Header.Get("Range"); rng != "" {
		eReq.Header.Set("Range", rng)
	}
	attachEdgeToken(eReq, tok)
	resp, err := edgeMediaClient.Do(eReq)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		resp.Body.Close()
		return nil, fmt.Errorf("edge media HTTP %d", resp.StatusCode)
	}
	if isFailover {
		edgeFailoverHits.Add(1)
	} else {
		edgeVideoHits.Add(1)
	}
	return resp, nil
}

// lookupViaEdgeDoH resolves a single hostname via /dns?name=...&type=A.
func lookupViaEdgeDoH(ctx context.Context, host string) []net.IP {
	enabled, base, eHost, tok, _ := currentEdgeFull()
	if !enabled || base == "" || strings.EqualFold(host, eHost) {
		return nil
	}
	reqCtx, cancel := context.WithTimeout(ctx, 1400*time.Millisecond)
	defer cancel()

	reqURL := base + "/dns?name=" + url.QueryEscape(host) + "&type=A"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil
	}
	attachEdgeToken(req, tok)
	resp, err := edgeHTTPClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var body struct {
		IPs []string `json:"ips"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body); err != nil {
		return nil
	}
	var out []net.IP
	for _, s := range body.IPs {
		if ip := net.ParseIP(strings.TrimSpace(s)); ip != nil {
			out = append(out, ip)
		}
	}
	return out
}

// PrewarmFromEdge fetches the core API & CDN DNS table in a single round-trip
// via /dns/batch and populates the shared in-memory DNS cache.
func PrewarmFromEdge(ctx context.Context) (count int, colo string, elapsedMs int64, err error) {
	enabled, base, _, tok, _ := currentEdgeFull()
	if !enabled || base == "" {
		return 0, "", 0, nil
	}
	t0 := time.Now()
	reqCtx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"/dns/batch", nil)
	if err != nil {
		return 0, "", 0, err
	}
	attachEdgeToken(req, tok)
	resp, err := edgeHTTPClient.Do(req)
	if err != nil {
		return 0, "", time.Since(t0).Milliseconds(), err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, "", time.Since(t0).Milliseconds(), fmt.Errorf("edge batch HTTP %d", resp.StatusCode)
	}
	var payload struct {
		OK      bool                `json:"ok"`
		Colo    string              `json:"colo"`
		TTL     int                 `json:"ttl"`
		Records map[string][]string `json:"records"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&payload); err != nil {
		return 0, "", time.Since(t0).Milliseconds(), err
	}
	ttl := mediaDNSTTL
	if payload.TTL >= 60 && payload.TTL <= 600 {
		ttl = time.Duration(payload.TTL) * time.Second
	}
	exp := time.Now().Add(ttl)
	// Avoid overwriting domestic China CDN cache entries with IPs resolved from
	// distant overseas Cloudflare PoPs (e.g. FRA/LHR/LAX). Domestic hosts are
	// prewarmed via local ISP DNS while overseas hosts use Edge DoH directly.
	overseasColo := payload.Colo != "" && !strings.HasPrefix(payload.Colo, "HKG") && !strings.HasPrefix(payload.Colo, "TPE") && !strings.HasPrefix(payload.Colo, "MFM") && !strings.HasPrefix(payload.Colo, "SIN")
	mediaDNSMu.Lock()
	for h, rawIPs := range payload.Records {
		lh := strings.ToLower(h)
		if overseasColo && isDomesticDNSHost(lh) {
			// Skip poisoning domestic hosts; only seed if local DNS hasn't cached it yet
			if _, exists := mediaDNSCache[lh]; exists {
				continue
			}
			go func(dom string) {
				lctx, lcancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer lcancel()
				if localIPs := lookupOSIPs(lctx, dom); len(localIPs) > 0 {
					mediaDNSMu.Lock()
					mediaDNSCache[dom] = cachedDNS{ips: localIPs, expiresAt: time.Now().Add(mediaDNSTTL)}
					mediaDNSMu.Unlock()
				}
			}(lh)
			count++
			continue
		}
		var ips []net.IP
		for _, s := range rawIPs {
			if ip := net.ParseIP(strings.TrimSpace(s)); ip != nil {
				ips = append(ips, ip)
			}
		}
		if len(ips) > 0 {
			mediaDNSCache[lh] = cachedDNS{ips: ips, expiresAt: exp}
			count++
		}
	}
	mediaDNSMu.Unlock()
	return count, payload.Colo, time.Since(t0).Milliseconds(), nil
}

// PrewarmFromEdgeAsync triggers a non-blocking cold-start batch DNS prewarm.
func PrewarmFromEdgeAsync() {
	go func() {
		_, _, _, _ = PrewarmFromEdge(context.Background())
	}()
}

// EdgePing probes /ping on the configured Edge Turbo v4 node.
func EdgePing(ctx context.Context) EdgeStatusResult {
	cfg := GetEdgeConfig()
	res := EdgeStatusResult{
		Enabled:      cfg.Enabled,
		BaseURL:      cfg.BaseURL,
		VideoMode:    cfg.VideoMode,
		CachedHosts:  cfg.CachedHosts,
		VideoHits:    cfg.VideoHits,
		FailoverHits: cfg.FailoverHits,
	}
	if cfg.BaseURL == "" {
		res.Error = "未配置边缘节点地址"
		return res
	}
	t0 := time.Now()
	reqCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, cfg.BaseURL+"/ping", nil)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	resp, err := edgeHTTPClient.Do(req)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer resp.Body.Close()
	res.LatencyMs = time.Since(t0).Milliseconds()
	if resp.StatusCode != http.StatusOK {
		res.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return res
	}
	var payload struct {
		OK      bool   `json:"ok"`
		Colo    string `json:"colo"`
		Country string `json:"country"`
		City    string `json:"city"`
		ISP     string `json:"isp"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<10)).Decode(&payload); err != nil {
		res.Error = err.Error()
		return res
	}
	res.OK = payload.OK
	res.Colo = payload.Colo
	res.Country = payload.Country
	res.City = payload.City
	res.ISP = payload.ISP
	return res
}

// EdgeSpeedTest measures real downlink throughput against /speed?kb=....
func EdgeSpeedTest(ctx context.Context, kb int) EdgeSpeedResult {
	if kb < 64 {
		kb = 512
	}
	if kb > 2048 {
		kb = 2048
	}
	_, base, _, tok, _ := currentEdgeFull()
	if base == "" {
		return EdgeSpeedResult{Error: "未配置边缘节点地址"}
	}
	t0 := time.Now()
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, fmt.Sprintf("%s/speed?kb=%d", base, kb), nil)
	if err != nil {
		return EdgeSpeedResult{Error: err.Error()}
	}
	attachEdgeToken(req, tok)
	resp, err := edgeHTTPClient.Do(req)
	if err != nil {
		return EdgeSpeedResult{Error: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return EdgeSpeedResult{Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return EdgeSpeedResult{Error: err.Error()}
	}
	elapsed := time.Since(t0)
	sec := elapsed.Seconds()
	if sec <= 0.001 {
		sec = 0.001
	}
	return EdgeSpeedResult{
		OK:        true,
		Bytes:     n,
		ElapsedMs: elapsed.Milliseconds(),
		MBps:      (float64(n) / (1024.0 * 1024.0)) / sec,
		Colo:      resp.Header.Get("X-Edge-Colo"),
	}
}

// EdgePlatformsHealth queries /platforms/health on the Edge Turbo v4 node.
func EdgePlatformsHealth(ctx context.Context) EdgePlatformsResult {
	_, base, _, tok, _ := currentEdgeFull()
	if base == "" {
		return EdgePlatformsResult{Error: "未配置边缘节点地址"}
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"/platforms/health", nil)
	if err != nil {
		return EdgePlatformsResult{Error: err.Error()}
	}
	attachEdgeToken(req, tok)
	resp, err := edgeHTTPClient.Do(req)
	if err != nil {
		return EdgePlatformsResult{Error: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return EdgePlatformsResult{Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	var out EdgePlatformsResult
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil {
		return EdgePlatformsResult{Error: err.Error()}
	}
	return out
}

// EdgeExpandShortLink expands a Douyin/Bili/YouTube/TikTok share link via /expand.
func EdgeExpandShortLink(ctx context.Context, raw string) EdgeExpandResult {
	_, base, _, tok, _ := currentEdgeFull()
	if base == "" {
		return EdgeExpandResult{Error: "未配置边缘节点地址"}
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"/expand?url="+url.QueryEscape(raw), nil)
	if err != nil {
		return EdgeExpandResult{Error: err.Error()}
	}
	attachEdgeToken(req, tok)
	resp, err := edgeHTTPClient.Do(req)
	if err != nil {
		return EdgeExpandResult{Error: err.Error()}
	}
	defer resp.Body.Close()
	var out EdgeExpandResult
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil {
		return EdgeExpandResult{Error: err.Error()}
	}
	return out
}
