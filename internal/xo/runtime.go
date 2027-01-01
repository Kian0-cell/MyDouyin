// Package xo embeds and communicates with the self-developed Xo Rust Core
// (`xo_core.dll` / `libxo_core.a`) from Desktop Go without requiring CGO.
package xo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
	OK             bool   `json:"ok"`
	Engine         string `json:"engine"`
	Version        string `json:"version"`
	Protocol       string `json:"protocol"`
	UptimeSec      uint64 `json:"uptimeSec"`
	ModesCount     int    `json:"modesCount"`
	ActiveSessions int    `json:"activeSessions"`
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
	mu      sync.RWMutex
	active  bool
	info    Info
	ver     string
	dllPath string
	client  *http.Client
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

// Version returns the loaded Xo Rust Core version banner (e.g. "xo-rust/0.1.0 (xo-1)").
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
	return h, nil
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
