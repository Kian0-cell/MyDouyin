package media

import (
	"context"
	"net"
	"net/http"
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

	// Domestic China API & video/image CDN suffixes: always resolve via local
	// ISP DNS first so an overseas Cloudflare PoP (e.g. FRA) never poisons local
	// China CDN routes with distant/unreachable IPs.
	domesticDNSSuffixes = []string{
		"douyin.com", "douyinpic.com", "douyinvod.com", "douyincdn.com",
		"bytedance.com", "byteimg.com", "bytecdn.cn", "zjcdn.com", "snssdk.com", "ixigua.com", "amemv.com",
		"bilibili.com", "bilivideo.com", "bilivideo.cn", "hdslb.com", "biliapi.net", "biliapi.com",
		"fqnovelpic.com", "fqnovelvod.com", "fqnovel.com", "pstatp.com", "toutiao.com",
	}
)

const mediaDNSTTL = 5 * time.Minute

func isDomesticDNSHost(host string) bool {
	return hostMatchesSuffix(host, domesticDNSSuffixes)
}

// FastDialContext resolves hostnames with a 5-minute in-memory cache and uses
// staggered parallel Happy-Eyeballs dialing (preferring IPv4) so a single slow
// or unreachable CDN IP never causes a 6–12 second serial stall.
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

// PrewarmDNS asynchronously populates the in-memory DNS cache via local OS DNS
// for core domestic API & CDN hosts at app launch.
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
		if conn, err := dialIPsHappyEyeballs(ctx, base, network, port, ips); err == nil {
			return conn, nil
		}
		// Evict stale cache entry and fall back once to OS dial
		mediaDNSMu.Lock()
		delete(mediaDNSCache, lowerHost)
		mediaDNSMu.Unlock()
		return base.DialContext(ctx, network, addr)
	}
}

// dialIPsHappyEyeballs races up to 3 candidate IPs concurrently with a 100ms
// stagger and 2.2s per-attempt timeout; the fastest TCP connection wins and
// slower attempts are cancelled immediately.
func dialIPsHappyEyeballs(ctx context.Context, base *net.Dialer, network, port string, ips []net.IP) (net.Conn, error) {
	if len(ips) == 1 {
		dCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		defer cancel()
		return base.DialContext(dCtx, network, net.JoinHostPort(ips[0].String(), port))
	}
	limit := len(ips)
	if limit > 3 {
		limit = 3
	}
	type dialRes struct {
		conn net.Conn
		err  error
	}
	raceCtx, cancelRace := context.WithCancel(ctx)
	defer cancelRace()

	ch := make(chan dialRes, limit)
	for i := 0; i < limit; i++ {
		ip := ips[i]
		delay := time.Duration(i) * 100 * time.Millisecond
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
			attemptCtx, cancelAttempt := context.WithTimeout(raceCtx, 2200*time.Millisecond)
			defer cancelAttempt()
			c, err := base.DialContext(attemptCtx, network, net.JoinHostPort(ip.String(), port))
			if err != nil {
				ch <- dialRes{err: err}
				return
			}
			// If another goroutine already won, close this extra socket cleanly.
			if raceCtx.Err() != nil {
				c.Close()
				ch <- dialRes{err: raceCtx.Err()}
				return
			}
			ch <- dialRes{conn: c}
		}()
	}

	var lastErr error
	var winner net.Conn
	for i := 0; i < limit; i++ {
		res := <-ch
		if res.conn != nil {
			if winner == nil {
				winner = res.conn
				cancelRace()
			} else {
				_ = res.conn.Close()
			}
		} else if res.err != nil {
			lastErr = res.err
		}
	}
	if winner != nil {
		return winner, nil
	}
	return nil, lastErr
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

func smartDNSLookup(ctx context.Context, host string) []net.IP {
	enabled, _, eHost := currentEdge()
	useEdge := enabled && host != eHost

	// Domestic China video/image CDNs: ALWAYS prefer local ISP DNS first so
	// overseas Cloudflare PoPs (e.g. FRA) never inject slow overseas CDN IPs.
	// Only fall back to Edge DoH if local DNS fails or takes > 550ms.
	if isDomesticDNSHost(host) {
		if !useEdge {
			return lookupOSIPs(ctx, host)
		}
		localCh := make(chan []net.IP, 1)
		go func() {
			localCh <- lookupOSIPs(ctx, host)
		}()
		t := time.NewTimer(550 * time.Millisecond)
		defer t.Stop()
		select {
		case ips := <-localCh:
			if len(ips) > 0 {
				return ips
			}
			return lookupViaEdgeDoH(ctx, host)
		case <-t.C:
			edgeCh := make(chan []net.IP, 1)
			go func() {
				edgeCh <- lookupViaEdgeDoH(ctx, host)
			}()
			select {
			case ips := <-localCh:
				if len(ips) > 0 {
					return ips
				}
				return <-edgeCh
			case ips := <-edgeCh:
				if len(ips) > 0 {
					return ips
				}
				return <-localCh
			case <-ctx.Done():
				return nil
			}
		case <-ctx.Done():
			return nil
		}
	}

	// Overseas domains (YouTube / TikTok / GitHub): race local + Edge DoH immediately!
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
