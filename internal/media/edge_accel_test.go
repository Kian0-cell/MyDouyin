package media

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestEdgeTurboV5PasswordlessDefaultAndClearToken(t *testing.T) {
	if DefaultEdgeToken != "" {
		t.Fatalf("DefaultEdgeToken = %q, want empty (passwordless)", DefaultEdgeToken)
	}
	prev := GetEdgeConfig()
	t.Cleanup(func() {
		SetEdgeConfig(prev.Enabled, prev.BaseURL, prev.Token, prev.VideoMode)
		SetEdgeOptIP(prev.OptIP)
	})

	SetEdgeConfig(true, DefaultEdgeBaseURL, "temp-secret", "smart")
	if got := GetEdgeConfig().Token; got != "temp-secret" {
		t.Fatalf("token after set = %q, want temp-secret", got)
	}
	SetEdgeConfig(true, DefaultEdgeBaseURL, "", "smart")
	if got := GetEdgeConfig().Token; got != "" {
		t.Fatalf("token after clear = %q, want empty", got)
	}
}

func TestEdgeTurboV5CircuitBreakerAndFakeIPGuard(t *testing.T) {
	resetEdgeHealth()
	t.Cleanup(resetEdgeHealth)

	if !edgeIsHealthy() {
		t.Fatal("expected healthy circuit initially")
	}
	recordEdgeFailure()
	if !edgeIsHealthy() {
		t.Fatal("single failure should not trip breaker")
	}
	recordEdgeFailure()
	if edgeIsHealthy() {
		t.Fatal("second consecutive failure should trip breaker")
	}
	if sec := edgeCircuitRemainingSec(); sec <= 0 {
		t.Fatalf("expected positive cooldown, got %d", sec)
	}
	resetEdgeHealth()
	if !edgeIsHealthy() {
		t.Fatal("resetEdgeHealth did not restore healthy state")
	}

	if !isPrivateOrFakeIP(net.ParseIP("198.18.0.12")) || !isPrivateOrFakeIP(net.ParseIP("198.19.255.1")) {
		t.Fatal("Clash/Mihomo FakeIP 198.18.0.0/15 must be rejected")
	}
	if isPrivateOrFakeIP(net.ParseIP("119.29.29.29")) {
		t.Fatal("public IP wrongly classified as fake/private")
	}
}

func TestEdgeTurboV5DirectFirstHedgedRaceAndHeaderForward(t *testing.T) {
	prev := GetEdgeConfig()
	t.Cleanup(func() {
		SetEdgeConfig(prev.Enabled, prev.BaseURL, prev.Token, prev.VideoMode)
		resetEdgeHealth()
	})

	var gotRef, gotUA, gotToken string
	edgeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRef = r.Header.Get("X-Orig-Referer")
		gotUA = r.Header.Get("X-Orig-UA")
		gotToken = r.Header.Get("X-Edge-Token")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("from-edge"))
	}))
	defer edgeSrv.Close()

	SetEdgeConfig(true, edgeSrv.URL, "", "all")

	// 1. Fast direct domestic CDN wins immediately without touching Edge!
	fastDirectClient := &http.Client{
		Transport: edgeTestRT(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(io.LimitReader(zeroReader{}, 9)),
				Header:     make(http.Header),
			}, nil
		}),
	}
	reqFast, _ := http.NewRequest(http.MethodGet, "https://v26-web.douyinvod.com/test.mp4", nil)
	resp, err := fetch(fastDirectClient, reqFast)
	if err != nil {
		t.Fatalf("fast direct fetch error: %v", err)
	}
	resp.Body.Close()
	if gotRef != "" {
		t.Fatalf("fast domestic direct should not wait on Edge")
	}

	// 2. Stalled domestic CDN (>280ms) automatically hedges to Edge & forwards Referer/UA with NO X-Edge-Token!
	slowDirectClient := &http.Client{
		Transport: edgeTestRT(func(r *http.Request) (*http.Response, error) {
			select {
			case <-time.After(1200 * time.Millisecond):
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(io.LimitReader(zeroReader{}, 4)), Header: make(http.Header)}, nil
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}),
	}
	reqSlow, _ := http.NewRequest(http.MethodGet, "https://upos-sz-mirrorcos.bilivideo.com/test.m4s", nil)
	reqSlow.Header.Set("Referer", "https://www.bilibili.com/")
	reqSlow.Header.Set("User-Agent", "XoDouyin-Test/5.0")
	t0 := time.Now()
	resp2, err := fetch(slowDirectClient, reqSlow)
	if err != nil {
		t.Fatalf("hedged race failed: %v", err)
	}
	body, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if string(body) != "from-edge" {
		t.Fatalf("body = %q, want from-edge", string(body))
	}
	if elapsed := time.Since(t0); elapsed > 900*time.Millisecond {
		t.Fatalf("hedged race took too long: %v", elapsed)
	}
	if gotRef != "https://www.bilibili.com/" || gotUA != "XoDouyin-Test/5.0" || gotToken != "" {
		t.Fatalf("forwarded headers = ref:%q ua:%q token:%q", gotRef, gotUA, gotToken)
	}
}

func TestEdgeTurboV5CrossOceanHairpinGuard(t *testing.T) {
	orig := GetEdgeConfig()
	defer func() {
		SetEdgeConfig(orig.Enabled, orig.BaseURL, orig.Token, orig.VideoMode)
		recordEdgePoPInfo("", "", false)
	}()

	SetEdgeConfig(true, DefaultEdgeBaseURL, "", "all")
	domReq, _ := http.NewRequest(http.MethodGet, "https://v26-web.douyinvod.com/test.mp4", nil)
	ovReq, _ := http.NewRequest(http.MethodGet, "https://rr1---sn.googlevideo.com/videoplayback", nil)

	// Case 1: Mainland China user detoured to Seattle (SEA) cross-ocean PoP.
	// Domestic China CDN must NEVER race SEA even in "all" mode (prevent Pacific hairpinning).
	recordEdgePoPInfo("SEA", "CN", true)
	if delay, failover := edgeMediaPlan(domReq); delay >= 0 || !failover {
		t.Fatalf("CN+SEA domestic plan = (%v, %v), want (-1, true)", delay, failover)
	}
	// Overseas CDN still races Edge normally.
	if delay, failover := edgeMediaPlan(ovReq); delay <= 0 || !failover {
		t.Fatalf("CN+SEA overseas plan = (%v, %v), want (>0, true)", delay, failover)
	}

	// Case 2: Mainland China user reaches nearby HKG PoP (not cross-ocean).
	recordEdgePoPInfo("HKG", "CN", false)
	if delay, failover := edgeMediaPlan(domReq); delay != 280*time.Millisecond || !failover {
		t.Fatalf("CN+HKG domestic plan = (%v, %v), want (280ms, true)", delay, failover)
	}

	// Case 3: German user reaches nearby FRA PoP (dynamic global Anycast).
	recordEdgePoPInfo("FRA", "DE", false)
	if delay, failover := edgeMediaPlan(domReq); delay != 280*time.Millisecond || !failover {
		t.Fatalf("DE+FRA domestic plan = (%v, %v), want (280ms, true)", delay, failover)
	}
}

type edgeTestRT func(*http.Request) (*http.Response, error)

func (f edgeTestRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { return len(p), nil }
