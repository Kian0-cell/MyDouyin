// Package xo embeds and communicates with the self-developed Xo Rust Core
// (`xo_core.dll` / `libxo_core.a`) from Desktop Go without requiring CGO.
package xo

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Config matches xo_protocol::CoreConfig.
type Config struct {
	DeviceID    string `json:"deviceId,omitempty"`
	DeviceName  string `json:"deviceName,omitempty"`
	AppVersion  string `json:"appVersion,omitempty"`
	SystemProxy string `json:"systemProxy,omitempty"`
	APIPort     int    `json:"apiPort,omitempty"`
}

// Info matches xo_protocol::CoreInfo returned by XoCoreStart.
type Info struct {
	APIBaseURL   string `json:"apiBaseUrl"`
	MediaBaseURL string `json:"mediaBaseUrl"`
	RemoteWebURL string `json:"remoteWebUrl"`
	Token        string `json:"token"`
	Error        string `json:"error"`
	Engine       string `json:"engine"`
	Version      string `json:"version"`
}

// Health matches xo_protocol::HealthResponse.
type Health struct {
	OK                bool   `json:"ok"`
	Engine            string `json:"engine"`
	Version           string `json:"version"`
	Protocol          string `json:"protocol"`
	UptimeSec         uint64 `json:"uptimeSec"`
	ModesCount        int    `json:"modesCount"`
	ActiveSessions    int    `json:"activeSessions"`
	ImageCacheBytes   uint64 `json:"imageCacheBytes"`
	ImageCacheEntries int    `json:"imageCacheEntries"`
	ImagesServed      uint64 `json:"imagesServed"`
	ImageCacheHits    uint64 `json:"imageCacheHits"`
	StreamsServed     uint64 `json:"streamsServed"`
	BytesProxied      uint64 `json:"bytesProxied"`
	SignsServed        uint64 `json:"signsServed"`
	APICallsServed     uint64 `json:"apiCallsServed"`
	VaultSessions      int    `json:"vaultSessions"`
	DanmakuServed       uint64 `json:"danmakuServed"`
	DownloadsCompleted  uint64 `json:"downloadsCompleted"`
	LiveWsActive              int    `json:"liveWsActive"`
	LiveMessagesRelayed       uint64 `json:"liveMessagesRelayed"`
	WritesServed              uint64 `json:"writesServed"`
	PlayerExperimentalEnabled bool   `json:"playerExperimentalEnabled"`
	PlayerBackend             string `json:"playerBackend"`
}

// ProgressPayload matches xo_protocol::ProgressRequest.
type ProgressPayload struct {
	Source      string `json:"source"`
	ID          string `json:"id"`
	Title       string `json:"title,omitempty"`
	Author      string `json:"author,omitempty"`
	Cover       string `json:"cover,omitempty"`
	PositionSec int    `json:"positionSec"`
	DurationSec int    `json:"durationSec"`
	Episode     int    `json:"episode,omitempty"`
}

// Runtime manages the process-wide embedded Xo Rust Core instance.
type Runtime struct {
	mu           sync.RWMutex
	active       bool
	info         Info
	ver          string
	dllPath      string
	client       *http.Client
	lastHealth   Health
	lastHealthAt time.Time
	healthBusy   bool
	lastPlayer   PlayerStatus
	lastPlayerAt time.Time
	playerBusy   bool
}

var defaultRuntime = &Runtime{
	client: &http.Client{Timeout: 5 * time.Second},
}

// Default returns the process-wide Xo Rust Core runtime.
func Default() *Runtime { return defaultRuntime }

// Active reports whether the embedded Xo Rust Core is running.
func (r *Runtime) Active() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.active
}

// Info returns the startup info of the running Xo Rust Core.
func (r *Runtime) Info() Info {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.info
}

// Version returns the loaded Xo Rust Core version banner (e.g. "xo-rust/0.2.0 (xo-1)").
func (r *Runtime) Version() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.ver
}

// DLLPath returns the resolved shared library path that was loaded.
func (r *Runtime) DLLPath() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.dllPath
}

// Start boots the native Xo Rust Core via dynamic FFI.
func (r *Runtime) Start(dataDir, cacheDir string, cfg Config) (Info, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active {
		return r.info, nil
	}
	cfgBytes, err := json.Marshal(cfg)
	if err != nil {
		return Info{}, err
	}
	rawInfo, ver, libPath, err := nativeStart(dataDir, cacheDir, string(cfgBytes))
	if err != nil {
		return Info{}, err
	}
	var info Info
	if err := json.Unmarshal([]byte(rawInfo), &info); err != nil {
		nativeStop()
		return Info{}, fmt.Errorf("xo: decode CoreInfo: %w", err)
	}
	if info.Error != "" {
		nativeStop()
		return Info{}, errors.New("xo: " + info.Error)
	}
	r.active = true
	r.info = info
	r.ver = ver
	r.dllPath = libPath
	return info, nil
}

// Stop gracefully shuts down the embedded Xo Rust Core.
func (r *Runtime) Stop() {
	r.mu.Lock()
	wasActive := r.active
	r.active = false
	r.info = Info{}
	r.mu.Unlock()
	if wasActive {
		nativeStop()
	}
}

// Trim instructs Xo Rust Core to drop cached images/idle buffers (level 1 or 2).
func (r *Runtime) Trim(level int) {
	if !r.Active() {
		return
	}
	nativeTrim(level)
}

// Health queries GET /api/v1/health on the running Xo Rust Core.
func (r *Runtime) Health(ctx context.Context) (Health, error) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" {
		return Health{}, errors.New("xo: core not active")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/health", nil)
	if err != nil {
		return Health{}, err
	}
	req.Header.Set("X-Xo-Token", tok)
	resp, err := r.client.Do(req)
	if err != nil {
		return Health{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Health{}, fmt.Errorf("xo: health HTTP %d", resp.StatusCode)
	}
	var h Health
	if err := json.NewDecoder(resp.Body).Decode(&h); err != nil {
		return Health{}, err
	}
	r.mu.Lock()
	r.lastHealth = h
	r.lastHealthAt = time.Now()
	r.mu.Unlock()
	return h, nil
}

