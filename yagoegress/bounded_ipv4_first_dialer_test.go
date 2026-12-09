package yagoegress_test

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"

	"github.com/D4rk4/yago/yagoegress"
)

func TestPreferIPv4WithinBoundsDial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const budget = 5 * time.Second
		started := time.Now()
		dial := yagoegress.PreferIPv4Within(budget, staticResolver("203.0.113.1"),
			func(ctx context.Context, _, _ string) (net.Conn, error) {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(2 * budget):
					return nil, errors.New("dial exceeded budget")
				}
			},
		)
		_, err := dial(t.Context(), "tcp", "peer.example:8090")
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) != budget {
			t.Fatalf(
				"dial error = %v after %v, want deadline after %v",
				err,
				time.Since(started),
				budget,
			)
		}
	})
}

func TestPreferIPv4WithinBoundsResolution(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const budget = 5 * time.Second
		started := time.Now()
		dialed := false
		resolve := func(ctx context.Context, _ string) ([]netip.Addr, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(2 * budget):
				return nil, errors.New("resolution exceeded budget")
			}
		}
		dial := yagoegress.PreferIPv4Within(budget, resolve,
			func(context.Context, string, string) (net.Conn, error) {
				dialed = true
				return nil, nil
			},
		)
		_, err := dial(t.Context(), "tcp", "peer.example:8090")
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) != budget || dialed {
			t.Fatalf(
				"resolution error = %v after %v, dialed = %t",
				err,
				time.Since(started),
				dialed,
			)
		}
		assertDialTimeout(t, err, true)
	})
}

func TestPreferIPv4WithinReservesTimeForNextAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const budget = 10 * time.Second
		started := time.Now()
		var attempts []string
		dial := yagoegress.PreferIPv4Within(budget,
			staticResolver("2001:db8::1", "203.0.113.1"),
			func(ctx context.Context, _, address string) (net.Conn, error) {
				attempts = append(attempts, address)
				if len(attempts) == 1 {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return nil, ctx.Err()
			},
		)
		_, err := dial(t.Context(), "tcp", "peer.example:8090")
		if err != nil || len(attempts) != 2 || attempts[0] != "203.0.113.1:8090" ||
			attempts[1] != "[2001:db8::1]:8090" || time.Since(started) != budget/2 {
			t.Fatalf("error = %v, attempts = %v, elapsed = %v", err, attempts, time.Since(started))
		}
	})
}

type allocationCase struct {
	name       string
	budget     time.Duration
	addresses  []string
	lookupTime time.Duration
	want       []time.Duration
}

func TestPreferIPv4WithinAllocatesRemainingBudget(t *testing.T) {
	for _, tc := range []allocationCase{
		{name: "equal shares", budget: 10 * time.Second, addresses: []string{"203.0.113.1", "203.0.113.2"}, want: []time.Duration{5 * time.Second, 10 * time.Second}},
		{name: "minimum share", budget: 5 * time.Second, addresses: []string{"203.0.113.1", "203.0.113.2", "203.0.113.3"}, want: []time.Duration{2 * time.Second, 2500 * time.Millisecond, 5 * time.Second}},
		{name: "short remainder", budget: time.Second, addresses: []string{"203.0.113.1", "203.0.113.2"}, want: []time.Duration{time.Second, time.Second}},
		{name: "one address after DNS", budget: 5 * time.Second, addresses: []string{"203.0.113.1"}, lookupTime: time.Second, want: []time.Duration{4 * time.Second}},
		{name: "multiple addresses after DNS", budget: 10 * time.Second, addresses: []string{"203.0.113.1", "203.0.113.2"}, lookupTime: 2 * time.Second, want: []time.Duration{4 * time.Second, 8 * time.Second}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { checkAllocations(t, tc) })
		})
	}
}

func checkAllocations(t *testing.T, tc allocationCase) {
	t.Helper()
	resolve := staticResolver(tc.addresses...)
	var allocations []time.Duration
	dial := yagoegress.PreferIPv4Within(tc.budget,
		func(ctx context.Context, host string) ([]netip.Addr, error) {
			time.Sleep(tc.lookupTime)
			return resolve(ctx, host)
		},
		func(ctx context.Context, _, _ string) (net.Conn, error) {
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Fatal("dial context has no deadline")
			}
			allocations = append(allocations, time.Until(deadline))
			return nil, errors.New("refused")
		},
	)
	_, err := dial(t.Context(), "tcp", "peer.example:8090")
	if err == nil || len(allocations) != len(tc.want) {
		t.Fatalf("error = %v, allocations = %v, want %v", err, allocations, tc.want)
	}
	for i, want := range tc.want {
		if allocations[i] != want {
			t.Fatalf("allocations = %v, want %v", allocations, tc.want)
		}
	}
}

type fallbackCase struct {
	name       string
	address    string
	resolveErr error
	wantLookup bool
}

func TestPreferIPv4WithinPreservesFallbackAndLiteral(t *testing.T) {
	for _, tc := range []fallbackCase{
		{name: "literal", address: "203.0.113.1:8090"},
		{name: "resolver error", address: "peer.example:8090", resolveErr: errors.New("lookup failed"), wantLookup: true},
		{name: "empty answer", address: "peer.example:8090", wantLookup: true},
		{name: "invalid address", address: "no-port"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { checkFallback(t, tc) })
		})
	}
}

func checkFallback(t *testing.T, tc fallbackCase) {
	t.Helper()
	const budget = 5 * time.Second
	lookup := false
	dialed := ""
	dial := yagoegress.PreferIPv4Within(budget,
		func(context.Context, string) ([]netip.Addr, error) {
			lookup = true
			return nil, tc.resolveErr
		},
		func(ctx context.Context, _, address string) (net.Conn, error) {
			dialed = address
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) != budget {
				t.Fatalf("deadline = %v, exists = %t", deadline, ok)
			}
			return nil, nil
		},
	)
	_, err := dial(t.Context(), "tcp", tc.address)
	if err != nil || dialed != tc.address || lookup != tc.wantLookup {
		t.Fatalf("error = %v, address = %q, lookup = %t", err, dialed, lookup)
	}
}

func TestPreferIPv4WithinStopsAttemptsAtTotalDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const budget = 5 * time.Second
		started := time.Now()
		attempts := 0
		dial := yagoegress.PreferIPv4Within(budget,
			staticResolver("203.0.113.1", "203.0.113.2", "203.0.113.3"),
			func(ctx context.Context, _, _ string) (net.Conn, error) {
				attempts++
				<-ctx.Done()
				return nil, ctx.Err()
			},
		)
		_, err := dial(t.Context(), "tcp", "peer.example:8090")
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) != budget ||
			attempts != 3 {
			t.Fatalf("error = %v, elapsed = %v, attempts = %d", err, time.Since(started), attempts)
		}
	})
}

func TestPreferIPv4WithinHonorsCallerDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const callerBudget = 3 * time.Second
		ctx, cancel := context.WithTimeout(t.Context(), callerBudget)
		defer cancel()
		started := time.Now()
		dial := yagoegress.PreferIPv4Within(10*time.Second, nil,
			func(ctx context.Context, _, _ string) (net.Conn, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			},
		)
		_, err := dial(ctx, "tcp", "203.0.113.1:8090")
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) != callerBudget {
			t.Fatalf("error = %v, elapsed = %v", err, time.Since(started))
		}
	})
}
