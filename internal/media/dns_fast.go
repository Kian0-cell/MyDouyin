package media

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type cachedDNS struct {
	ips       []net.IP
	expiresAt time.Time
}

var (
	mediaDNSMu    sync.RWMutex
	mediaDNSCache = map[string]cachedDNS{}

	// fastIPCache remembers the IP that most recently won TCP handshake for a
	// CDN host so subsequent Range requests connect directly to the fastest
	// local PoP on the very first attempt.
	fastIPMu    sync.RWMutex
	fastIPCache = map[string]string{}

	// Domestic China API & video/image CDN suffixes: ALWAYS resolve via
	// Mainland China direct DoH (AliDNS 223.5.5.5 + DNSPod 1.12.12.12) + local
	// OS DNS racing so neither slow ISP resolvers nor overseas Cloudflare PoPs
	// nor VPN FakeIP tables ever degrade domestic video startup.
	domesticDNSSuffixes = []string{
		"douyin.com", "douyinpic.com", "douyinvod.com", "douyincdn.com",
		"bytedance.com", "byteimg.com", "bytecdn.cn", "zjcdn.com", "snssdk.com", "ixigua.com", "amemv.com",
		"bilibili.com", "bilivideo.com", "bilivideo.cn", "hdslb.com", "biliapi.net", "biliapi.com",
		"fqnovelpic.com", "fqnovelvod.com", "fqnovel.com", "pstatp.com", "toutiao.com",
		"rr.tv", "rrsp.com", "huya.com", "douyu.com", "douyucdn.cn", "msstatic.com",
	}

	// Direct-IP domestic DoH client (bypasses system proxy & OS DNS completely
	// by dialing 223.5.5.5:443 / 1.12.12.12:443 directly on Mainland networks).
	domesticDoHClient = &http.Client{
		Transport: &http.Transport{
			Proxy: nil, // MUST bypass VPN/proxy so Alibaba/Tencent return true local ISP CDN IPs!
			DialContext: (&net.Dialer{
				Timeout:   1500 * time.Millisecond,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:   true,
			MaxIdleConns:        16,
			MaxIdleConnsPerHost: 8,
			IdleConnTimeout:     90 * time.Second,
			TLSHandshakeTimeout: 1500 * time.Millisecond,
		},
		Timeout: 1800 * time.Millisecond,
	}
)

const mediaDNSTTL = 5 * time.Minute

func isDomesticDNSHost(host string) bool {
	return hostMatchesSuffix(host, domesticDNSSuffixes)
}

// FastDialContext resolves hostnames with a 5-minute in-memory cache and uses
// staggered parallel Happy-Eyeballs dialing (preferring IPv4 + sticky fastest IP)
// so a single slow or unreachable CDN IP never causes a multi-second stall.
func FastDialContext(base *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return fastDialContext(base)
}

// TuneDefaultTransport upgrades http.DefaultTransport across desktop and mobile
// with IPv4-first cached DNS, Happy-Eyeballs dialing, larger per-host connection
// pools, and 64 KiB socket buffers.
func TuneDefaultTransport() {
	dt, ok := http.DefaultTransport.(*http.Transport)
	if !ok || dt == nil {
		return
	}
	dt.DialContext = fastDialContext(&net.Dialer{
		Timeout:   4 * time.Second,
		KeepAlive: 30 * time.Second,
	})
	dt.ForceAttemptHTTP2 = true
	dt.MaxIdleConns = 128
	dt.MaxIdleConnsPerHost = 32
	dt.MaxConnsPerHost = 64
	dt.IdleConnTimeout = 90 * time.Second
	dt.TLSHandshakeTimeout = 5 * time.Second
	dt.ExpectContinueTimeout = 1 * time.Second
	dt.ReadBufferSize = 64 << 10
	dt.WriteBufferSize = 64 << 10
}

// PrewarmDNS asynchronously populates the in-memory DNS cache for core API & CDN hosts.
func PrewarmDNS(hosts ...string) {
	for _, h := range hosts {
		host := strings.ToLower(strings.TrimSpace(h))
		if host == "" {
			continue
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
			defer cancel()
			_ = lookupMediaIPs(ctx, host)
		}()
	}
}

func reorderWithStickyFastIP(host string, ips []net.IP) []net.IP {
	if len(ips) <= 1 {
		return ips
	}
	fastIPMu.RLock()
	best := fastIPCache[host]
	fastIPMu.RUnlock()
	if best == "" {
		return ips
	}
	for i, ip := range ips {
		if ip.String() == best {
			if i == 0 {
				return ips
			}
			out := make([]net.IP, len(ips))
			out[0] = ip
			copy(out[1:], ips[:i])
			copy(out[1+i:], ips[i+1:])
			return out
		}
	}
	return ips
}

func recordStickyFastIP(host, ip string) {
	if host == "" || ip == "" {
		return
	}
	fastIPMu.Lock()
	if len(fastIPCache) > 256 {
		fastIPCache = map[string]string{}
	}
	fastIPCache[host] = ip
	fastIPMu.Unlock()
}

func fastDialContext(base *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil || net.ParseIP(host) != nil || host == "localhost" {
			return base.DialContext(ctx, network, addr)
		}
		lowerHost := strings.ToLower(host)
		ips := lookupMediaIPs(ctx, lowerHost)
		if len(ips) == 0 {
			return base.DialContext(ctx, network, addr)
		}
		ordered := reorderWithStickyFastIP(lowerHost, ips)
		if conn, winnerIP, err := dialIPsHappyEyeballs(ctx, base, network, port, ordered); err == nil {
			recordStickyFastIP(lowerHost, winnerIP)
			return conn, nil
		}
		// Evict stale cache entry & sticky IP and fall back once to OS dial.
		mediaDNSMu.Lock()
		delete(mediaDNSCache, lowerHost)
		mediaDNSMu.Unlock()
		fastIPMu.Lock()
		delete(fastIPCache, lowerHost)
		fastIPMu.Unlock()
		return base.DialContext(ctx, network, addr)
	}
}

// dialIPsHappyEyeballs races up to 3 candidate IPs concurrently with a 75ms
// stagger and 2.0s per-attempt timeout; the fastest TCP connection wins and
// slower attempts are cancelled immediately.
func dialIPsHappyEyeballs(ctx context.Context, base *net.Dialer, network, port string, ips []net.IP) (net.Conn, string, error) {
	if len(ips) == 1 {
		dCtx, cancel := context.WithTimeout(ctx, 2200*time.Millisecond)
		defer cancel()
		ipStr := ips[0].String()
		c, err := base.DialContext(dCtx, network, net.JoinHostPort(ipStr, port))
		return c, ipStr, err
	}
	limit := len(ips)
	if limit > 3 {
		limit = 3
	}
	type dialRes struct {
		conn net.Conn
		ip   string
		err  error
	}
	raceCtx, cancelRace := context.WithCancel(ctx)
	defer cancelRace()

	ch := make(chan dialRes, limit)
	for i := 0; i < limit; i++ {
		ipStr := ips[i].String()
		delay := time.Duration(i) * 75 * time.Millisecond
		go func() {
			if delay > 0 {
				t := time.NewTimer(delay)
				select {
				case <-raceCtx.Done():
					t.Stop()
					ch <- dialRes{err: raceCtx.Err()}
					return
				case <-t.C:
				}
			}
			attemptCtx, cancelAttempt := context.WithTimeout(raceCtx, 2000*time.Millisecond)
			defer cancelAttempt()
			c, err := base.DialContext(attemptCtx, network, net.JoinHostPort(ipStr, port))
			if err != nil {
				ch <- dialRes{err: err}
				return
			}
			if raceCtx.Err() != nil {
				c.Close()
				ch <- dialRes{err: raceCtx.Err()}
				return
			}
			ch <- dialRes{conn: c, ip: ipStr}
		}()
	}

	var lastErr error
	var winner net.Conn
	var winnerIP string
	for i := 0; i < limit; i++ {
		res := <-ch
		if res.conn != nil {
			if winner == nil {
				winner = res.conn
				winnerIP = res.ip
				cancelRace()
			} else {
				_ = res.conn.Close()
			}
		} else if res.err != nil {
			lastErr = res.err
		}
	}
	if winner != nil {
		return winner, winnerIP, nil
	}
	return nil, "", lastErr
}

func lookupMediaIPs(ctx context.Context, host string) []net.IP {
	now := time.Now()
	lowerHost := strings.ToLower(host)
	mediaDNSMu.RLock()
	ent, ok := mediaDNSCache[lowerHost]
	mediaDNSMu.RUnlock()
	if ok && now.Before(ent.expiresAt) && len(ent.ips) > 0 {
		return ent.ips
	}

	resolveCtx, cancel := context.WithTimeout(ctx, 2200*time.Millisecond)
	defer cancel()

	ordered := smartDNSLookup(resolveCtx, lowerHost)
	if len(ordered) == 0 {
		return nil
	}
	mediaDNSMu.Lock()
	if len(mediaDNSCache) > 256 {
		for k, v := range mediaDNSCache {
			if !now.Before(v.expiresAt) {
				delete(mediaDNSCache, k)
			}
		}
		if len(mediaDNSCache) > 256 {
			mediaDNSCache = map[string]cachedDNS{}
		}
	}
	mediaDNSCache[lowerHost] = cachedDNS{ips: ordered, expiresAt: now.Add(mediaDNSTTL)}
	mediaDNSMu.Unlock()
	return ordered
}

func isPrivateOrFakeIP(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	// Reject Clash/Mihomo FakeIP range (198.18.0.0/15) and loopback/unspecified
	// for direct domestic CDN dialing so domestic video never stalls on FakeIP!
	if v4[0] == 198 && (v4[1] == 18 || v4[1] == 19) {
		return true
	}
	return v4[0] == 0 || v4[0] == 127
}

func lookupOSIPs(ctx context.Context, host string) []net.IP {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addrs) == 0 {
		return nil
	}
	var v4, v6 []net.IP
	for _, a := range addrs {
		if a.IP.To4() != nil {
			v4 = append(v4, a.IP)
		} else {
			v6 = append(v6, a.IP)
		}
	}
	return append(v4, v6...)
}

