//go:build windows

package app

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"golang.org/x/net/proxy"

	"douyin/internal/netproxy"
)

// Domestic login/verification/CDN domains that must ALWAYS bypass Windows
// system proxies in Edge WebView2 so stale, toggling, or slow system proxies
// (e.g. Clash/v2rayN on 127.0.0.1:10808) never cause ERR_PROXY_CONNECTION_FAILED
// or false overseas captcha challenges on Douyin/Bilibili/Hongguo/Live logins.
var webViewDomesticSuffixes = []string{
	"douyin.com",
	"iesdouyin.com",
	"douyinpic.com",
	"douyinvod.com",
	"douyincdn.com",
	"douyinstatic.com",
	"douyinliving.com",
	"yhgfb-cn-static.com",
	"bytedance.com",
	"bytedance.net",
	"bytedanceapi.com",
	"byteimg.com",
	"bytegoofy.com",
	"bytedns.net",
	"bytednsdoc.com",
	"bytescm.com",
	"byted-static.com",
	"bytetos.com",
	"bytegecko.com",
	"byteacctimg.com",
	"bytevcloudcdn.com",
	"bytedapm.com",
	"ibytedapm.com",
	"ecombdapi.com",
	"ecombdimg.com",
	"snssdk.com",
	"amemv.com",
	"ixigua.com",
	"pstatp.com",
	"toutiao.com",
	"toutiaostatic.com",
	"toutiaovod.com",
	"toutiaocloud.com",
	"zijieapi.com",
	"zjcdn.com",
	"volccdn.com",
	"volcengine.com",
	"oceanengine.com",
	"bdurl.net",
	"tiktokcdn-cn.com",
	"bilibili.com",
	"hdslb.com",
	"bilivideo.com",
	"bilivideo.cn",
	"bilivideo.net",
	"acgvideo.com",
	"biliapi.net",
	"biliapi.com",
	"biligame.com",
	"b23.tv",
	"fqnovel.com",
	"fqnovelpic.com",
	"douyu.com",
	"huya.com",
	"cctv.com",
	"cntv.cn",
	"ximalaya.com",
	"xmcdn.com",
	"geetest.com",
	"gtimg.com",
	"alipan.com",
	"aliyundrive.com",
}

func buildWebViewDomesticBypassList() string {
	parts := make([]string, 0, len(webViewDomesticSuffixes)*2+4)
	parts = append(parts, "<local>", "localhost", "127.0.0.1", "[::1]")
	for _, d := range webViewDomesticSuffixes {
		parts = append(parts, "*."+d, d)
	}
	return strings.Join(parts, ";")
}

func isDomesticDirectHost(hostPort string) bool {
	host := strings.TrimSpace(hostPort)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "" || host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	if strings.HasSuffix(host, ".cn") {
		return true
	}
	for _, suf := range webViewDomesticSuffixes {
		if host == suf || strings.HasSuffix(host, "."+suf) {
			return true
		}
	}
	return false
}

type smartWebViewProxy struct {
	addr         string
	server       *http.Server
	systemLookup func(scheme string) *url.URL
	directCheck  func(hostPort string) bool
	directDialer *net.Dialer
}

func newSmartWebViewProxy(systemLookup func(scheme string) *url.URL) (*smartWebViewProxy, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	if systemLookup == nil {
		systemLookup = netproxy.System
	}
	p := &smartWebViewProxy{
		addr:         ln.Addr().String(),
		systemLookup: systemLookup,
		directCheck:  isDomesticDirectHost,
		directDialer: &net.Dialer{Timeout: 12 * time.Second, KeepAlive: 30 * time.Second},
	}
	p.server = &http.Server{
		Handler:           p,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       time.Minute,
	}
	go p.server.Serve(ln)
	return p, nil
}

func (p *smartWebViewProxy) close() {
	if p != nil && p.server != nil {
		_ = p.server.Close()
	}
}

func (p *smartWebViewProxy) dialTarget(ctx context.Context, target, scheme string) (net.Conn, *bufio.Reader, error) {
	if !p.directCheck(target) {
		if up := p.systemLookup(scheme); up != nil {
			conn, r, err := dialViaUpstreamProxy(ctx, up, target)
			if err == nil {
				return conn, r, nil
			}
			// Stale or unreachable system proxy: gracefully fall back to direct
			// instead of breaking the embedded WebView2 with ERR_PROXY_CONNECTION_FAILED.
			log.Printf("webview-proxy: system proxy %s unreachable for %s (%v), falling back to direct", up.Host, target, err)
		}
	}
	conn, err := p.directDialer.DialContext(ctx, "tcp", target)
	if err != nil {
		return nil, nil, err
	}
	return conn, nil, nil
}

