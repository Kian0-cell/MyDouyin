package media

import (
	"context"
	"crypto/tls"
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

	"douyin/internal/netproxy"
)

// Built-in Cloudflare Workers Edge Turbo v5 node.
// DefaultEdgeToken is intentionally empty (passwordless direct access).
// Release builds or private self-hosted deployments can still set it via
// MYDOUYIN_EDGE_TOKEN, settings.json, or -ldflags.
const (
	DefaultEdgeBaseURL   = "https://edge.661299.xyz"
	DefaultEdgeVideoMode = "smart" // "off" | "smart" | "all"

	edgeCircuitFailLimit = 2
	edgeCircuitCooldown  = 45 * time.Second
	edgeSlowThresholdMs  = 1400
)

var DefaultEdgeToken = ""

var (
	edgeMu        sync.RWMutex
	edgeEnabled   = true
	edgeBaseURL   = initEdgeBaseURL()
	edgeToken     = initEdgeToken()
	edgeVideoMode = DefaultEdgeVideoMode
	edgeOptIP     = initEdgeOptIP() // optional Cloudflare preferred IP/host for Mainland China direct low-latency routing
	edgeProxyURL  *url.URL          // optional overseas/system proxy URL for reaching CF when VPN is active
	edgeHost      = parseHost(edgeBaseURL)

	// Automatic circuit breaker state: prevents CF packet loss or Mainland
	// peak-hour congestion from ever slowing down playback.
	edgeHealthMu       sync.Mutex
	edgeConsecFails    int
	edgeTrippedUntil   time.Time
	edgeLastLatencyMs  int64

	edgeVideoHits    atomic.Int64
	edgeFailoverHits atomic.Int64

	// Whitelisted hosts matching Edge Turbo v5 /media allowlist.
	edgeMediaSuffixes = []string{
		"douyinvod.com", "douyincdn.com", "zjcdn.com", "bytecdn.cn", "snssdk.com", "ixigua.com",
		"bilivideo.com", "bilivideo.cn", "akamaized.net", "hdslb.com",
		"googlevideo.com",
		"tiktokcdn.com", "tiktokcdn-us.com", "tiktokv.com",
		"fqnovelvod.com", "fqnovel.com",
		"rr.tv", "rrsp.com",
	}

	// Overseas / cross-ISP media hosts eligible for proactive hedged racing.
	edgeOverseasMediaSuffixes = []string{
		"googlevideo.com",
		"tiktokcdn.com", "tiktokcdn-us.com", "tiktokv.com",
		"akamaized.net",
	}

	edgeRawDialer = &net.Dialer{
		Timeout:   2800 * time.Millisecond,
		KeepAlive: 30 * time.Second,
	}

	// Dynamic transport supporting optional Cloudflare preferred IP (keeping TLS SNI
	// intact) and transparent proxy awareness when VPN is enabled.
	edgeTransport = &http.Transport{
		Proxy:               edgeProxyFunc,
		DialContext:         edgeDialContext,
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 3500 * time.Millisecond,
		ReadBufferSize:      64 << 10,
		WriteBufferSize:     64 << 10,
	}

	edgeHTTPClient = &http.Client{
		Transport: edgeTransport,
		Timeout:   10 * time.Second,
	}

	// Streaming client for /media without whole-request timeout (idleBody guards stalls).
	edgeMediaClient = &http.Client{
		Transport: edgeTransport,
	}
)

func edgeProxyFunc(req *http.Request) (*url.URL, error) {
	edgeMu.RLock()
	optIP := edgeOptIP
	pURL := edgeProxyURL
	edgeMu.RUnlock()
	// When user explicitly configured a Cloudflare preferred IP, dial it direct
	// (bypassing VPN so Mainland traffic hits the chosen low-latency CF PoP directly).
	if optIP != "" {
		return nil, nil
	}
	if pURL != nil {
		return pURL, nil
	}
	return (*netproxy.Resolver)(nil).Proxy(req)
}

func edgeDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return edgeRawDialer.DialContext(ctx, network, addr)
	}
	edgeMu.RLock()
	eHost := edgeHost
	optIP := edgeOptIP
	edgeMu.RUnlock()
	if optIP != "" && strings.EqualFold(host, eHost) {
		return edgeRawDialer.DialContext(ctx, network, net.JoinHostPort(optIP, port))
	}
	return edgeRawDialer.DialContext(ctx, network, addr)
}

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

