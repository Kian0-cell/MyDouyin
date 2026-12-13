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
	edgeOptIP     = initEdgeOptIP() // optional manual Cloudflare preferred IP/host
	edgeAutoIP    string            // dynamically discovered fastest global Anycast IP (never hardcoded to one region)
	edgeAutoColo  string            // active Cloudflare PoP IATA code (e.g. HKG, NRT, FRA, SEA)
	edgeCountry   string            // detected client country code from CF (e.g. CN, DE, JP, US)
	edgeCrossOcn  bool              // true when CF Anycast detoured client across ocean (e.g. CN -> SEA)
	edgeProxyURL  *url.URL          // optional overseas/system proxy URL for reaching CF when VPN is active
	edgeHost      = parseHost(edgeBaseURL)

	// Automatic circuit breaker state: prevents CF packet loss or Mainland
	// peak-hour congestion from ever slowing down playback.
	edgeHealthMu       sync.Mutex
	edgeConsecFails    int
	edgeTrippedUntil   time.Time
	edgeLastLatencyMs  int64

	edgeVideoHits    atomic.Int64
	edgeCacheHits    atomic.Int64
	edgeFailoverHits atomic.Int64

	edgePrewarmMu   sync.Mutex
	edgePrewarmSeen = map[string]time.Time{}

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

	// Diverse Cloudflare global Anycast entry IPs across multiple BGP prefixes.
	// Every IP below is global Anycast (NOT tied to a single country): a German
	// user probing them hits FRA/AMS, a Japanese user hits NRT/KIX, and a
	// Mainland China user automatically discovers whichever prefix peers to
	// HKG/SIN/NRT instead of being dumped onto US West (SEA/LAX).
	cloudflareAnycastCandidates = []string{
		"104.16.132.229",
		"104.17.25.14",
		"104.18.32.7",
		"104.19.193.29",
		"104.21.16.1",
		"104.22.0.1",
		"104.24.0.1",
		"104.26.10.228",
		"162.159.135.42",
		"162.159.192.1",
		"172.64.32.1",
		"172.66.40.1",
		"172.67.128.1",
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
	// Manual preferred IP dials direct (bypassing VPN).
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
	autoIP := edgeAutoIP
	edgeMu.RUnlock()
	targetIP := optIP
	if targetIP == "" {
		targetIP = autoIP
	}
	if targetIP != "" && strings.EqualFold(host, eHost) {
		return edgeRawDialer.DialContext(ctx, network, net.JoinHostPort(targetIP, port))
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
	AutoIP         string `json:"autoIp"`
	ActiveColo     string `json:"activeColo"`
	ClientCountry  string `json:"clientCountry"`
	CrossOcean     bool   `json:"crossOcean"`
	VideoMode      string `json:"videoMode"` // off | smart | all
	CachedHosts    int    `json:"cachedHosts"`
	VideoHits      int64  `json:"videoHits"`
	CacheHits      int64  `json:"cacheHits"`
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
	CrossOcean   bool   `json:"crossOcean"`
	ActiveIP     string `json:"activeIp,omitempty"`
	LatencyMs    int64  `json:"latencyMs"`
	CachedHosts  int    `json:"cachedHosts"`
	VideoHits    int64  `json:"videoHits"`
	FailoverHits int64  `json:"failoverHits"`
	Error        string `json:"error,omitempty"`
}

// EdgeAutoSelectResult summarizes a dynamic global Anycast PoP race.
type EdgeAutoSelectResult struct {
	OK             bool   `json:"ok"`
	SelectedIP     string `json:"selectedIp"`
	SelectedColo   string `json:"selectedColo"`
	SelectedMs     int64  `json:"selectedMs"`
	CrossOcean     bool   `json:"crossOcean"`
	DefaultColo    string `json:"defaultColo"`
	DefaultMs      int64  `json:"defaultMs"`
	ClientCountry  string `json:"clientCountry"`
	UsedDefaultDNS bool   `json:"usedDefaultDns"`
	TestedCount    int    `json:"testedCount"`
	Error          string `json:"error,omitempty"`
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
	en, base, tok, opt, autoIP, colo, country, cross, vm :=
		edgeEnabled, edgeBaseURL, edgeToken, edgeOptIP, edgeAutoIP, edgeAutoColo, edgeCountry, edgeCrossOcn, edgeVideoMode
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
		AutoIP:         autoIP,
		ActiveColo:     colo,
		ClientCountry:  country,
		CrossOcean:     cross,
		VideoMode:      vm,
		CachedHosts:    n,
		VideoHits:      edgeVideoHits.Load(),
		CacheHits:      edgeCacheHits.Load(),
		FailoverHits:   edgeFailoverHits.Load(),
		CircuitOpenSec: edgeCircuitRemainingSec(),
		LastLatencyMs:  lastMs,
	}
}

