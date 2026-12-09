package firefoxfetch

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/D4rk4/yago/yagoegress"
)

type deadlineTestListener struct {
	connections chan net.Conn
	closed      chan struct{}
	once        sync.Once
}

func (l *deadlineTestListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.connections:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *deadlineTestListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *deadlineTestListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080}
}

func TestBrowserProxyBoundsDial(t *testing.T) {
	savedDial := guardedBrowserDial
	savedListen := listenBrowserProxy
	t.Cleanup(func() {
		guardedBrowserDial = savedDial
		listenBrowserProxy = savedListen
	})
	guardedBrowserDial = func(yagoegress.Guard) yagoegress.DialContext {
		return func(ctx context.Context, _, _ string) (net.Conn, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(10 * time.Second):
				return nil, errors.New("dial exceeded budget")
			}
		}
	}
	synctest.Test(t, func(t *testing.T) {
		const budget = 4 * time.Second
		listener := &deadlineTestListener{
			connections: make(chan net.Conn),
			closed:      make(chan struct{}),
		}
		listenBrowserProxy = func() (net.Listener, error) { return listener, nil }
		fetcher, closeFetcher, err := NewBrowserPageFetcherWithPoolObservation(BrowserLaunch{
			ConnectTimeout:     budget,
			executableResolver: acceptTestFirefoxExecutable,
		}, yagoegress.NewGuard(false), nil)
		if err != nil {
			t.Fatalf("new browser fetcher: %v", err)
		}
		if fetcher == nil {
			t.Fatal("browser fetcher is nil")
		}
		defer closeFetcher()

		server, client := net.Pipe()
		defer func() { _ = client.Close() }()
		listener.connections <- server
		started := time.Now()
		_, err = client.Write(
			[]byte("CONNECT 203.0.113.1:443 HTTP/1.1\r\nHost: 203.0.113.1:443\r\n\r\n"),
		)
		if err != nil {
			t.Fatalf("write proxy request: %v", err)
		}
		response, err := http.ReadResponse(
			bufio.NewReader(client),
			&http.Request{Method: http.MethodConnect},
		)
		if err != nil {
			t.Fatalf("read proxy response: %v", err)
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode != http.StatusBadGateway || time.Since(started) != budget {
			t.Fatalf("status = %d, elapsed = %v", response.StatusCode, time.Since(started))
		}
	})
}