// LiveHealth returns the latest cached Xo Rust Core health snapshot without blocking the UI thread,
// automatically kicking off a throttled background refresh every 3 seconds when active.
func (r *Runtime) LiveHealth(onUpdated func()) Health {
	r.mu.Lock()
	active := r.active
	h := r.lastHealth
	stale := time.Since(r.lastHealthAt) > 3*time.Second
	busy := r.healthBusy
	if active && stale && !busy {
		r.healthBusy = true
	} else {
		stale = false
	}
	r.mu.Unlock()
	if stale {
		go func() {
			defer func() {
				r.mu.Lock()
				r.healthBusy = false
				r.mu.Unlock()
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if _, err := r.Health(ctx); err == nil && onUpdated != nil {
				onUpdated()
			}
		}()
	}
	return h
}

// RefreshHealthAsync forces an immediate background refresh of Xo Rust Core telemetry.
func (r *Runtime) RefreshHealthAsync(onUpdated func()) {
	if !r.Active() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if _, err := r.Health(ctx); err == nil && onUpdated != nil {
			onUpdated()
		}
	}()
}

// Suggest queries pure-Rust search suggestions / hot search words via GET /api/v1/search/suggest.
func (r *Runtime) Suggest(ctx context.Context, mode, query string) ([]string, error) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" {
		return nil, errors.New("xo: core not active")
	}
	q := url.Values{}
	if mode != "" {
		q.Set("mode", mode)
	}
	if query != "" {
		q.Set("q", query)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/search/suggest?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Xo-Token", tok)
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("xo: suggest HTTP %d", resp.StatusCode)
	}
	var out struct {
		Words []string `json:"words"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out.Words, nil
}

// SyncBookmark asynchronously mirrors Desktop bookmarks into Xo Rust Core's atomic store.
func (r *Runtime) SyncBookmark(p ProgressPayload, add bool) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" || p.Source == "" || p.ID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var (
			req *http.Request
			err error
		)
		if add {
			body, merr := json.Marshal(struct {
				Source      string `json:"source"`
				ID          string `json:"id"`
				Title       string `json:"title,omitempty"`
				Author      string `json:"author,omitempty"`
				Cover       string `json:"cover,omitempty"`
				PositionSec int    `json:"positionSec,omitempty"`
				DurationSec int    `json:"durationSec,omitempty"`
				Episode     int    `json:"episode,omitempty"`
				UpdatedAt   string `json:"updatedAt"`
			}{
				Source:      p.Source,
				ID:          p.ID,
				Title:       p.Title,
				Author:      p.Author,
				Cover:       p.Cover,
				PositionSec: p.PositionSec,
				DurationSec: p.DurationSec,
				Episode:     p.Episode,
				UpdatedAt:   time.Now().UTC().Format(time.RFC3339),
			})
			if merr != nil {
				return
			}
			req, err = http.NewRequestWithContext(ctx, http.MethodPut, base+"/api/v1/hub/bookmarks", bytes.NewReader(body))
			if err == nil {
				req.Header.Set("Content-Type", "application/json")
			}
		} else {
			q := url.Values{"source": {p.Source}, "id": {p.ID}}
			req, err = http.NewRequestWithContext(ctx, http.MethodDelete, base+"/api/v1/hub/bookmarks?"+q.Encode(), nil)
		}
		if err != nil {
			return
		}
		req.Header.Set("X-Xo-Token", tok)
		resp, derr := r.client.Do(req)
		if derr == nil && resp != nil {
			resp.Body.Close()
		}
	}()
}

// SyncSearch asynchronously mirrors recent search queries into Xo Rust Core's atomic store.
func (r *Runtime) SyncSearch(query string) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" || query == "" {
		return
	}
	body, err := json.Marshal(struct {
		Q string `json:"q"`
	}{Q: query})
	if err != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/search/recent", bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Xo-Token", tok)
		resp, derr := r.client.Do(req)
		if derr == nil && resp != nil {
			resp.Body.Close()
		}
	}()
}

// ReportProgress asynchronously mirrors watch history & resume progress into Xo's atomic store.
func (r *Runtime) ReportProgress(p ProgressPayload) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" || p.ID == "" {
		return
	}
	body, err := json.Marshal(p)
	if err != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/play/progress", bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Xo-Token", tok)
		resp, err := r.client.Do(req)
		if err == nil && resp != nil {
			resp.Body.Close()
		}
	}()
}

// ProxyStreamURL registers an upstream media URL (plus fallback CDNs and custom headers)
// with Xo's pooled HTTP/2 Range loopback proxy and returns the local stream ID and playback URL.
func (r *Runtime) ProxyStreamURL(ctx context.Context, rawURL string, fallbacks []string, headers map[string]string) (streamID string, streamURL string, err error) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" {
		return "", "", errors.New("xo: core not active")
	}
	payload := struct {
		URL          string            `json:"url"`
		FallbackURLs []string          `json:"fallbackUrls,omitempty"`
		Headers      map[string]string `json:"headers,omitempty"`
	}{
		URL:          rawURL,
		FallbackURLs: fallbacks,
		Headers:      headers,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/media/register", bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Xo-Token", tok)
	resp, err := r.client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("xo: register media HTTP %d", resp.StatusCode)
	}
	var out struct {
		StreamID  string `json:"streamId"`
		StreamURL string `json:"streamUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", "", err
	}
	return out.StreamID, out.StreamURL, nil
}

// UnregisterStream releases a previously registered loopback stream from Xo's proxy table.
func (r *Runtime) UnregisterStream(streamID string) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" || streamID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, base+"/api/v1/play/"+url.PathEscape(streamID), nil)
		if err != nil {
			return
		}
		req.Header.Set("X-Xo-Token", tok)
		resp, err := r.client.Do(req)
		if err == nil && resp != nil {
			resp.Body.Close()
		}
	}()
}