func recordEdgePoPInfo(colo, country string, crossOcean bool) {
	if colo == "" && country == "" {
		return
	}
	edgeMu.Lock()
	if colo != "" {
		edgeAutoColo = strings.ToUpper(strings.TrimSpace(colo))
	}
	if country != "" {
		edgeCountry = strings.ToUpper(strings.TrimSpace(country))
	}
	edgeCrossOcn = crossOcean
	edgeMu.Unlock()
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
	hostChanged := edgeHost != parseHost(cleaned)
	edgeEnabled = enabled
	edgeBaseURL = cleaned
	edgeHost = parseHost(cleaned)
	edgeToken = strings.TrimSpace(token)
	edgeVideoMode = vm
	if hostChanged {
		edgeAutoIP = ""
		edgeAutoColo = ""
		edgeCrossOcn = false
	}
	edgeMu.Unlock()
	resetEdgeHealth()
	edgeTransport.CloseIdleConnections()
	return GetEdgeConfig()
}

// SetEdgeOptIP configures an optional manual Cloudflare preferred IP/hostname.
// Leaving it empty restores automatic global Anycast nearest-PoP routing.
func SetEdgeOptIP(optIP string) {
	cleaned := strings.TrimSpace(optIP)
	edgeMu.Lock()
	changed := edgeOptIP != cleaned
	edgeOptIP = cleaned
	if cleaned != "" {
		// Manual IP takes precedence; clear auto-selected IP so status stays unambiguous.
		edgeAutoIP = ""
	}
	edgeMu.Unlock()
	if changed {
		resetEdgeHealth()
		edgeTransport.CloseIdleConnections()
	}
}

// SetEdgeProxy updates the proxy used by Edge Turbo v5 when communicating with
// Cloudflare (empty string falls back to system/environment proxy).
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
	// Network path changed (VPN toggled/switched): clear cached auto Anycast IP
	// so the new network's nearest PoP is discovered cleanly.
	edgeAutoIP = ""
	edgeCrossOcn = false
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
		// Cross-ocean hairpin guard: if the user is in Mainland China and CF Anycast
		// still landed across the Pacific (e.g. Seattle SEA), NEVER detour domestic
		// China CDNs (Douyin/Bili/Hongguo) through a US PoP even in "all" mode.
		edgeMu.RLock()
		isCN := edgeCountry == "CN"
		cross := edgeCrossOcn
		edgeMu.RUnlock()
		if isCN && cross {
			return -1, true
		}
		// Domestic CDN in "all" mode with a nearby PoP: direct starts first; hedge to Edge only if TTFB > 280ms!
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
	if c := resp.Header.Get("X-Edge-Colo"); c != "" {
		recordEdgePoPInfo(c, resp.Header.Get("X-Edge-Country"), resp.Header.Get("X-Edge-Cross-Ocean") == "1")
	}
	if strings.EqualFold(resp.Header.Get("X-Edge-Cache"), "HIT") {
		edgeCacheHits.Add(1)
	}
	if isFailover {
		edgeFailoverHits.Add(1)
	} else {
		edgeVideoHits.Add(1)
	}
	return resp, nil
}

