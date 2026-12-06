package main

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/D4rk4/yago/yago-crawler/internal/crawlermetrics"
	"github.com/D4rk4/yago/yago-crawler/internal/firefoxfetch"
	"github.com/D4rk4/yago/yago-crawler/internal/pagefetch"
	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagocrawlcontract/crawlrpc"
	"github.com/D4rk4/yago/yagoegress"
)

func TestBrowserConnectTimeoutFollowsRuntimePolicyRestart(t *testing.T) {
	restoreMainSeams(t)
	restoreAssemblySeams(t)
	synchronizeCrawlerRuntimePolicy = readCrawlerRuntimePolicy
	config := minimalServiceConfig(t)
	config.ShutdownGrace = DefaultShutdownGrace
	policy := config.runtimePolicy()
	updated := policy
	updated.ConnectTimeout = 7 * time.Second
	message, err := yagocrawlcontract.CrawlerRuntimePolicyToProto(policy)
	if err != nil {
		t.Fatalf("encode policy: %v", err)
	}
	newCrawlerExchange = func(string) (crawlrpc.CrawlExchangeClient, io.Closer, error) {
		return &fakeExchange{runtimePolicy: message}, io.NopCloser(nil), nil
	}
	var budgets []time.Duration
	newCrawlerBrowserFetcher = func(
		launch firefoxfetch.BrowserLaunch, _ yagoegress.Guard, _ firefoxfetch.BrowserPoolObserver,
	) (*firefoxfetch.BrowserPageFetcher, func(), error) {
		budgets = append(budgets, launch.ConnectTimeout)
		return &firefoxfetch.BrowserPageFetcher{}, func() {}, nil
	}
	restarts := 0
	change := newCrawlerRuntimePolicyChange(policy, nil, nil, func() { restarts++ })
	change.Apply(policy)
	if restarts != 0 {
		t.Fatalf("unchanged policy requested %d restarts", restarts)
	}
	_, restart := newRestartController(context.Background())
	change = newCrawlerRuntimePolicyChange(policy, nil, nil, func() {
		restarts++
		restart.Trigger()
	})
	runCrawlerService = func(context.Context, ServiceConfig, pagefetch.PageSource, *crawlermetrics.Metrics) error {
		change.Apply(updated)
		return restart.Wrap(nil)
	}
	if err := run(t.Context(), config); !errors.Is(err, errRestartRequested) {
		t.Fatalf("first run error = %v", err)
	}
	if restarts != 1 || !change.Current().Equal(policy) {
		t.Fatalf("restart requests = %d, current policy = %+v", restarts, change.Current())
	}
	message, err = yagocrawlcontract.CrawlerRuntimePolicyToProto(updated)
	if err != nil {
		t.Fatalf("encode updated policy: %v", err)
	}
	runCrawlerService = func(context.Context, ServiceConfig, pagefetch.PageSource, *crawlermetrics.Metrics) error {
		return nil
	}
	if err := run(t.Context(), config); err != nil {
		t.Fatalf("restarted run error = %v", err)
	}
	if len(budgets) != 2 || budgets[0] != policy.ConnectTimeout ||
		budgets[1] != updated.ConnectTimeout {
		t.Fatalf(
			"browser connection budgets = %v, want restarted budget %v",
			budgets,
			updated.ConnectTimeout,
		)
	}
}