// ImageProxyURL returns a loopback URL served through Xo's SSRF-guarded bounded LRU image cache.
func (r *Runtime) ImageProxyURL(rawURL, referer string) string {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" || rawURL == "" {
		return rawURL
	}
	q := url.Values{}
	q.Set("url", rawURL)
	if referer != "" {
		q.Set("referer", referer)
	}
	q.Set("token", tok)
	return base + "/api/v1/image?" + q.Encode()
}

// VerifyState mirrors Douyin's 12h verification trust window & renewable tokens inside Xo's AES-256-GCM vault.
type VerifyState struct {
	SessionHash        string `json:"sessionHash"`
	ReplyPageUntilUnix int64  `json:"replyPageUntilUnix"`
	VerifyFp           string `json:"verifyFp"`
	MsToken            string `json:"msToken"`
	UpdatedAtUnix      int64  `json:"updatedAtUnix,omitempty"`
}

// SignDouyin computes Douyin's `a_bogus` signature directly inside Xo Rust Core
// via in-process C-ABI (< 30 us, zero WebView2, zero Go GC allocation).
func (r *Runtime) SignDouyin(query, body, userAgent string) (string, bool) {
	if !r.Active() {
		return "", false
	}
	return nativeSignDouyin(query, body, userAgent)
}

// SignBiliWBI computes Bilibili's WBI `w_rid` signature directly inside Xo Rust Core
// via in-process C-ABI (< 4 us, zero Go MD5/sort allocations).
func (r *Runtime) SignBiliWBI(params map[string]string, mixinKey string, wts int64) (string, bool) {
	if !r.Active() || mixinKey == "" {
		return "", false
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return "", false
	}
	return nativeSignBiliWBI(string(raw), mixinKey, wts)
}

// SponsorSegment matches xo_providers::bili::SponsorSegment.
type SponsorSegment struct {
	UUID     string  `json:"uuid"`
	CID      int64   `json:"cid"`
	Category string  `json:"category"`
	Action   string  `json:"action"`
	StartSec float64 `json:"startSec"`
	EndSec   float64 `json:"endSec"`
}

// BiliSponsorSegments queries Bilibili SponsorBlock segments through Xo Rust's
// pooled HTTP/2 client and 10-minute SHA-256 prefix bucket cache.
func (r *Runtime) BiliSponsorSegments(ctx context.Context, server, bvid string) ([]SponsorSegment, error) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" {
		return nil, errors.New("xo: core not active")
	}
	q := url.Values{}
	q.Set("server", server)
	q.Set("bvid", bvid)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/bili/sponsorblock?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Xo-Token", tok)
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("xo: sponsorblock HTTP %d", resp.StatusCode)
	}
	var out struct {
		Segments []SponsorSegment `json:"segments"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out.Segments, nil
}

// LogoutSession asynchronously clears a platform session from Xo's AES-256-GCM vault.
func (r *Runtime) LogoutSession(mode string) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" || mode == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/auth/"+url.PathEscape(mode)+"/logout", nil)
		if err != nil {
			return
		}
		req.Header.Set("X-Xo-Token", tok)
		resp, err := r.client.Do(req)
		if err == nil && resp != nil {
			resp.Body.Close()
		}
	}()
}

// SyncVerifyState persists long-storage verification state (12h trust + verifyFp + msToken)
// into Xo's AES-256-GCM encrypted vault so WebView2 can safely tear down after 30s idle.
func (r *Runtime) SyncVerifyState(mode string, st VerifyState) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" || mode == "" {
		return
	}
	body, err := json.Marshal(st)
	if err != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, base+"/api/v1/auth/"+url.PathEscape(mode)+"/verify-state", bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Xo-Token", tok)
		resp, err := r.client.Do(req)
		if err == nil && resp != nil {
			resp.Body.Close()
		}
	}()
}

// LoadVerifyState restores persisted verification state from Xo's AES-256-GCM encrypted vault.
func (r *Runtime) LoadVerifyState(ctx context.Context, mode string) (VerifyState, bool) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" || mode == "" {
		return VerifyState{}, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/auth/"+url.PathEscape(mode)+"/verify-state", nil)
	if err != nil {
		return VerifyState{}, false
	}
	req.Header.Set("X-Xo-Token", tok)
	resp, err := r.client.Do(req)
	if err != nil {
		return VerifyState{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return VerifyState{}, false
	}
	var st VerifyState
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return VerifyState{}, false
	}
	if st.SessionHash == "" && st.VerifyFp == "" && st.MsToken == "" && st.ReplyPageUntilUnix == 0 {
		return VerifyState{}, false
	}
	return st, true
}

// FetchImage fetches an image through Xo Rust Core's pooled HTTP/2 + bounded LRU image cache.
func (r *Runtime) FetchImage(ctx context.Context, rawURL, referer string) ([]byte, string, error) {
	proxyURL := r.ImageProxyURL(rawURL, referer)
	if proxyURL == rawURL || proxyURL == "" {
		return nil, "", errors.New("xo: core not active")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, proxyURL, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("xo: image HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, "", err
	}
	return data, resp.Header.Get("Content-Type"), nil
}

// LoadSession restores a platform's saved Cookie header from Xo's AES-256-GCM vault.
func (r *Runtime) LoadSession(ctx context.Context, mode string) (account, cookieHeader string, ok bool) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" || mode == "" {
		return "", "", false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/auth/"+url.PathEscape(mode)+"/session", nil)
	if err != nil {
		return "", "", false
	}
	req.Header.Set("X-Xo-Token", tok)
	resp, err := r.client.Do(req)
	if err != nil {
		return "", "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", false
	}
	var payload struct {
		SignedIn     bool   `json:"signedIn"`
		Account      string `json:"account"`
		CookieHeader string `json:"cookieHeader"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", "", false
	}
	if !payload.SignedIn || strings.TrimSpace(payload.CookieHeader) == "" {
		return "", "", false
	}
	return payload.Account, payload.CookieHeader, true
}