// PrewarmEdgeMediaAsync asynchronously asks Edge Turbo v5.2 (/media/prewarm)
// to cache the first 2x4MB (8MB) aligned blocks of an upcoming video into
// Cloudflare's edge cache while the current video is playing. Only fires when
// edgeMediaPlan indicates Edge will actively race this stream (never wastes
// bandwidth on China domestic streams when detoured across the ocean).
func PrewarmEdgeMediaAsync(rawURL string, headers map[string]string) {
	if rawURL == "" {
		return
	}
	probeReq, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return
	}
	raceDelay, _ := edgeMediaPlan(probeReq)
	if raceDelay < 0 {
		return
	}
	now := time.Now()
	edgePrewarmMu.Lock()
	if exp, ok := edgePrewarmSeen[rawURL]; ok && now.Before(exp) {
		edgePrewarmMu.Unlock()
		return
	}
	if len(edgePrewarmSeen) > 128 {
		for k, exp := range edgePrewarmSeen {
			if now.After(exp) {
				delete(edgePrewarmSeen, k)
			}
		}
		if len(edgePrewarmSeen) > 128 {
			clear(edgePrewarmSeen)
		}
	}
	edgePrewarmSeen[rawURL] = now.Add(60 * time.Second)
	edgePrewarmMu.Unlock()

	_, base, _, tok, _ := currentEdgeFull()
	if base == "" {
		return
	}
	var ref, ua string
	for k, v := range headers {
		switch strings.ToLower(k) {
		case "referer":
			ref = v
		case "user-agent":
			ua = v
		}
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
		defer cancel()
		prewarmURL := fmt.Sprintf("%s/media/prewarm?chunks=2&size=%d&url=%s", base, directRangeBlockSize, url.QueryEscape(rawURL))
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, prewarmURL, nil)
		if err != nil {
			return
		}
		if ref != "" {
			req.Header.Set("X-Orig-Referer", ref)
		}
		if ua != "" {
			req.Header.Set("X-Orig-UA", ua)
		}
		attachEdgeToken(req, tok)
		resp, err := edgeHTTPClient.Do(req)
		if err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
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
		OK         bool                `json:"ok"`
		Colo       string              `json:"colo"`
		Country    string              `json:"country"`
		CrossOcean bool                `json:"crossOcean"`
		TTL        int                 `json:"ttl"`
		Records    map[string][]string `json:"records"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&payload); err != nil {
		wg.Wait()
		return int(domCount.Load()), "", time.Since(t0).Milliseconds(), err
	}
	recordEdgePoPInfo(payload.Colo, payload.Country, payload.CrossOcean)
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

// PrewarmFromEdgeAsync triggers a non-blocking cold-start batch DNS prewarm
// plus dynamic global nearest-PoP discovery (when no manual preferred IP is set).
func PrewarmFromEdgeAsync() {
	go func() {
		// First discover the nearest Cloudflare Anycast PoP dynamically (zero region lock).
		optCtx, optCancel := context.WithTimeout(context.Background(), 4*time.Second)
		_ = AutoSelectNearestEdge(optCtx)
		optCancel()
		_, _, _, _ = PrewarmFromEdge(context.Background())
	}()
}

type edgeProbeOutcome struct {
	ip         string
	ok         bool
	colo       string
	country    string
	crossOcean bool
	latencyMs  int64
}

func probeEdgeViaIP(ctx context.Context, base, eHost, candidateIP string) edgeProbeOutcome {
	out := edgeProbeOutcome{ip: candidateIP}
	pCtx, cancel := context.WithTimeout(ctx, 2200*time.Millisecond)
	defer cancel()

	tr := &http.Transport{
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 1800 * time.Millisecond,
		DisableKeepAlives:   true,
	}
	if candidateIP != "" {
		// Direct TLS dial to this Anycast IP while preserving exact SNI (eHost).
		tr.DialContext = func(dCtx context.Context, network, addr string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(addr)
			if err != nil {
				port = "443"
			}
			d := &net.Dialer{Timeout: 1600 * time.Millisecond}
			return d.DialContext(dCtx, network, net.JoinHostPort(candidateIP, port))
		}
		tr.TLSClientConfig = &tls.Config{ServerName: eHost}
	} else {
		tr.Proxy = edgeProxyFunc
		tr.DialContext = edgeRawDialer.DialContext
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{Transport: tr}
	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, base+"/ping", nil)
	if err != nil {
		return out
	}
	t0 := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return out
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out
	}
	var payload struct {
		OK         bool   `json:"ok"`
		Colo       string `json:"colo"`
		Country    string `json:"country"`
		CrossOcean bool   `json:"crossOcean"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&payload); err != nil || !payload.OK {
		return out
	}
	out.ok = true
	out.colo = strings.ToUpper(strings.TrimSpace(payload.Colo))
	out.country = strings.ToUpper(strings.TrimSpace(payload.Country))
	out.crossOcean = payload.CrossOcean
	out.latencyMs = time.Since(t0).Milliseconds()
	return out
}