func dialViaUpstreamProxy(ctx context.Context, up *url.URL, target string) (net.Conn, *bufio.Reader, error) {
	dialer := &net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}
	switch strings.ToLower(up.Scheme) {
	case "socks5", "socks5h":
		var auth *proxy.Auth
		if up.User != nil {
			pw, _ := up.User.Password()
			auth = &proxy.Auth{User: up.User.Username(), Password: pw}
		}
		sd, err := proxy.SOCKS5("tcp", up.Host, auth, dialer)
		if err != nil {
			return nil, nil, err
		}
		if cd, ok := sd.(proxy.ContextDialer); ok {
			c, err := cd.DialContext(ctx, "tcp", target)
			return c, nil, err
		}
		c, err := sd.Dial("tcp", target)
		return c, nil, err
	case "http", "https":
		rawConn, err := dialer.DialContext(ctx, "tcp", up.Host)
		if err != nil {
			return nil, nil, err
		}
		if strings.EqualFold(up.Scheme, "https") {
			tlsConn := tls.Client(rawConn, &tls.Config{ServerName: up.Hostname()})
			if err := tlsConn.HandshakeContext(ctx); err != nil {
				_ = rawConn.Close()
				return nil, nil, err
			}
			rawConn = tlsConn
		}
		_ = rawConn.SetDeadline(time.Now().Add(6 * time.Second))
		var hdr strings.Builder
		hdr.WriteString("CONNECT ")
		hdr.WriteString(target)
		hdr.WriteString(" HTTP/1.1\r\nHost: ")
		hdr.WriteString(target)
		hdr.WriteString("\r\nProxy-Connection: Keep-Alive\r\n")
		if up.User != nil {
			pw, _ := up.User.Password()
			cred := base64.StdEncoding.EncodeToString([]byte(up.User.Username() + ":" + pw))
			hdr.WriteString("Proxy-Authorization: Basic ")
			hdr.WriteString(cred)
			hdr.WriteString("\r\n")
		}
		hdr.WriteString("\r\n")
		if _, err := io.WriteString(rawConn, hdr.String()); err != nil {
			_ = rawConn.Close()
			return nil, nil, err
		}
		br := bufio.NewReader(rawConn)
		resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
		if err != nil {
			_ = rawConn.Close()
			return nil, nil, err
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			_ = rawConn.Close()
			return nil, nil, fmt.Errorf("proxy CONNECT %s", resp.Status)
		}
		_ = rawConn.SetDeadline(time.Time{})
		return rawConn, br, nil
	default:
		return nil, nil, fmt.Errorf("unsupported proxy scheme %q", up.Scheme)
	}
}

func (p *smartWebViewProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		target := r.Host
		if _, _, err := net.SplitHostPort(target); err != nil {
			target = net.JoinHostPort(target, "443")
		}
		remote, remoteBuf, err := p.dialTarget(r.Context(), target, "https")
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer remote.Close()
		client, clientRW, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer client.Close()
		if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		done := make(chan struct{}, 2)
		go func() {
			defer func() { done <- struct{}{} }()
			if remoteBuf != nil && remoteBuf.Buffered() > 0 {
				_, _ = io.CopyN(client, remoteBuf, int64(remoteBuf.Buffered()))
			}
			_, _ = io.Copy(client, remote)
			if tc, ok := client.(*net.TCPConn); ok {
				_ = tc.CloseWrite()
			}
		}()
		go func() {
			defer func() { done <- struct{}{} }()
			if clientRW != nil && clientRW.Reader.Buffered() > 0 {
				_, _ = io.CopyN(remote, clientRW.Reader, int64(clientRW.Reader.Buffered()))
			}
			_, _ = io.Copy(remote, client)
			if tc, ok := remote.(*net.TCPConn); ok {
				_ = tc.CloseWrite()
			}
		}()
		<-done
		<-done
		return
	}

	if r.URL.Scheme != "http" || r.URL.Host == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	target := r.URL.Host
	if _, _, err := net.SplitHostPort(target); err != nil {
		target = net.JoinHostPort(target, "80")
	}
	var tr *http.Transport
	if !p.directCheck(target) {
		if up := p.systemLookup("http"); up != nil {
			// Probe reachability only when forwarding HTTP; fall back to direct if unreachable.
			if c, err := net.DialTimeout("tcp", up.Host, 1500*time.Millisecond); err == nil {
				_ = c.Close()
				tr = netproxy.NewTransport(http.ProxyURL(up))
			}
		}
	}
	if tr == nil {
		tr = netproxy.NewTransport(nil)
	}
	defer tr.CloseIdleConnections()
	rp := &httputil.ReverseProxy{
		Transport: tr,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.Header.Del("Proxy-Authorization")
			pr.Out.URL.RawQuery = pr.In.URL.RawQuery
		},
	}
	rp.ServeHTTP(w, r)
}

// startDefaultWebViewSmartProxy starts a lightweight local split-proxy for the
// default Windows WebView2 environment so domestic login pages (Douyin, Bilibili,
// Hongguo, Live, Ximalaya) ALWAYS connect directly and never fail with
// ERR_PROXY_CONNECTION_FAILED when Windows system proxies are stale or toggling.
func startDefaultWebViewSmartProxy() func() {
	if existing := strings.ToLower(os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS")); strings.Contains(existing, "--proxy-server") ||
		strings.Contains(existing, "--no-proxy-server") || strings.Contains(existing, "--proxy-pac-url") {
		return func() {}
	}
	p, err := newSmartWebViewProxy(netproxy.System)
	if err != nil {
		log.Printf("webview-proxy: start failed: %v", err)
		return func() {}
	}
	args := fmt.Sprintf("--proxy-server=http://%s --proxy-bypass-list=%s", p.addr, buildWebViewDomesticBypassList())
	mygo.SetDefaultWebViewArgs(args)
	log.Printf("webview-proxy: smart direct-bypass active on http://%s", p.addr)
	return p.close
}