// SyncSession asynchronously mirrors a platform's Cookie header into Xo's AES-256-GCM vault.
func (r *Runtime) SyncSession(mode, account, cookieHeader string) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" || mode == "" || cookieHeader == "" {
		return
	}
	body, err := json.Marshal(struct {
		Account      string `json:"account,omitempty"`
		CookieHeader string `json:"cookieHeader"`
	}{
		Account:      account,
		CookieHeader: cookieHeader,
	})
	if err != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/auth/"+url.PathEscape(mode)+"/import", bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Xo-Token", tok)
		resp, err := r.client.Do(req)
		if err == nil && resp != nil {
			resp.Body.Close()
		}
	}()
}

// MediaCard matches xo_protocol::MediaCard returned by /api/v1/modes/{mode}/feed.
type MediaCard struct {
	Source       string         `json:"source"`
	ID           string         `json:"id"`
	Title        string         `json:"title"`
	Subtitle     string         `json:"subtitle"`
	Author       string         `json:"author"`
	AuthorID     string         `json:"authorId"`
	AuthorAvatar string         `json:"authorAvatar"`
	Cover        string         `json:"cover"`
	DurationSec  int            `json:"durationSec"`
	Ref          int64          `json:"ref"`
	Extra        map[string]any `json:"extra"`
}

// FeedPage matches xo_protocol::FeedPage.
type FeedPage struct {
	Items      []MediaCard `json:"items"`
	NextCursor string      `json:"nextCursor"`
	HasMore    bool        `json:"hasMore"`
}

// DanmakuItem matches xo_protocol::DanmakuItem.
type DanmakuItem struct {
	TimeSec float64 `json:"timeSec"`
	Text    string  `json:"text"`
	Color   uint32  `json:"color"`
	Mode    uint8   `json:"mode"`
	User    string  `json:"user"`
}