// lookupDomesticDoH resolves a domestic China host directly via AliDNS
// (https://223.5.5.5/resolve) or DNSPod (https://1.12.12.12/resolve) by raw IP
// (zero proxy, zero OS DNS recursion), returning genuine local ISP CDN IPs in ~10-25ms.
func lookupDomesticDoH(ctx context.Context, endpoint, host string) []net.IP {
	reqCtx, cancel := context.WithTimeout(ctx, 1400*time.Millisecond)
	defer cancel()
	reqURL := endpoint + "?name=" + url.QueryEscape(host) + "&type=A"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/dns-json")
	resp, err := domesticDoHClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var payload struct {
		Answer []struct {
			Type int    `json:"type"`
			Data string `json:"data"`
		} `json:"Answer"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<10)).Decode(&payload); err != nil {
		return nil
	}
	var out []net.IP
	for _, ans := range payload.Answer {
		if ans.Type != 1 {
			continue
		}
		if ip := net.ParseIP(strings.TrimSpace(ans.Data)); ip != nil && ip.To4() != nil && !isPrivateOrFakeIP(ip) {
			out = append(out, ip)
		}
	}
	return out
}

// lookupDomesticFast races AliDNS (223.5.5.5), DNSPod (1.12.12.12), and OS DNS
// simultaneously. If OS DNS returns a Clash FakeIP (198.18.x.x), the real
// Mainland CDN IP from AliDNS/DNSPod wins so domestic video plays direct at full speed!
func lookupDomesticFast(ctx context.Context, host string) []net.IP {
	type res struct {
		ips    []net.IP
		fromOS bool
	}
	ch := make(chan res, 3)
	go func() { ch <- res{ips: lookupDomesticDoH(ctx, "https://223.5.5.5/resolve", host)} }()
	go func() { ch <- res{ips: lookupDomesticDoH(ctx, "https://1.12.12.12/resolve", host)} }()
	go func() { ch <- res{ips: lookupOSIPs(ctx, host), fromOS: true} }()

	var fallbackOS []net.IP
	for i := 0; i < 3; i++ {
		select {
		case r := <-ch:
			if len(r.ips) == 0 {
				continue
			}
			// Filter out VPN FakeIPs (198.18.0.0/15) from OS DNS when AliDNS/DNSPod are still racing.
			if r.fromOS && isPrivateOrFakeIP(r.ips[0]) {
				fallbackOS = r.ips
				continue
			}
			return r.ips
		case <-ctx.Done():
			return fallbackOS
		}
	}
	return fallbackOS
}

func smartDNSLookup(ctx context.Context, host string) []net.IP {
	enabled, _, eHost := currentEdge()
	useEdge := enabled && host != eHost && edgeIsHealthy()

	// Domestic China video/image CDNs: ALWAYS race local AliDNS + DNSPod + OS DNS
	// (bypassing VPN FakeIP & slow ISP DNS). Never poison with overseas CF IPs!
	if isDomesticDNSHost(host) {
		if enabled {
			if ips := lookupDomesticFast(ctx, host); len(ips) > 0 {
				return ips
			}
		} else {
			if ips := lookupOSIPs(ctx, host); len(ips) > 0 {
				return ips
			}
		}
		if useEdge {
			return lookupViaEdgeDoH(ctx, host)
		}
		return nil
	}

	// Overseas domains (YouTube / TikTok / GitHub): race OS DNS + healthy Edge DoH!
	if !useEdge {
		return lookupOSIPs(ctx, host)
	}
	ch := make(chan []net.IP, 2)
	go func() { ch <- lookupOSIPs(ctx, host) }()
	go func() { ch <- lookupViaEdgeDoH(ctx, host) }()
	first := <-ch
	if len(first) > 0 {
		return first
	}
	return <-ch
}