func initEdgeOptIP() string {
	return strings.TrimSpace(os.Getenv("MYDOUYIN_EDGE_OPT_IP"))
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

func edgeIsHealthy() bool {
	edgeHealthMu.Lock()
	defer edgeHealthMu.Unlock()
	if edgeTrippedUntil.IsZero() {
		return true
	}
	return time.Now().After(edgeTrippedUntil)
}

func edgeCircuitRemainingSec() int {
	edgeHealthMu.Lock()
	defer edgeHealthMu.Unlock()
	if edgeTrippedUntil.IsZero() {
		return 0
	}
	rem := time.Until(edgeTrippedUntil)
	if rem <= 0 {
		return 0
	}
	return int(rem.Seconds()) + 1
}

func recordEdgeSuccess(latencyMs int64) {
	edgeHealthMu.Lock()
	edgeLastLatencyMs = latencyMs
	if latencyMs > edgeSlowThresholdMs {
		edgeConsecFails++
		if edgeConsecFails >= edgeCircuitFailLimit {
			edgeTrippedUntil = time.Now().Add(edgeCircuitCooldown)
		}
	} else {
		edgeConsecFails = 0
		edgeTrippedUntil = time.Time{}
	}
	edgeHealthMu.Unlock()
}

func recordEdgeFailure() {
	edgeHealthMu.Lock()
	edgeConsecFails++
	if edgeConsecFails >= edgeCircuitFailLimit {
		edgeTrippedUntil = time.Now().Add(edgeCircuitCooldown)
	}
	edgeHealthMu.Unlock()
}

func resetEdgeHealth() {
	edgeHealthMu.Lock()
	edgeConsecFails = 0
	edgeTrippedUntil = time.Time{}
	edgeHealthMu.Unlock()
}

// EdgeConfigSnapshot holds the active Edge Turbo v5 runtime configuration.
type EdgeConfigSnapshot struct {
	Enabled        bool   `json:"enabled"`
	BaseURL        string `json:"baseUrl"`
	Token          string `json:"token"`
	OptIP          string `json:"optIp"`
	VideoMode      string `json:"videoMode"` // off | smart | all
	CachedHosts    int    `json:"cachedHosts"`
	VideoHits      int64  `json:"videoHits"`
	FailoverHits   int64  `json:"failoverHits"`
	CircuitOpenSec int    `json:"circuitOpenSec"`
	LastLatencyMs  int64  `json:"lastLatencyMs"`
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

// GetEdgeConfig returns the current Edge Turbo v5 configuration.
func GetEdgeConfig() EdgeConfigSnapshot {
	edgeMu.RLock()
	en, base, tok, opt, vm := edgeEnabled, edgeBaseURL, edgeToken, edgeOptIP, edgeVideoMode
	edgeMu.RUnlock()
	mediaDNSMu.RLock()
	n := len(mediaDNSCache)
	mediaDNSMu.RUnlock()
	edgeHealthMu.Lock()
	lastMs := edgeLastLatencyMs
	edgeHealthMu.Unlock()
	return EdgeConfigSnapshot{
		Enabled:        en,
		BaseURL:        base,
		Token:          tok,
		OptIP:          opt,
		VideoMode:      vm,
		CachedHosts:    n,
		VideoHits:      edgeVideoHits.Load(),
		FailoverHits:   edgeFailoverHits.Load(),
		CircuitOpenSec: edgeCircuitRemainingSec(),
		LastLatencyMs:  lastMs,
	}
}

// SetEdgeConfig updates Edge Turbo v5 settings at runtime.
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
	edgeToken = strings.TrimSpace(token)
	edgeVideoMode = vm
	edgeMu.Unlock()
	resetEdgeHealth()
	edgeTransport.CloseIdleConnections()
	return GetEdgeConfig()
}

// SetEdgeOptIP configures an optional Cloudflare preferred IP/hostname so
// Mainland users can reach edgeBaseURL with low latency without a VPN.
func SetEdgeOptIP(optIP string) {
	cleaned := strings.TrimSpace(optIP)
	edgeMu.Lock()
	changed := edgeOptIP != cleaned
	edgeOptIP = cleaned
	if cleaned != "" && edgeHost != "" {
		edgeTransport.TLSClientConfig = &tls.Config{ServerName: edgeHost}
	} else {
		edgeTransport.TLSClientConfig = nil
	}
	edgeMu.Unlock()
	if changed {
		resetEdgeHealth()
		edgeTransport.CloseIdleConnections()
	}
}

// SetEdgeProxy updates the proxy used by Edge Turbo v5 when communicating with
// Cloudflare (empty string falls back to environment proxy).
func SetEdgeProxy(rawProxy string) {
	raw := strings.TrimSpace(rawProxy)
	var parsed *url.URL
	if raw != "" {
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			parsed = u
		}
	}
	edgeMu.Lock()
	edgeProxyURL = parsed
	edgeMu.Unlock()
	resetEdgeHealth()
	edgeTransport.CloseIdleConnections()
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

// edgeMediaPlan computes how fetch() should combine direct/proxy and Edge Turbo v5:
//   - raceDelay >= 0: start direct first, and if direct has not returned response
//     headers after raceDelay, launch Edge /media concurrently (first 2xx wins!).
//   - raceDelay < 0: pure direct/proxy first (zero Edge latency overhead).
//   - allowFailover: if direct fails or returns 403/5xx, automatically retry via Edge.
//
// Crucially, domestic CDNs are NEVER forced serially through overseas Cloudflare:
// even in "all" mode they start direct immediately and only hedge to Edge if
// direct stalls past 280ms, guaranteeing playback is NEVER slower than direct.
func edgeMediaPlan(req *http.Request) (raceDelay time.Duration, allowFailover bool) {
	if req == nil || req.URL == nil {
		return -1, false
	}
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		return -1, false
	}
	enabled, base, eHost, _, vm := currentEdgeFull()
	if !enabled || base == "" || vm == "off" {
		return -1, false
	}
	h := strings.ToLower(req.URL.Hostname())
	if h == "" || h == eHost || h == "localhost" || net.ParseIP(h) != nil {
		return -1, false
	}
	if !hostMatchesSuffix(h, edgeMediaSuffixes) {
		return -1, false
	}
	healthy := edgeIsHealthy()
	isOverseas := hostMatchesSuffix(h, edgeOverseasMediaSuffixes)
	if !healthy {
		// Circuit breaker open: zero overhead on normal path; still allow failover on hard error.
		return -1, true
	}
	if isOverseas {
		// Overseas video: short 80ms head-start for proxy/direct, then concurrent race with Edge.
		return 80 * time.Millisecond, true
	}
	if vm == "all" {
		// Domestic CDN in "all" mode: direct starts first; hedge to Edge only if TTFB > 280ms!
		return 280 * time.Millisecond, true
	}
	// Domestic CDN in "smart" mode: pure fast-DNS direct, Edge only on failure/403/5xx.
	return -1, true
}