// DownloadJob matches xo_protocol::DownloadJob.
type DownloadJob struct {
	ID         string `json:"id"`
	Source     string `json:"source"`
	MediaID    string `json:"mediaId"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	Status     string `json:"status"`
	BytesDone  uint64 `json:"bytesDone"`
	BytesTotal uint64 `json:"bytesTotal"`
	FilePath   string `json:"filePath"`
	Error      string `json:"error"`
}

// BiliFeed fetches a Bilibili feed channel ("popular", "ranking", "recommend")
// through Xo Rust Core's pooled HTTP/2 + WBI client.
func (r *Runtime) BiliFeed(ctx context.Context, channel, cursor string) (FeedPage, error) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" {
		return FeedPage{}, errors.New("xo: core not active")
	}
	q := url.Values{}
	if channel != "" {
		q.Set("channel", channel)
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/modes/bili/feed?"+q.Encode(), nil)
	if err != nil {
		return FeedPage{}, err
	}
	req.Header.Set("X-Xo-Token", tok)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return FeedPage{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return FeedPage{}, fmt.Errorf("xo: bili feed HTTP %d", resp.StatusCode)
	}
	var page FeedPage
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
		return FeedPage{}, err
	}
	return page, nil
}

// BiliDanmaku fetches multi-segment 6-minute protobuf danmaku (with XML fallback)
// decoded and deduplicated inside Xo Rust Core.
func (r *Runtime) BiliDanmaku(ctx context.Context, cid int64, durationSec int) ([]DanmakuItem, error) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" || cid <= 0 {
		return nil, errors.New("xo: core not active")
	}
	q := url.Values{}
	q.Set("mode", "bili")
	q.Set("id", fmt.Sprintf("%d", cid))
	if durationSec > 0 {
		q.Set("duration", fmt.Sprintf("%d", durationSec))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/danmaku?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Xo-Token", tok)
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("xo: bili danmaku HTTP %d", resp.StatusCode)
	}
	var out struct {
		Items []DanmakuItem `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

func (r *Runtime) startDownloadJob(ctx context.Context, source, mediaID, title, rawURL, dstPath string, headers map[string]string) (DownloadJob, error) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" {
		return DownloadJob{}, errors.New("xo: core not active")
	}
	if source == "" {
		source = "douyin"
	}
	body, err := json.Marshal(struct {
		Source   string            `json:"source"`
		MediaID  string            `json:"mediaId"`
		Title    string            `json:"title"`
		URL      string            `json:"url"`
		FilePath string            `json:"filePath,omitempty"`
		Headers  map[string]string `json:"headers,omitempty"`
	}{
		Source:   source,
		MediaID:  mediaID,
		Title:    title,
		URL:      rawURL,
		FilePath: dstPath,
		Headers:  headers,
	})
	if err != nil {
		return DownloadJob{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/downloads", bytes.NewReader(body))
	if err != nil {
		return DownloadJob{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Xo-Token", tok)
	resp, err := r.client.Do(req)
	if err != nil {
		return DownloadJob{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return DownloadJob{}, fmt.Errorf("xo: start download HTTP %d", resp.StatusCode)
	}
	var job DownloadJob
	if err := json.NewDecoder(resp.Body).Decode(&job); err != nil {
		return DownloadJob{}, err
	}
	return job, nil
}

func (r *Runtime) getDownloadJob(ctx context.Context, jobID string) (DownloadJob, error) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" || jobID == "" {
		return DownloadJob{}, errors.New("xo: core not active")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/downloads/"+url.PathEscape(jobID), nil)
	if err != nil {
		return DownloadJob{}, err
	}
	req.Header.Set("X-Xo-Token", tok)
	resp, err := r.client.Do(req)
	if err != nil {
		return DownloadJob{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return DownloadJob{}, fmt.Errorf("xo: get download HTTP %d", resp.StatusCode)
	}
	var job DownloadJob
	if err := json.NewDecoder(resp.Body).Decode(&job); err != nil {
		return DownloadJob{}, err
	}
	return job, nil
}

func (r *Runtime) cancelDownloadJob(jobID string) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" || jobID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, base+"/api/v1/downloads/"+url.PathEscape(jobID), nil)
	if err != nil {
		return
	}
	req.Header.Set("X-Xo-Token", tok)
	resp, err := r.client.Do(req)
	if err == nil && resp != nil {
		resp.Body.Close()
	}
}

// DownloadToFile streams a public HTTP(S) media file directly to dstPath via
// Xo Rust Core's pooled HTTP/2 download worker with atomic .part rename,
// progress callbacks, and context cancellation.
func (r *Runtime) DownloadToFile(ctx context.Context, source, mediaID, title, rawURL, dstPath string, headers map[string]string, progress func(done, total int64)) error {
	job, err := r.startDownloadJob(ctx, source, mediaID, title, rawURL, dstPath, headers)
	if err != nil {
		return err
	}
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()

	var lastDone, lastTotal int64 = -1, -1
	for {
		select {
		case <-ctx.Done():
			r.cancelDownloadJob(job.ID)
			return ctx.Err()
		case <-ticker.C:
			st, gerr := r.getDownloadJob(ctx, job.ID)
			if gerr != nil {
				if ctx.Err() != nil {
					r.cancelDownloadJob(job.ID)
					return ctx.Err()
				}
				return gerr
			}
			done := int64(st.BytesDone)
			total := int64(st.BytesTotal)
			if total == 0 {
				total = -1
			}
			if progress != nil && (done != lastDone || total != lastTotal) && done > 0 {
				lastDone, lastTotal = done, total
				progress(done, total)
			}
			switch st.Status {
			case "done":
				if progress != nil && done > 0 && (done != lastDone || total != lastTotal) {
					progress(done, total)
				}
				r.cancelDownloadJob(job.ID)
				return nil
			case "failed":
				r.cancelDownloadJob(job.ID)
				if st.Error != "" {
					return errors.New("xo download: " + st.Error)
				}
				return errors.New("xo download failed")
			case "canceled":
				return context.Canceled
			}
		}
	}
}

// CommentItem matches xo_protocol::CommentItem.
type CommentItem struct {
	ID        string    `json:"id"`
	Author    string    `json:"author"`
	AuthorID  string    `json:"authorId"`
	Avatar    string    `json:"avatar"`
	Text      string    `json:"text"`
	Place     string    `json:"place"`
	Likes     int64     `json:"likes"`
	Replies   int64     `json:"replies"`
	Liked     bool      `json:"liked"`
	CreatedAt time.Time `json:"createdAt"`
	ReplyTo   string    `json:"replyTo"`
}

// CommentsPage matches xo_protocol::CommentsPage.
type CommentsPage struct {
	Total      int64         `json:"total"`
	Items      []CommentItem `json:"items"`
	NextCursor string        `json:"nextCursor"`
	HasMore    bool          `json:"hasMore"`
}

// InteractResult matches xo_protocol::InteractResponse.
type InteractResult struct {
	OK      bool   `json:"ok"`
	Action  string `json:"action"`
	Message string `json:"message"`
}

// PostCommentResult matches xo_protocol::PostCommentResponse.
type PostCommentResult struct {
	OK        bool   `json:"ok"`
	CommentID string `json:"commentId"`
	Message   string `json:"message"`
}

// Comments fetches platform comments via Xo Rust Core (`GET /api/v1/modes/{mode}/comments`).
func (r *Runtime) Comments(ctx context.Context, mode, id, cursor string) (CommentsPage, error) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" {
		return CommentsPage{}, errors.New("xo: core not active")
	}
	q := url.Values{"id": {id}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/modes/"+url.PathEscape(mode)+"/comments?"+q.Encode(), nil)
	if err != nil {
		return CommentsPage{}, err
	}
	req.Header.Set("X-Xo-Token", tok)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return CommentsPage{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return CommentsPage{}, fmt.Errorf("xo: comments HTTP %d", resp.StatusCode)
	}
	var page CommentsPage
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
		return CommentsPage{}, err
	}
	return page, nil
}

// CommentReplies fetches sub-replies via Xo Rust Core (`GET /api/v1/modes/{mode}/comments/replies`).
func (r *Runtime) CommentReplies(ctx context.Context, mode, id, commentID, cursor string) (CommentsPage, error) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" {
		return CommentsPage{}, errors.New("xo: core not active")
	}
	q := url.Values{"id": {id}, "commentId": {commentID}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/modes/"+url.PathEscape(mode)+"/comments/replies?"+q.Encode(), nil)
	if err != nil {
		return CommentsPage{}, err
	}
	req.Header.Set("X-Xo-Token", tok)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return CommentsPage{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return CommentsPage{}, fmt.Errorf("xo: comment replies HTTP %d", resp.StatusCode)
	}
	var page CommentsPage
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
		return CommentsPage{}, err
	}
	return page, nil
}

// Interact performs a write interaction (like/unlike/collect/uncollect/follow/unfollow/coin)
// through Xo Rust Core (`POST /api/v1/modes/{mode}/interact`).
func (r *Runtime) Interact(ctx context.Context, mode, id, action, targetID string, value int64) (InteractResult, error) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" {
		return InteractResult{}, errors.New("xo: core not active")
	}
	body, err := json.Marshal(struct {
		ID       string `json:"id"`
		Action   string `json:"action"`
		TargetID string `json:"targetId,omitempty"`
		Value    int64  `json:"value,omitempty"`
	}{
		ID:       id,
		Action:   action,
		TargetID: targetID,
		Value:    value,
	})
	if err != nil {
		return InteractResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/modes/"+url.PathEscape(mode)+"/interact", bytes.NewReader(body))
	if err != nil {
		return InteractResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Xo-Token", tok)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return InteractResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return InteractResult{}, fmt.Errorf("xo: interact HTTP %d", resp.StatusCode)
	}
	var out InteractResult
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return InteractResult{}, err
	}
	return out, nil
}

