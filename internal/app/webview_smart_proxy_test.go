//go:build windows

package app

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestIsDomesticDirectHost(t *testing.T) {
	direct := []string{
		"www.douyin.com:443",
		"www-hj.douyin.com:443",
		"sso.douyin.com",
		"lf-douyin-pc-web.douyinstatic.com:443",
		"lf-rc1.yhgfb-cn-static.com:443",
		"imagex.bytedanceapi.com:443",
		"verify.snssdk.com:443",
		"lf-cdn-tos.bytescm.com",
		"passport.bilibili.com:443",
		"static.geetest.com:443",
		"127.0.0.1:8080",
		"localhost:443",
		"api.example.cn:443",
	}
	for _, h := range direct {
		if !isDomesticDirectHost(h) {
			t.Errorf("isDomesticDirectHost(%q) = false, want true", h)
		}
	}
	overseas := []string{
		"www.youtube.com:443",
		"accounts.google.com:443",
		"www.tiktok.com:443",
		"github.com:443",
	}
	for _, h := range overseas {
		if isDomesticDirectHost(h) {
			t.Errorf("isDomesticDirectHost(%q) = true, want false", h)
		}
	}
}

func TestSmartWebViewProxyFallsBackToDirectOnDeadSystemProxy(t *testing.T) {
	// Target HTTP server reachable directly.
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "direct-ok")
	}))
	defer target.Close()

	// Allocate and immediately close a local port to simulate a dead/stale system proxy.
	deadLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := deadLn.Addr().String()
	_ = deadLn.Close()
	deadProxyURL, _ := url.Parse("http://" + deadAddr)

	var lookupCalls int
	p, err := newSmartWebViewProxy(func(string) *url.URL {
		lookupCalls++
		return deadProxyURL
	})
	if err != nil {
		t.Fatal(err)
	}
	// Treat test target as non-domestic so the dead-proxy fallback path is actually exercised.
	p.directCheck = func(string) bool { return false }
	defer p.close()

	// Send an HTTP request via our smart proxy: dead system proxy must NOT fail,
	// it must seamlessly fall back to direct and return 200 OK.
	pURL, _ := url.Parse("http://" + p.addr)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pURL)}}
	resp, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("GET via smart proxy failed: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != "direct-ok" {
		t.Fatalf("got %d %q, want 200 direct-ok", resp.StatusCode, string(body))
	}

	// Also verify CONNECT tunnel falls back to direct cleanly.
	tURL, _ := url.Parse(target.URL)
	conn, err := net.Dial("tcp", p.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "CONNECT "+tURL.Host+" HTTP/1.1\r\nHost: "+tURL.Host+"\r\n\r\n")
	br := bufio.NewReader(conn)
	cResp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("CONNECT response failed: %v", err)
	}
	_ = cResp.Body.Close()
	if cResp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT status = %d, want 200", cResp.StatusCode)
	}
	_, _ = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: "+tURL.Host+"\r\nConnection: close\r\n\r\n")
	raw, _ := io.ReadAll(br)
	if !strings.Contains(string(raw), "direct-ok") {
		t.Fatalf("tunneled reply missing direct-ok: %q", string(raw))
	}
	if lookupCalls < 2 {
		t.Fatalf("expected systemLookup to be tried for both HTTP and CONNECT, got %d", lookupCalls)
	}
}

func TestBuildWebViewDomesticBypassList(t *testing.T) {
	list := buildWebViewDomesticBypassList()
	for _, want := range []string{"<local>", "*.douyin.com", "*.bytedance.com", "*.bilibili.com", "*.geetest.com"} {
		if !strings.Contains(list, want) {
			t.Errorf("bypass list missing %q", want)
		}
	}
	if strings.Contains(list, "<-loopback>") {
		t.Errorf("bypass list must not disable loopback bypass (<-loopback>)")
	}
}
