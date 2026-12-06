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
	"time"
)

// DefaultEdgeBaseURL is the built-in Cloudflare Workers Edge Turbo v2 node.
const DefaultEdgeBaseURL = "https://edge.661299.xyz"

var (
	edgeMu      sync.RWMutex
	edgeEnabled = true
	edgeBaseURL = initEdgeBaseURL()
	edgeHost    = parseHost(edgeBaseURL)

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
			MaxIdleConns:        16,
			MaxIdleConnsPerHost: 8,
			IdleConnTimeout:     90 * time.Second,
			TLSHandshakeTimeout: 4 * time.Second,
		},
		Timeout: 10 * time.Second,
	}
)

func initEdgeBaseURL() string {
	if env := strings.TrimSpace(os.Getenv("MYDOUYIN_EDGE_URL")); env != "" {
		return strings.TrimRight(env, "/")
	}
	return DefaultEdgeBaseURL
}

func parseHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// EdgeConfigSnapshot holds the active Edge Turbo runtime configuration.
type EdgeConfigSnapshot struct {
	Enabled     bool   `json:"enabled"`
	BaseURL     string `json:"baseUrl"`
	CachedHosts int    `json:"cachedHosts"`
}

// EdgeStatusResult is returned by EdgePing.
type EdgeStatusResult struct {
	Enabled     bool   `json:"enabled"`
	BaseURL     string `json:"baseUrl"`
	OK          bool   `json:"ok"`
	Colo        string `json:"colo"`
	Country     string `json:"country"`
	City        string `json:"city"`
	ISP         string `json:"isp"`
	LatencyMs   int64  `json:"latencyMs"`
	CachedHosts int    `json:"cachedHosts"`
	Error       string `json:"error,omitempty"`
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

// GetEdgeConfig returns the current Edge Turbo configuration.
func GetEdgeConfig() EdgeConfigSnapshot {
	edgeMu.RLock()
	en, base := edgeEnabled, edgeBaseURL
	edgeMu.RUnlock()
	mediaDNSMu.RLock()
	n := len(mediaDNSCache)
	mediaDNSMu.RUnlock()
	return EdgeConfigSnapshot{Enabled: en, BaseURL: base, CachedHosts: n}
}

// SetEdgeConfig updates whether Edge Turbo is enabled and its base URL.
func SetEdgeConfig(enabled bool, baseURL string) EdgeConfigSnapshot {
	cleaned := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if cleaned == "" {
		cleaned = DefaultEdgeBaseURL
	}
	edgeMu.Lock()
	edgeEnabled = enabled
	edgeBaseURL = cleaned
	edgeHost = parseHost(cleaned)
	edgeMu.Unlock()
	return GetEdgeConfig()
}

func currentEdge() (bool, string, string) {
	edgeMu.RLock()
	defer edgeMu.RUnlock()
	return edgeEnabled, edgeBaseURL, edgeHost
}

// lookupViaEdgeDoH resolves a single hostname via /dns?name=...&type=A.
func lookupViaEdgeDoH(ctx context.Context, host string) []net.IP {
	enabled, base, eHost := currentEdge()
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
	enabled, base, _ := currentEdge()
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
	mediaDNSMu.Lock()
	for h, rawIPs := range payload.Records {
		var ips []net.IP
		for _, s := range rawIPs {
			if ip := net.ParseIP(strings.TrimSpace(s)); ip != nil {
				ips = append(ips, ip)
			}
		}
		if len(ips) > 0 {
			mediaDNSCache[strings.ToLower(h)] = cachedDNS{ips: ips, expiresAt: exp}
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

// EdgePing probes /ping on the configured Edge Turbo node and reports latency & colo.
func EdgePing(ctx context.Context) EdgeStatusResult {
	cfg := GetEdgeConfig()
	res := EdgeStatusResult{
		Enabled:     cfg.Enabled,
		BaseURL:     cfg.BaseURL,
		CachedHosts: cfg.CachedHosts,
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
	cfg := GetEdgeConfig()
	if cfg.BaseURL == "" {
		return EdgeSpeedResult{Error: "未配置边缘节点地址"}
	}
	t0 := time.Now()
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, fmt.Sprintf("%s/speed?kb=%d", cfg.BaseURL, kb), nil)
	if err != nil {
		return EdgeSpeedResult{Error: err.Error()}
	}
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
	mbps := (float64(n) / (1024.0 * 1024.0)) / sec
	return EdgeSpeedResult{
		OK:        true,
		Bytes:     n,
		ElapsedMs: elapsed.Milliseconds(),
		MBps:      mbps,
		Colo:      resp.Header.Get("X-Edge-Colo"),
	}
}
