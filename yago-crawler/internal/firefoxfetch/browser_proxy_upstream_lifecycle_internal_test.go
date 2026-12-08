package firefoxfetch

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func TestGuardedForwardProxyBoundsIdleUpstreamConnections(t *testing.T) {
	proxy, err := startGuardedForwardProxy(dialTo("127.0.0.1:1"))
	if err != nil {
		t.Fatalf("start proxy: %v", err)
	}
	defer proxy.Close()

	upstream := proxy.upstream
	if upstream.MaxIdleConns != browserProxyMaxIdleConnections ||
		upstream.MaxIdleConnsPerHost != browserProxyMaxIdleConnectionsPerHost ||
		upstream.IdleConnTimeout != browserProxyIdleConnectionTimeout {
		t.Fatalf(
			"upstream idle limits = %d total, %d per host, %v timeout",
			upstream.MaxIdleConns,
			upstream.MaxIdleConnsPerHost,
			upstream.IdleConnTimeout,
		)
	}
	if upstream.Proxy != nil {
		t.Fatal("upstream transport routes through an environment proxy")
	}
	handler, ok := proxy.server.Handler.(*forwardProxyHandler)
	if !ok || handler.transport != upstream {
		t.Fatal("forward handler does not use the bounded upstream transport")
	}
}

func TestGuardedForwardProxyCloseClosesIdleUpstreamConnections(t *testing.T) {
	closed := make(chan struct{}, 1)
	backend := httptest.NewUnstartedServer(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "backend body")
		}),
	)
	backend.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			select {
			case closed <- struct{}{}:
			default:
			}
		}
	}
	backend.Start()
	defer backend.Close()

	var guardedDials atomic.Int32
	backendDial := dialTo(backend.Listener.Addr().String())
	proxy, err := startGuardedForwardProxy(func(
		ctx context.Context,
		network string,
		address string,
	) (net.Conn, error) {
		guardedDials.Add(1)
		return backendDial(ctx, network, address)
	})
	if err != nil {
		t.Fatalf("start proxy: %v", err)
	}
	proxyURL, err := url.Parse(proxy.url)
	if err != nil {
		t.Fatalf("parse proxy url: %v", err)
	}
	clientTransport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	defer clientTransport.CloseIdleConnections()
	request, err := http.NewRequestWithContext(
		context.Background(),
		http.MethodGet,
		"http://example.com/page",
		nil,
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	response, err := (&http.Client{Transport: clientTransport}).Do(request)
	if err != nil {
		t.Fatalf("get through proxy: %v", err)
	}
	body, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if string(body) != "backend body" || guardedDials.Load() != 1 {
		t.Fatalf("proxied body = %q after %d guarded dials", body, guardedDials.Load())
	}

	proxy.Close()
	select {
	case <-closed:
	case <-time.After(browserProxyShutdownTimeout):
		t.Fatal("idle upstream connection stayed open after proxy close")
	}
}