// PostComment submits a new comment or reply via Xo Rust Core (`POST /api/v1/modes/{mode}/comments`).
func (r *Runtime) PostComment(ctx context.Context, mode, id, text, parentID string) (PostCommentResult, error) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" {
		return PostCommentResult{}, errors.New("xo: core not active")
	}
	body, err := json.Marshal(struct {
		ID       string `json:"id"`
		Text     string `json:"text"`
		ParentID string `json:"parentId,omitempty"`
	}{
		ID:       id,
		Text:     text,
		ParentID: parentID,
	})
	if err != nil {
		return PostCommentResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/modes/"+url.PathEscape(mode)+"/comments", bytes.NewReader(body))
	if err != nil {
		return PostCommentResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Xo-Token", tok)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return PostCommentResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return PostCommentResult{}, fmt.Errorf("xo: post comment HTTP %d", resp.StatusCode)
	}
	var out PostCommentResult
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return PostCommentResult{}, err
	}
	return out, nil
}

// LiveDanmakuWSURL returns the authenticated loopback WebSocket URL backed by
// Xo Rust Core's 4-platform (bili/douyin/huya/douyu) shared live danmaku hub.
func (r *Runtime) LiveDanmakuWSURL(mode, roomID string) string {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" || roomID == "" {
		return ""
	}
	wsBase := base
	if len(wsBase) >= 7 && wsBase[:7] == "http://" {
		wsBase = "ws://" + wsBase[7:]
	} else if len(wsBase) >= 8 && wsBase[:8] == "https://" {
		wsBase = "wss://" + wsBase[8:]
	}
	q := url.Values{}
	if mode != "" {
		q.Set("mode", mode)
	}
	q.Set("roomId", roomID)
	q.Set("token", tok)
	return wsBase + "/api/v1/danmaku/ws?" + q.Encode()
}

// PlayerSuperResConfig matches xo_player::sr_shader::SuperResConfig.
type PlayerSuperResConfig struct {
	Mode        string  `json:"mode"` // "off" | "tap10" | "tap14"
	Sharpness   float32 `json:"sharpness"`
	ColorPreset string  `json:"colorPreset"`
}

// PlayerEQConfig matches xo_player::dsp::EqConfig.
type PlayerEQConfig struct {
	Enabled  bool        `json:"enabled"`
	Preset   string      `json:"preset"`
	PreampDB float64     `json:"preampDb"`
	Bands    [10]float64 `json:"bands"`
}

// PlayerConfig matches xo_player::PlayerConfig.
type PlayerConfig struct {
	ExperimentalEnabled bool                 `json:"experimentalEnabled"`
	SuperRes            PlayerSuperResConfig `json:"superRes"`
	EQ                  PlayerEQConfig       `json:"eq"`
	Tempo               float64              `json:"tempo"`
	Volume              float32              `json:"volume"`
	LoudnessNorm        bool                 `json:"loudnessNorm"`
	SMTCArtworkMode     string               `json:"smtcArtworkMode"`
}

// PlayerCapabilities matches xo_player::PlayerCapabilities.
type PlayerCapabilities struct {
	Backend string `json:"backend"`
	MF      struct {
		Ready            bool   `json:"ready"`
		DXGIManagerReady bool   `json:"dxgiManagerReady"`
		HWTransforms     bool   `json:"hwTransforms"`
		Error            string `json:"error"`
	} `json:"mf"`
	D3D11SR struct {
		Ready               bool   `json:"ready"`
		AdapterName         string `json:"adapterName"`
		FeatureLevel        string `json:"featureLevel"`
		Shader10TapCompiled bool   `json:"shader10tapCompiled"`
		Shader14TapCompiled bool   `json:"shader14tapCompiled"`
		Error               string `json:"error"`
	} `json:"d3d11Sr"`
	WASAPI struct {
		Ready         bool   `json:"ready"`
		SampleRate    uint32 `json:"sampleRate"`
		Channels      uint16 `json:"channels"`
		BitsPerSample uint16 `json:"bitsPerSample"`
		Error         string `json:"error"`
	} `json:"wasapi"`
	SMTC struct {
		Ready            bool   `json:"ready"`
		SmoothCompatible bool   `json:"smoothCompatible"`
		Error            string `json:"error"`
	} `json:"smtc"`
	OCR struct {
		Ready    bool   `json:"ready"`
		Language string `json:"language"`
		Error    string `json:"error"`
	} `json:"ocr"`
	RemuxFormats []string `json:"remuxFormats"`
}

// LivePlayerDiagnostics matches xo_player::LivePlayerDiagnostics.
type LivePlayerDiagnostics struct {
	RenderFPS         float32 `json:"renderFps"`
	DroppedFrames     uint64  `json:"droppedFrames"`
	DecodeMode        string  `json:"decodeMode"`
	SRPipeline        string  `json:"srPipeline"`
	Resolution        string  `json:"resolution"`
	GPURenderUs       uint32  `json:"gpuRenderUs"`
	AVSyncMs          float32 `json:"avSyncMs"`
	LiveBufferKB      uint32  `json:"liveBufferKb"`
	LiveCatchupRate   float32 `json:"liveCatchupRate"`
	VideoQueueDepth   uint32  `json:"videoQueueDepth"`
	LoudnessGainDB    float32 `json:"loudnessGainDb"`
	AsyncDecodeActive bool    `json:"asyncDecodeActive"`
	EventWakeActive   bool    `json:"eventWakeActive"`
}

// PlayerTelemetry matches xo_player::PlayerTelemetry.
type PlayerTelemetry struct {
	SMTCUpdates           uint64                `json:"smtcUpdates"`
	OCRCalls              uint64                `json:"ocrCalls"`
	DSPFramesProcessed    uint64                `json:"dspFramesProcessed"`
	RemuxPacketsProcessed uint64                `json:"remuxPacketsProcessed"`
	ActiveSessions        int                   `json:"activeSessions"`
	FramesRendered        uint64                `json:"framesRendered"`
	Live                  LivePlayerDiagnostics `json:"live"`
}