// doEdgeMediaFetch forwards a video Range/GET/HEAD request through Edge Turbo v5 /media,
// preserving Referer and User-Agent so Bilibili/Douyin CDNs never return 403.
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
	if ref := orig.Header.Get("Referer"); ref != "" {
		eReq.Header.Set("X-Orig-Referer", ref)
	}
	if ua := orig.Header.Get("User-Agent"); ua != "" {
		eReq.Header.Set("X-Orig-UA", ua)
	}
	attachEdgeToken(eReq, tok)

	t0 := time.Now()
	resp, err := edgeMediaClient.Do(eReq)
	if err != nil {
		if ctx.Err() == nil {
			recordEdgeFailure()
		}
		return nil, err
	}
	if resp.StatusCode >= 400 {
		resp.Body.Close()
		recordEdgeFailure()
		return nil, fmt.Errorf("edge media HTTP %d", resp.StatusCode)
	}
	recordEdgeSuccess(time.Since(t0).Milliseconds())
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
	if !enabled || base == "" || strings.EqualFold(host, eHost) || !edgeIsHealthy() {
		return nil
	}
	reqCtx, cancel := context.WithTimeout(ctx, 1300*time.Millisecond)
	defer cancel()

	reqURL := base + "/dns?name=" + url.QueryEscape(host) + "&type=A"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil
	}
	attachEdgeToken(req, tok)
	t0 := time.Now()
	resp, err := edgeHTTPClient.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			recordEdgeFailure()
		}
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		recordEdgeFailure()
		return nil
	}
	recordEdgeSuccess(time.Since(t0).Milliseconds())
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

