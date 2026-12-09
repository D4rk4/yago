package main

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

func TestCrawlerEgressClientsBoundDial(t *testing.T) {
	saved := guardedEgressDial
	t.Cleanup(func() { guardedEgressDial = saved })
	guardedEgressDial = func(yagoegress.Guard) yagoegress.DialContext {
		return func(ctx context.Context, _, _ string) (net.Conn, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(20 * time.Second):
				return nil, errors.New("dial exceeded budget")
			}
		}
	}

	for _, tc := range []struct {
		name   string
		budget time.Duration
		build  func(yagoegress.Guard, CrawlConfig) *http.Client
	}{
		{name: "guarded", budget: 4 * time.Second, build: newGuardedEgressClient},
		{name: "insecure", budget: 5 * time.Second, build: newInsecureEgressClient},
		{name: "HTTP1", budget: 6 * time.Second, build: func(guard yagoegress.Guard, config CrawlConfig) *http.Client {
			return newHTTP1EgressClient(guard, config, nil)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := tc.build(
					yagoegress.NewGuard(false),
					CrawlConfig{ConnectTimeout: tc.budget},
				)
				transport := client.Transport.(*http.Transport)
				started := time.Now()
				_, err := transport.DialContext(t.Context(), "tcp", "203.0.113.1:80")
				if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) != tc.budget {
					t.Fatalf(
						"error = %v, elapsed = %v, budget = %v",
						err,
						time.Since(started),
						tc.budget,
					)
				}
			})
		})
	}
}