// FramePacket matches xo_player::session::XoFramePacket (C-ABI flat struct).
type FramePacket struct {
	State      uint32
	Width      uint32
	Height     uint32
	DurationUs int64
	PositionUs int64
	IntervalUs int64
	NTHandle   uintptr
	NativeID   uint64
	FrameSeq   uint64
}

// PlayerStatus matches xo_player::PlayerStatus.
type PlayerStatus struct {
	ExperimentalEnabled bool               `json:"experimentalEnabled"`
	Config              PlayerConfig       `json:"config"`
	Capabilities        PlayerCapabilities `json:"capabilities"`
	Telemetry           PlayerTelemetry    `json:"telemetry"`
}

// SetPlayerExperimental toggles the experimental xo-player Rust engine via C-ABI.
func (r *Runtime) SetPlayerExperimental(on bool) {
	if !r.Active() {
		return
	}
	nativePlayerSetEnabled(on)
}

// PlayerStatus queries GET /api/v1/player/status (MF + D3D11 10/14-Tap 4K + WASAPI + SMTC + WinRT OCR probe).
func (r *Runtime) PlayerStatus(ctx context.Context) (PlayerStatus, error) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" {
		return PlayerStatus{}, errors.New("xo: core not active")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/player/status", nil)
	if err != nil {
		return PlayerStatus{}, err
	}
	req.Header.Set("X-Xo-Token", tok)
	resp, err := r.client.Do(req)
	if err != nil {
		return PlayerStatus{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return PlayerStatus{}, fmt.Errorf("xo: player status HTTP %d", resp.StatusCode)
	}
	var st PlayerStatus
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return PlayerStatus{}, err
	}
	r.mu.Lock()
	r.lastPlayer = st
	r.lastPlayerAt = time.Now()
	r.mu.Unlock()
	return st, nil
}

// LivePlayerStatus returns the cached xo-player status without blocking the UI thread,
// refreshing asynchronously when stale (> 10s).
func (r *Runtime) LivePlayerStatus(onUpdated func()) PlayerStatus {
	return r.LivePlayerStatusFresh(10*time.Second, onUpdated)
}

