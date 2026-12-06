package yagoegress_test

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"testing"
	"testing/synctest"
	"time"

	"github.com/D4rk4/yago/yagoegress"
)

func assertDialTimeout(t *testing.T, err error, want bool) {
	t.Helper()
	urlError := &url.Error{Op: "Get", URL: "http://peer.example/", Err: err}
	if urlError.Timeout() != want {
		t.Fatalf("dial error = %T %v, timeout = %t, want %t", err, err, urlError.Timeout(), want)
	}
}

func TestPreferIPv4WithinKeepsNestedPreferIPv4Unbounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const budget = 10 * time.Second
		started := time.Now()
		attempts := 0
		inner := yagoegress.PreferIPv4(staticResolver("203.0.113.1", "203.0.113.2"),
			func(ctx context.Context, _, _ string) (net.Conn, error) {
				attempts++
				if attempts == 1 {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return nil, nil
			},
		)
		outer := yagoegress.PreferIPv4Within(budget, nil,
			func(ctx context.Context, network, _ string) (net.Conn, error) {
				return inner(ctx, network, "inner.example:80")
			},
		)
		_, err := outer(t.Context(), "tcp", "203.0.113.3:80")
		if err != nil || attempts != 2 || time.Since(started) != budget {
			t.Fatalf("error = %v, attempts = %d, elapsed = %v", err, attempts, time.Since(started))
		}
	})
}

func TestPreferIPv4WithinReportsDeadlineAfterRefusal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const budget = 5 * time.Second
		attempts := 0
		refused := errors.New("connection refused")
		dial := yagoegress.PreferIPv4Within(budget,
			staticResolver("203.0.113.1", "203.0.113.2"),
			func(ctx context.Context, _, _ string) (net.Conn, error) {
				attempts++
				if attempts == 1 {
					return nil, refused
				}
				<-ctx.Done()
				return nil, ctx.Err()
			},
		)
		started := time.Now()
		_, err := dial(t.Context(), "tcp", "peer.example:80")
		if !errors.Is(err, context.DeadlineExceeded) || attempts != 2 ||
			time.Since(started) != budget {
			t.Fatalf("error = %v, attempts = %d, elapsed = %v", err, attempts, time.Since(started))
		}
		assertDialTimeout(t, err, true)
	})
}

func TestPreferIPv4WithinReportsCancellationAfterRefusal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		attempts := 0
		refused := errors.New("connection refused")
		dial := yagoegress.PreferIPv4Within(5*time.Second,
			staticResolver("203.0.113.1", "203.0.113.2"),
			func(context.Context, string, string) (net.Conn, error) {
				attempts++
				cancel()
				return nil, refused
			},
		)
		_, err := dial(ctx, "tcp", "peer.example:80")
		if !errors.Is(err, context.Canceled) || attempts != 1 {
			t.Fatalf("error = %v, attempts = %d", err, attempts)
		}
		assertDialTimeout(t, err, false)
	})
}

func TestPreferIPv4WithinSkipsExpiredResolution(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		defer cancel()
		resolved, dialed := false, false
		dial := yagoegress.PreferIPv4Within(time.Second,
			func(context.Context, string) ([]netip.Addr, error) {
				resolved = true
				return nil, nil
			},
			func(context.Context, string, string) (net.Conn, error) {
				dialed = true
				return nil, nil
			},
		)
		_, err := dial(ctx, "tcp", "peer.example:80")
		if !errors.Is(err, context.DeadlineExceeded) || resolved || dialed {
			t.Fatalf("error = %v, resolved = %t, dialed = %t", err, resolved, dialed)
		}
		assertDialTimeout(t, err, true)
	})
}

func TestPreferIPv4WithinPreservesFirstFailureWhenContextActive(t *testing.T) {
	refused := errors.New("connection refused")
	attempts := 0
	dial := yagoegress.PreferIPv4Within(time.Second,
		staticResolver("203.0.113.1", "203.0.113.2"),
		func(context.Context, string, string) (net.Conn, error) {
			attempts++
			return nil, refused
		},
	)
	_, err := dial(t.Context(), "tcp", "peer.example:80")
	if !errors.Is(err, refused) || attempts != 2 {
		t.Fatalf("error = %v, attempts = %d", err, attempts)
	}
}
