package yagoegress_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/D4rk4/yago/yagoegress"
)

type directDialPath struct {
	name       string
	address    string
	resolution bool
}

type directDialFailure struct {
	name        string
	want        error
	wantTimeout bool
}

func TestPreferIPv4WithinDirectContextErrors(t *testing.T) {
	for _, path := range []directDialPath{
		{name: "literal", address: "203.0.113.1:80"},
		{name: "resolver fallback", address: "peer.example:80", resolution: true},
	} {
		t.Run(path.name, func(t *testing.T) {
			for _, failure := range []directDialFailure{
				{name: "deadline", want: context.DeadlineExceeded, wantTimeout: true},
				{name: "cancellation", want: context.Canceled},
				{name: "refusal", want: syscall.ECONNREFUSED},
			} {
				t.Run(failure.name, func(t *testing.T) {
					synctest.Test(
						t,
						func(t *testing.T) { checkDirectDialFailure(t, path, failure) },
					)
				})
			}
		})
	}
}

func checkDirectDialFailure(t *testing.T, path directDialPath, failure directDialFailure) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	resolved, attempts := false, 0
	dial := yagoegress.PreferIPv4Within(time.Second,
		func(context.Context, string) ([]netip.Addr, error) {
			resolved = true
			return nil, errors.New("resolution failed")
		},
		func(ctx context.Context, _, _ string) (net.Conn, error) {
			attempts++
			if failure.wantTimeout {
				<-ctx.Done()
				return nil, fmt.Errorf("adapter: %w", ctx.Err())
			}
			if errors.Is(failure.want, context.Canceled) {
				cancel()
			}
			return nil, syscall.ECONNREFUSED
		},
	)
	_, err := dial(ctx, "tcp", path.address)
	if !errors.Is(err, failure.want) || resolved != path.resolution || attempts != 1 {
		t.Fatalf("error = %v, resolved = %t, attempts = %d", err, resolved, attempts)
	}
	if errors.Is(failure.want, syscall.ECONNREFUSED) && errors.Unwrap(err) != nil {
		t.Fatalf("refusal was wrapped: %T %v", err, err)
	}
	assertDialTimeout(t, err, failure.wantTimeout)
}
