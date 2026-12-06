package media

import (
	"context"
	"net"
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
	mediaDNSMu.RLock()
	ent, ok := mediaDNSCache[host]
	mediaDNSMu.RUnlock()
	if ok && now.Before(ent.expiresAt) && len(ent.ips) > 0 {
		return ent.ips
	}
	resolveCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(resolveCtx, host)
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
	ordered := append(v4, v6...)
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
	mediaDNSCache[host] = cachedDNS{ips: ordered, expiresAt: now.Add(mediaDNSTTL)}
	mediaDNSMu.Unlock()
	return ordered
}
