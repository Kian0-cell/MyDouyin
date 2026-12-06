package media

import (
	"context"
	"net"
	"net/http"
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
)

const mediaDNSTTL = 5 * time.Minute

// FastDialContext resolves hostnames with a 5-minute in-memory cache and prefers
// IPv4 first to avoid multi-second hangs on broken dual-stack IPv6 routes.
func FastDialContext(base *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return fastDialContext(base)
}

// TuneDefaultTransport upgrades http.DefaultTransport across desktop and mobile
// with IPv4-first cached DNS, larger per-host connection pools, and 64 KiB
// socket buffers so covers, feeds, comments, and streams reuse warm sockets.
func TuneDefaultTransport() {
	dt, ok := http.DefaultTransport.(*http.Transport)
	if !ok || dt == nil {
		return
	}
	dt.DialContext = fastDialContext(&net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
	})
	dt.ForceAttemptHTTP2 = true
	dt.MaxIdleConns = 128
	dt.MaxIdleConnsPerHost = 32
	dt.MaxConnsPerHost = 64
	dt.IdleConnTimeout = 90 * time.Second
	dt.TLSHandshakeTimeout = 6 * time.Second
	dt.ExpectContinueTimeout = 1 * time.Second
	dt.ReadBufferSize = 64 << 10
	dt.WriteBufferSize = 64 << 10
}

// PrewarmDNS asynchronously populates the in-memory DNS cache for core API and
// CDN hosts at app launch so the first feed/video/cover load incurs zero DNS wait.
func PrewarmDNS(hosts ...string) {
	for _, h := range hosts {
		host := h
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

// fastDialContext resolves hostnames with a 5-minute in-memory cache and prefers
// IPv4 first to avoid multi-second hangs on broken mobile dual-stack IPv6 routes.
func fastDialContext(base *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil || net.ParseIP(host) != nil || host == "localhost" {
			return base.DialContext(ctx, network, addr)
		}
		ips := lookupMediaIPs(ctx, host)
		if len(ips) == 0 {
			return base.DialContext(ctx, network, addr)
		}
		var lastErr error
		for _, ip := range ips {
			conn, err := base.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		mediaDNSMu.Lock()
		delete(mediaDNSCache, host)
		mediaDNSMu.Unlock()
		if conn, err := base.DialContext(ctx, network, addr); err == nil {
			return conn, nil
		}
		return nil, lastErr
	}
}

func lookupMediaIPs(ctx context.Context, host string) []net.IP {
	now := time.Now()
	lowerHost := host
	mediaDNSMu.RLock()
	ent, ok := mediaDNSCache[lowerHost]
	mediaDNSMu.RUnlock()
	if ok && now.Before(ent.expiresAt) && len(ent.ips) > 0 {
		return ent.ips
	}

	resolveCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()

	// Race local OS DNS and Cloudflare Edge Turbo DoH in parallel: whichever
	// returns valid IPs first wins, giving zero regression when local DNS is fast
	// and instant recovery when local ISP DNS is slow or polluted.
	ordered := raceDNSLookup(resolveCtx, lowerHost)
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

func raceDNSLookup(ctx context.Context, host string) []net.IP {
	enabled, _, eHost := currentEdge()
	useEdge := enabled && host != eHost

	ch := make(chan []net.IP, 2)
	go func() {
		addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil || len(addrs) == 0 {
			ch <- nil
			return
		}
		var v4, v6 []net.IP
		for _, a := range addrs {
			if a.IP.To4() != nil {
				v4 = append(v4, a.IP)
			} else {
				v6 = append(v6, a.IP)
			}
		}
		ch <- append(v4, v6...)
	}()

	if !useEdge {
		return <-ch
	}

	go func() {
		ch <- lookupViaEdgeDoH(ctx, host)
	}()

	first := <-ch
	if len(first) > 0 {
		return first
	}
	return <-ch
}
