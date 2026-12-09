package yagonode

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/D4rk4/yago/yagoegress"
)

func TestNodeEgressClientBoundsDial(t *testing.T) {
	saved := guardedEgressDial
	t.Cleanup(func() { guardedEgressDial = saved })
	guardedEgressDial = func(yagoegress.Guard) yagoegress.DialContext {
		return func(ctx context.Context, _, _ string) (net.Conn, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(2 * outboundConnectTimeout):
				return nil, errors.New("dial exceeded budget")
			}
		}
	}

	synctest.Test(t, func(t *testing.T) {
		client := newGuardedEgressClient(yagoegress.NewGuard(false))
		transport := client.Transport.(userAgentTransport).next.(*http.Transport)
		started := time.Now()
		_, err := transport.DialContext(t.Context(), "tcp", "203.0.113.1:80")
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) != 30*time.Second {
			t.Fatalf("error = %v, elapsed = %v", err, time.Since(started))
		}
	})
}
