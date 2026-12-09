package yagoegress_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/D4rk4/yago/yagoegress"
)

type httpDialFailure struct {
	name        string
	failure     error
	wantTimeout bool
}

func TestPreferIPv4WithinHTTPErrorClassification(t *testing.T) {
	for _, tc := range []httpDialFailure{
		{name: "deadline", failure: context.DeadlineExceeded, wantTimeout: true},
		{name: "cancellation", failure: context.Canceled},
		{name: "refusal", failure: syscall.ECONNREFUSED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { checkHTTPDialFailure(t, tc) })
		})
	}
}

func checkHTTPDialFailure(t *testing.T, tc httpDialFailure) {
	t.Helper()
	guard := yagoegress.NewGuard(false)
	var cancelDial context.CancelFunc
	dial := yagoegress.PreferIPv4Within(5*time.Second,
		func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		},
		func(ctx context.Context, network, address string) (net.Conn, error) {
			if err := guard.DialControl(network, address, nil); err != nil {
				return nil, fmt.Errorf("guard dial: %w", err)
			}
			if errors.Is(tc.failure, context.Canceled) {
				cancelDial()
				return nil, syscall.ECONNREFUSED
			}
			if tc.wantTimeout {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return nil, tc.failure
		},
	)
	client := &http.Client{Transport: &http.Transport{DialContext: func(
		ctx context.Context, network, address string,
	) (net.Conn, error) {
		ctx, cancel := context.WithCancel(ctx)
		cancelDial = cancel
		defer cancel()
		return dial(ctx, network, address)
	}}, Timeout: 15 * time.Second}
	request, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodGet,
		"http://peer.example/",
		nil,
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	started := time.Now()
	response, err := client.Do(request)
	if response != nil {
		defer func() { _ = response.Body.Close() }()
	}
	var urlError *url.Error
	if !errors.As(err, &urlError) || !errors.Is(err, tc.failure) ||
		urlError.Timeout() != tc.wantTimeout {
		t.Fatalf(
			"error = %v, timeout = %t, want %v",
			err,
			urlError != nil && urlError.Timeout(),
			tc.failure,
		)
	}
	if tc.wantTimeout && time.Since(started) != 5*time.Second {
		t.Fatalf("elapsed = %v, want connect timeout", time.Since(started))
	}
	if errors.Is(tc.failure, syscall.ECONNREFUSED) &&
		(errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)) {
		t.Fatalf("refusal was reported as a context error: %v", err)
	}
}
