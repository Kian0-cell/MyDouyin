package main

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"
)

type dnsCacheEntry struct {
	ips       []net.IP
	expiresAt time.Time
}

var (
	netTuneOnce sync.Once
	dnsMu       sync.RWMutex
	dnsCache    = map[string]dnsCacheEntry{}
)

const dnsTTL = 5 * time.Minute

// tuneIOSNetwork installs a 5-minute in-memory DNS cache with IPv4-preferred fast
// dialing and a larger HTTP/2 connection pool on http.DefaultTransport so iOS
// video CDN lookups avoid repeated DNS latency and mobile IPv6 stalls.
func tuneIOSNetwork() {
	netTuneOnce.Do(func() {
		tr, ok := http.DefaultTransport.(*http.Transport)
		if !ok || tr == nil {
			return
		}
		baseDialer := &net.Dialer{
			Timeout:   4 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil || net.ParseIP(host) != nil || host == "localhost" {
				return baseDialer.DialContext(ctx, network, addr)
			}
			ips := lookupCachedIPs(ctx, host)
			if len(ips) == 0 {
				return baseDialer.DialContext(ctx, network, addr)
			}
			var lastErr error
			for _, ip := range ips {
				conn, err := baseDialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			// Drop stale cache on failure and fall back to fresh dial
			dnsMu.Lock()
			delete(dnsCache, host)
			dnsMu.Unlock()
			if conn, err := baseDialer.DialContext(ctx, network, addr); err == nil {
				return conn, nil
			}
			return nil, lastErr
		}
		tr.MaxIdleConns = 128
		tr.MaxIdleConnsPerHost = 24
		tr.IdleConnTimeout = 90 * time.Second
		tr.TLSHandshakeTimeout = 4 * time.Second
		tr.ForceAttemptHTTP2 = true
	})
}

func lookupCachedIPs(ctx context.Context, host string) []net.IP {
	now := time.Now()
	dnsMu.RLock()
	ent, ok := dnsCache[host]
	dnsMu.RUnlock()
	if ok && now.Before(ent.expiresAt) && len(ent.ips) > 0 {
		return ent.ips
	}

	resolveCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(resolveCtx, host)
	if err != nil || len(addrs) == 0 {
		return nil
	}
	// Prefer IPv4 first to avoid multi-second hangs on broken mobile IPv6 routes.
	var v4, v6 []net.IP
	for _, a := range addrs {
		if a.IP.To4() != nil {
			v4 = append(v4, a.IP)
		} else {
			v6 = append(v6, a.IP)
		}
	}
	ordered := append(v4, v6...)
	dnsMu.Lock()
	if len(dnsCache) > 256 {
		dnsCache = map[string]dnsCacheEntry{}
	}
	dnsCache[host] = dnsCacheEntry{ips: ordered, expiresAt: now.Add(dnsTTL)}
	dnsMu.Unlock()
	return ordered
}
