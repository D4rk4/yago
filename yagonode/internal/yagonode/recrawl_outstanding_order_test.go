package yagonode

import (
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/crawlbroker"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/recrawlfrontier"
)

func TestRecrawlSweepWaitsForOutstandingOrderOfSameURL(t *testing.T) {
	const target = "https://recrawl.example/page"
	seeds := map[string]func(*testing.T, *recrawlfrontier.Frontier){
		"ordinary": func(t *testing.T, frontier *recrawlfrontier.Frontier) {
			seedDueURL(t, frontier, target)
		},
		"automatic discovery": func(t *testing.T, frontier *recrawlfrontier.Frontier) {
			seedDueAutomaticDiscoveryURL(t, frontier, target, false)
		},
	}
	for name, seed := range seeds {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			runtime := liveCrawlRuntime(t)
			seed(t, runtime.frontier)
			sweeper := runtime.recrawlSweeper()
			sweep := func(elapsed time.Duration) {
				t.Helper()
				sweeper.now = func() time.Time { return sweepBase.Add(elapsed) }
				sweeper.sweepOnce(ctx)
				depth, err := runtime.crawlQueueDepth(ctx)
				if err != nil || depth.Pending != 1 || depth.Leased != 0 {
					t.Fatalf(
						"after %v depth = %+v, %v, want one pending order",
						elapsed,
						depth,
						err,
					)
				}
			}
			sweep(time.Hour)
			sweep(2 * time.Hour)
			if cleared, err := runtime.broker.Orders.ClearPendingOrders(ctx); err != nil ||
				cleared != 1 {
				t.Fatalf("clear pending = %d, %v", cleared, err)
			}
			sweep(3 * time.Hour)
		})
	}
}

func TestOutstandingRecrawlQueueReportsStoreFailureAsError(t *testing.T) {
	brokerState, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	broker, err := crawlbroker.Open(crawlbroker.Config{ListenAddr: "127.0.0.1:0"}, brokerState, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(broker.Close)
	if err := brokerState.Close(); err != nil {
		t.Fatal(err)
	}
	order := yagocrawlcontract.CrawlOrder{
		Requests: []yagocrawlcontract.CrawlRequest{{URL: "https://recrawl.example/closed"}},
	}

	outstanding, err := outstandingRecrawlOrderQueue{orders: broker.Orders}.PublishOnce(
		t.Context(),
		order.Requests[0].URL,
		order,
	)

	if err == nil || outstanding {
		t.Fatalf("closed store publication = %t, %v, want false and an error", outstanding, err)
	}
}