// PrewarmFromEdge prewarms domestic core hosts via Mainland direct DoH
// (AliDNS + DNSPod) and overseas hosts via /dns/batch in parallel.
func PrewarmFromEdge(ctx context.Context) (count int, colo string, elapsedMs int64, err error) {
	enabled, base, _, tok, _ := currentEdgeFull()
	if !enabled || base == "" {
		return 0, "", 0, nil
	}
	t0 := time.Now()

	// Always prewarm domestic China core hosts via local Mainland DoH in parallel!
	domesticCore := []string{
		"www.douyin.com", "v26-web.douyinvod.com", "p3-pc.douyinpic.com",
		"api.bilibili.com", "upos-sz-mirrorcos.bilivideo.com", "i0.hdslb.com",
	}
	var domCount atomic.Int32
	var wg sync.WaitGroup
	for _, dom := range domesticCore {
		wg.Add(1)
		go func(h string) {
			defer wg.Done()
			dCtx, dCancel := context.WithTimeout(ctx, 1800*time.Millisecond)
			defer dCancel()
			if ips := lookupDomesticFast(dCtx, h); len(ips) > 0 {
				mediaDNSMu.Lock()
				mediaDNSCache[h] = cachedDNS{ips: ips, expiresAt: time.Now().Add(mediaDNSTTL)}
				mediaDNSMu.Unlock()
				domCount.Add(1)
			}
		}(dom)
	}

	reqCtx, cancel := context.WithTimeout(ctx, 3200*time.Millisecond)
	defer cancel()
	req, reqErr := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"/dns/batch", nil)
	if reqErr != nil {
		wg.Wait()
		return int(domCount.Load()), "", time.Since(t0).Milliseconds(), reqErr
	}
	attachEdgeToken(req, tok)
	resp, doErr := edgeHTTPClient.Do(req)
	if doErr != nil {
		recordEdgeFailure()
		wg.Wait()
		if domCount.Load() > 0 {
			return int(domCount.Load()), "本地极速DNS", time.Since(t0).Milliseconds(), nil
		}
		return 0, "", time.Since(t0).Milliseconds(), doErr
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		recordEdgeFailure()
		wg.Wait()
		return int(domCount.Load()), "", time.Since(t0).Milliseconds(), fmt.Errorf("edge batch HTTP %d", resp.StatusCode)
	}
	recordEdgeSuccess(time.Since(t0).Milliseconds())
	var payload struct {
		OK      bool                `json:"ok"`
		Colo    string              `json:"colo"`
		TTL     int                 `json:"ttl"`
		Records map[string][]string `json:"records"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&payload); err != nil {
		wg.Wait()
		return int(domCount.Load()), "", time.Since(t0).Milliseconds(), err
	}
	ttl := mediaDNSTTL
	if payload.TTL >= 60 && payload.TTL <= 600 {
		ttl = time.Duration(payload.TTL) * time.Second
	}
	exp := time.Now().Add(ttl)
	wg.Wait()
	mediaDNSMu.Lock()
	for h, rawIPs := range payload.Records {
		lh := strings.ToLower(h)
		if isDomesticDNSHost(lh) {
			// Domestic hosts are already seeded by Mainland AliDNS/DNSPod; never overwrite with overseas PoP IPs.
			if _, exists := mediaDNSCache[lh]; exists {
				continue
			}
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
	return count + int(domCount.Load()), payload.Colo, time.Since(t0).Milliseconds(), nil
}

// PrewarmFromEdgeAsync triggers a non-blocking cold-start batch DNS prewarm.
func PrewarmFromEdgeAsync() {
	go func() {
		_, _, _, _ = PrewarmFromEdge(context.Background())
	}()
}

// EdgePing probes /ping on the configured Edge Turbo v5 node.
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
		recordEdgeFailure()
		res.Error = err.Error()
		return res
	}
	defer resp.Body.Close()
	res.LatencyMs = time.Since(t0).Milliseconds()
	if resp.StatusCode != http.StatusOK {
		recordEdgeFailure()
		res.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return res
	}
	recordEdgeSuccess(res.LatencyMs)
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

// EdgePlatformsHealth queries /platforms/health on the Edge Turbo v5 node.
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