// LivePlayerStatusFresh returns cached xo-player status, triggering a non-blocking
// background refresh whenever the snapshot is older than maxAge (used by the live
// Geek OSD diagnostics overlay at ~500ms cadence).
func (r *Runtime) LivePlayerStatusFresh(maxAge time.Duration, onUpdated func()) PlayerStatus {
	if maxAge <= 0 {
		maxAge = 500 * time.Millisecond
	}
	r.mu.Lock()
	active := r.active
	st := r.lastPlayer
	stale := time.Since(r.lastPlayerAt) > maxAge
	busy := r.playerBusy
	if active && stale && !busy {
		r.playerBusy = true
	} else {
		stale = false
	}
	r.mu.Unlock()
	if stale {
		go func() {
			defer func() {
				r.mu.Lock()
				r.playerBusy = false
				r.mu.Unlock()
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			if _, err := r.PlayerStatus(ctx); err == nil && onUpdated != nil {
				onUpdated()
			}
		}()
	}
	return st
}

// UpdatePlayerConfig pushes experimental toggle, 10/14-Tap 4K SR, 10-band EQ, tempo & SMTC config into xo-player.
func (r *Runtime) UpdatePlayerConfig(ctx context.Context, cfg PlayerConfig) (PlayerConfig, error) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" {
		return PlayerConfig{}, errors.New("xo: core not active")
	}
	body, err := json.Marshal(cfg)
	if err != nil {
		return PlayerConfig{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, base+"/api/v1/player/config", bytes.NewReader(body))
	if err != nil {
		return PlayerConfig{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Xo-Token", tok)
	resp, err := r.client.Do(req)
	if err != nil {
		return PlayerConfig{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return PlayerConfig{}, fmt.Errorf("xo: player config HTTP %d", resp.StatusCode)
	}
	var saved PlayerConfig
	if err := json.NewDecoder(resp.Body).Decode(&saved); err != nil {
		return PlayerConfig{}, err
	}
	r.mu.Lock()
	r.lastPlayer.ExperimentalEnabled = saved.ExperimentalEnabled
	r.lastPlayer.Config = saved
	r.mu.Unlock()
	return saved, nil
}

// PushPlayerSMTC forwards Smooth-compatible SMTC metadata + PNG logo bytes into xo-player's windows-rs SMTC engine.
func (r *Runtime) PushPlayerSMTC(ctx context.Context, title, artist string, playing bool, artworkMode string, pngBytes []byte) error {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" {
		return errors.New("xo: core not active")
	}
	payload := struct {
		Title            string `json:"title"`
		Artist           string `json:"artist"`
		Playing          bool   `json:"playing"`
		ArtworkMode      string `json:"artworkMode"`
		ArtworkPNGBase64 string `json:"artworkPngBase64,omitempty"`
	}{
		Title:            title,
		Artist:           artist,
		Playing:          playing,
		ArtworkMode:      artworkMode,
		ArtworkPNGBase64: base64.StdEncoding.EncodeToString(pngBytes),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/player/smtc", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Xo-Token", tok)
	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("xo: player smtc HTTP %d", resp.StatusCode)
	}
	return nil
}

// RunPlayerOCR executes WinRT native hard-subtitle OCR via xo-player's windows-rs OCR engine.
func (r *Runtime) RunPlayerOCR(ctx context.Context, width, height uint32, rgba []byte) (string, []string, error) {
	r.mu.RLock()
	active, base, tok := r.active, r.info.APIBaseURL, r.info.Token
	r.mu.RUnlock()
	if !active || base == "" {
		return "", nil, errors.New("xo: core not active")
	}
	body, err := json.Marshal(struct {
		Width      uint32 `json:"width"`
		Height     uint32 `json:"height"`
		RGBABase64 string `json:"rgbaBase64"`
	}{
		Width:      width,
		Height:     height,
		RGBABase64: base64.StdEncoding.EncodeToString(rgba),
	})
	if err != nil {
		return "", nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/player/ocr", bytes.NewReader(body))
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Xo-Token", tok)
	resp, err := r.client.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("xo: player ocr HTTP %d", resp.StatusCode)
	}
	var out struct {
		Text  string   `json:"text"`
		Lines []string `json:"lines"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", nil, err
	}
	return out.Text, out.Lines, nil
}

// PlayerSessionOpen opens a live Rust xo-player playback session (MF DXVA + HLS/FLV + D3D11 10/14-Tap 4K + WASAPI).
func (r *Runtime) PlayerSessionOpen(url string) uint64 {
	if !r.Active() {
		return 0
	}
	return nativePlayerSessionOpen(url)
}

// PlayerSessionOpenDual opens a synchronized dual-track DASH session (separate video + audio URLs).
func (r *Runtime) PlayerSessionOpenDual(videoURL, audioURL string) uint64 {
	if !r.Active() {
		return 0
	}
	return nativePlayerSessionOpenDual(videoURL, audioURL)
}

// PlayerSessionOpenMemory opens a playback session from in-memory bytes (video.OpenData).
func (r *Runtime) PlayerSessionOpenMemory(data []byte) uint64 {
	if !r.Active() || len(data) == 0 {
		return 0
	}
	return nativePlayerSessionOpenMemory(data)
}

func (r *Runtime) PlayerSessionClose(id uint64)                     { nativePlayerSessionClose(id) }
func (r *Runtime) PlayerSessionPlay(id uint64)                      { nativePlayerSessionPlay(id) }
func (r *Runtime) PlayerSessionPause(id uint64)                     { nativePlayerSessionPause(id) }
func (r *Runtime) PlayerSessionSeek(id uint64, posUs int64)         { nativePlayerSessionSeek(id, posUs) }
func (r *Runtime) PlayerSessionSetRateMilli(id uint64, rm uint32)   { nativePlayerSessionSetRateMilli(id, rm) }
func (r *Runtime) PlayerSessionSetVolumeMilli(id uint64, vm uint32) { nativePlayerSessionSetVolumeMilli(id, vm) }
func (r *Runtime) PlayerSessionSetMuted(id uint64, m bool)          { nativePlayerSessionSetMuted(id, m) }
func (r *Runtime) PlayerSessionSetLoop(id uint64, l bool)           { nativePlayerSessionSetLoop(id, l) }
func (r *Runtime) PlayerSessionPoll(id uint64) (FramePacket, bool) {
	var pkt FramePacket
	if !nativePlayerSessionPoll(id, &pkt) {
		return FramePacket{}, false
	}
	return pkt, true
}
func (r *Runtime) PlayerSessionWait(id, lastSeq uint64, lastState, timeoutMs uint32) (FramePacket, bool, bool) {
	var pkt FramePacket
	ok, supported := nativePlayerSessionWait(id, lastSeq, lastState, timeoutMs, &pkt)
	if !supported {
		return FramePacket{}, false, false
	}
	if !ok {
		return FramePacket{}, false, true
	}
	return pkt, true, true
}
func (r *Runtime) PlayerSessionReadBack(id uint64, dst []byte) (int, int, int, bool) {
	return nativePlayerSessionReadBack(id, dst)
}
func (r *Runtime) PlayerSessionError(id uint64) string {
	return nativePlayerSessionError(id)
}

var (
	smartWarpMu sync.Mutex
	lastWarpWX  uint32 = 1000
	lastWarpWY  uint32 = 1000
)

// SetSmartWarp configures xo-player's GPU non-linear panorama warp factors
// (1.0 = off, up to 1.25). Center pixels maintain true 1:1 aspect ratio while
// outer edges absorb minor stage-vs-video aspect gaps with 0% cropping.
func SetSmartWarp(wx, wy float32) {
	clampMilli := func(v float32) uint32 {
		if v <= 1.001 {
			return 1000
		}
		if v > 1.25 {
			v = 1.25
		}
		return uint32(v*1000 + 0.5)
	}
	xm, ym := clampMilli(wx), clampMilli(wy)
	smartWarpMu.Lock()
	if xm == lastWarpWX && ym == lastWarpWY {
		smartWarpMu.Unlock()
		return
	}
	lastWarpWX, lastWarpWY = xm, ym
	smartWarpMu.Unlock()
	nativePlayerSetSmartWarp(xm, ym)
}

// SetSrLive synchronously pushes Super-Resolution mode, sharpness, color preset,
// split-screen A/B compare, and target resolution directly into xo-player's D3D11
// render pipeline (<0.3ms immediate refresh on both playing and paused frames).
func SetSrLive(srMode string, sharpness float32, colorPreset string, splitCompare bool, target string, upscale2K bool) {
	var mode uint32 = 1 // Tap10
	switch srMode {
	case "off":
		mode = 0
	case "tap14":
		mode = 2
	}
	if sharpness < 0 {
		sharpness = 0
	} else if sharpness > 1 {
		sharpness = 1
	}
	sharpMilli := uint32(sharpness*1000 + 0.5)
	var colorMode uint32
	switch colorPreset {
	case "vivid":
		colorMode = 1
	case "cinema":
		colorMode = 2
	case "eyecare":
		colorMode = 3
	}
	var splitMilli uint32
	if splitCompare {
		splitMilli = 500
	}
	var targetMode uint32
	switch target {
	case "2k":
		targetMode = 1
	case "4kmax":
		targetMode = 2
	}
	var up2k uint32
	if upscale2K {
		up2k = 1
	}
	nativePlayerSetSrLive(mode, sharpMilli, colorMode, splitMilli, targetMode, up2k)
}