// AutoSelectNearestEdge dynamically discovers the fastest / nearest Cloudflare
// Anycast PoP for the user's CURRENT location & network (Germany -> FRA,
// HK/China -> HKG/NRT/SIN, US -> SJC, etc.) with zero hardcoded region lock.
//
// If default Anycast DNS is already fast (< 110ms) and local (not cross-ocean),
// or if a proxy/manual IP is active, it immediately keeps the default route.
// Otherwise it races Cloudflare's global Anycast entry prefixes concurrently
// and locks onto the closest non-cross-ocean PoP automatically.
func AutoSelectNearestEdge(ctx context.Context) EdgeAutoSelectResult {
	enabled, base, eHost, _, _ := currentEdgeFull()
	if !enabled || base == "" || eHost == "" {
		return EdgeAutoSelectResult{Error: "边缘加速未启用"}
	}
	edgeMu.RLock()
	manualIP := edgeOptIP
	explicitProxy := edgeProxyURL
	edgeMu.RUnlock()

	// If user manually locked a preferred IP, respect it.
	if manualIP != "" {
		st := EdgePing(ctx)
		return EdgeAutoSelectResult{
			OK:            st.OK,
			SelectedIP:    manualIP,
			SelectedColo:  st.Colo,
			SelectedMs:    st.LatencyMs,
			CrossOcean:    st.CrossOcean,
			ClientCountry: st.Country,
			TestedCount:   1,
			Error:         st.Error,
		}
	}

	// Step 1: Probe default Anycast DNS first.
	def := probeEdgeViaIP(ctx, base, eHost, "")
	if def.ok {
		recordEdgePoPInfo(def.colo, def.country, def.crossOcean)
	}

	// Check whether an active proxy (explicit or OS system proxy) is routing CF traffic.
	hasProxy := explicitProxy != nil
	if !hasProxy {
		if testReq, err := http.NewRequest(http.MethodGet, base+"/ping", nil); err == nil {
			if p, err := (*netproxy.Resolver)(nil).Proxy(testReq); err == nil && p != nil {
				hasProxy = true
			}
		}
	}

	// If proxy is active OR default Anycast already gave a fast local PoP (<110ms, non cross-ocean),
	// keep default Anycast DNS untouched! (e.g. Germany -> FRA 18ms, VPN HK -> HKG 25ms)
	if hasProxy || (def.ok && !def.crossOcean && def.latencyMs < 110) {
		edgeMu.Lock()
		edgeAutoIP = ""
		edgeMu.Unlock()
		edgeTransport.CloseIdleConnections()
		if !def.ok {
			return EdgeAutoSelectResult{UsedDefaultDNS: true, TestedCount: 1, Error: "默认节点不可达"}
		}
		return EdgeAutoSelectResult{
			OK:             true,
			SelectedColo:   def.colo,
			SelectedMs:     def.latencyMs,
			CrossOcean:     def.crossOcean,
			DefaultColo:    def.colo,
			DefaultMs:      def.latencyMs,
			ClientCountry:  def.country,
			UsedDefaultDNS: true,
			TestedCount:    1,
		}
	}

	// Step 2: Default Anycast was slow or detoured across the ocean (e.g. CN Free-tier -> SEA).
	// Race diverse global Cloudflare Anycast prefixes concurrently to find a closer PoP!
	results := make([]edgeProbeOutcome, len(cloudflareAnycastCandidates))
	var wg sync.WaitGroup
	for i, ip := range cloudflareAnycastCandidates {
		wg.Add(1)
		go func(idx int, cand string) {
			defer wg.Done()
			results[idx] = probeEdgeViaIP(ctx, base, eHost, cand)
		}(i, ip)
	}
	wg.Wait()

	best := def
	foundBetter := false
	for _, r := range results {
		if !r.ok {
			continue
		}
		if !best.ok {
			best = r
			foundBetter = true
			continue
		}
		// Strongly prefer a nearby PoP (non cross-ocean) over a cross-ocean detour (e.g. HKG/SIN/NRT over SEA).
		if best.crossOcean && !r.crossOcean {
			best = r
			foundBetter = true
			continue
		}
		if best.crossOcean == r.crossOcean && r.latencyMs+25 < best.latencyMs {
			best = r
			foundBetter = true
		}
	}

	if !best.ok {
		return EdgeAutoSelectResult{
			DefaultColo: def.colo,
			DefaultMs:   def.latencyMs,
			TestedCount: 1 + len(cloudflareAnycastCandidates),
			Error:       "所有 Anycast 节点探测失败",
		}
	}

	if foundBetter && best.ip != "" {
		edgeMu.Lock()
		edgeAutoIP = best.ip
		edgeAutoColo = best.colo
		if best.country != "" {
			edgeCountry = best.country
		}
		edgeCrossOcn = best.crossOcean
		edgeMu.Unlock()
		resetEdgeHealth()
		edgeTransport.CloseIdleConnections()
	} else {
		edgeMu.Lock()
		edgeAutoIP = ""
		edgeMu.Unlock()
		edgeTransport.CloseIdleConnections()
	}

	return EdgeAutoSelectResult{
		OK:             true,
		SelectedIP:     best.ip,
		SelectedColo:   best.colo,
		SelectedMs:     best.latencyMs,
		CrossOcean:     best.crossOcean,
		DefaultColo:    def.colo,
		DefaultMs:      def.latencyMs,
		ClientCountry:  best.country,
		UsedDefaultDNS: !foundBetter || best.ip == "",
		TestedCount:    1 + len(cloudflareAnycastCandidates),
	}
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
		OK         bool   `json:"ok"`
		Colo       string `json:"colo"`
		Country    string `json:"country"`
		City       string `json:"city"`
		ISP        string `json:"isp"`
		CrossOcean bool   `json:"crossOcean"`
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
	res.CrossOcean = payload.CrossOcean
	res.ActiveIP = cfg.OptIP
	if res.ActiveIP == "" {
		res.ActiveIP = cfg.AutoIP
	}
	recordEdgePoPInfo(payload.Colo, payload.Country, payload.CrossOcean)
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
