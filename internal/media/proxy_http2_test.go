package media

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLocalProxyNegotiatesHTTP2(t *testing.T) {
	t.Parallel()
	var conns, h2 atomic.Int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor == 2 {
			h2.Add(1)
		}
		_, _ = io.WriteString(w, "ok")
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			conns.Add(1)
		}
	}
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	tr := localProxy.client.Transport.(*http.Transport).Clone()
	if tr.HTTP2 == nil || tr.HTTP2.SendPingTimeout != 10*time.Second || tr.HTTP2.PingTimeout != 5*time.Second {
		t.Fatalf("HTTP2 ping config = %+v, want SendPingTimeout=10s PingTimeout=5s", tr.HTTP2)
	}
	tr.TLSClientConfig = &tls.Config{RootCAs: srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr}

	// Warm one connection, then burst 8 concurrent requests.
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := client.Get(srv.URL)
			if err != nil {
				t.Errorf("GET: %v", err)
				return
			}
			_, _ = io.Copy(io.Discard, r.Body)
			r.Body.Close()
		}()
	}
	wg.Wait()

	if got := h2.Load(); got != 9 {
		t.Fatalf("HTTP/2 requests = %d, want 9 (localProxy.client should negotiate HTTP/2)", got)
	}
	if got := conns.Load(); got > 2 {
		t.Fatalf("TCP connections = %d, want <= 2 with HTTP/2 multiplexing", got)
	}
}

func BenchmarkLocalProxyHTTP2Burst(b *testing.B) {
	var requests, conns, h2 atomic.Int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.ProtoMajor == 2 {
			h2.Add(1)
		}
		time.Sleep(2 * time.Millisecond)
		_, _ = io.WriteString(w, "video")
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			conns.Add(1)
		}
	}
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	const burst = 16
	var ttfb atomic.Int64
	b.ReportAllocs()
	for range b.N {
		b.StopTimer()
		tr := localProxy.client.Transport.(*http.Transport).Clone()
		tr.TLSClientConfig = &tls.Config{RootCAs: srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}
		client := &http.Client{Transport: tr}
		get := func(timed bool) {
			start := time.Now()
			res, err := client.Get(srv.URL)
			if timed {
				ttfb.Add(time.Since(start).Nanoseconds())
			}
			if err != nil {
				b.Error(err)
				return
			}
			_, _ = io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
		get(false)
		b.StartTimer()
		var wg sync.WaitGroup
		for range burst {
			wg.Add(1)
			go func() {
				defer wg.Done()
				get(true)
			}()
		}
		wg.Wait()
		b.StopTimer()
		tr.CloseIdleConnections()
	}
	n := float64(b.N)
	b.ReportMetric(float64(h2.Load())/n, "h2-incl-warm/op")
	b.ReportMetric(float64(conns.Load())/n, "TCP-incl-warm/op")
	b.ReportMetric(float64(ttfb.Load())/(1000*n*burst), "us/TTFB")
}
