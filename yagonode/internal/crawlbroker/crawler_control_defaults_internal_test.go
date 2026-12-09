package crawlbroker

import (
	"strconv"
	"testing"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

func TestCrawlerControlDefaultsNormalizeBootstrapValues(t *testing.T) {
	defaults, err := crawlerControlDefaultsFor(Config{
		ProcessPagesPerSecond: -1,
		MaximumRedirects:      yagocrawlcontract.MaximumPageRedirects + 1,
	})
	if err != nil {
		t.Fatalf("default controls: %v", err)
	}
	if defaults.fetchWorkers != yagocrawlcontract.DefaultFetchWorkerConcurrency ||
		defaults.maximumActiveRuns != yagocrawlcontract.DefaultActiveCrawlRunConcurrency ||
		defaults.processPagesPerSecond != yagocrawlcontract.DefaultProcessPagesPerSecond ||
		defaults.maximumRedirects != yagocrawlcontract.DefaultMaximumPageRedirects ||
		defaults.runtimePolicy.UserAgent == "" {
		t.Fatalf("default controls = %+v", defaults)
	}

	policy := yagocrawlcontract.DefaultCrawlerRuntimePolicy()
	policy.UserAgent = "custom-agent"
	configured, err := crawlerControlDefaultsFor(Config{
		FetchWorkers:                      8,
		ProcessPagesPerSecond:             12,
		MaximumRedirects:                  4,
		MaximumActiveRuns:                 16,
		DisableAutomaticDiscoveryPriority: true,
		RuntimePolicy:                     policy,
	})
	if err != nil {
		t.Fatalf("configured controls: %v", err)
	}
	if configured.fetchWorkers != 8 || configured.processPagesPerSecond != 12 ||
		configured.maximumRedirects != 4 || configured.maximumActiveRuns != 16 ||
		configured.prioritizeAutomaticDiscovery ||
		configured.runtimePolicy.UserAgent != "custom-agent" {
		t.Fatalf("configured controls = %+v", configured)
	}

	policy.MaximumDepth = 0
	if _, err := crawlerControlDefaultsFor(Config{RuntimePolicy: policy}); err == nil {
		t.Fatal("invalid runtime policy was accepted")
	}
}

func TestCrawlerControlDefaultsBoundConcurrency(t *testing.T) {
	type concurrencyCase struct {
		name           string
		workers        int
		runs           int
		wantWorkers    uint32
		wantActiveRuns uint32
	}
	tests := []concurrencyCase{
		{
			name:           "maximum accepted",
			workers:        yagocrawlcontract.MaximumFetchWorkerConcurrency,
			runs:           yagocrawlcontract.MaximumActiveCrawlRunConcurrency,
			wantWorkers:    yagocrawlcontract.MaximumFetchWorkerConcurrency,
			wantActiveRuns: yagocrawlcontract.MaximumActiveCrawlRunConcurrency,
		},
		{
			name:           "above maximum defaults",
			workers:        yagocrawlcontract.MaximumFetchWorkerConcurrency + 1,
			runs:           yagocrawlcontract.MaximumActiveCrawlRunConcurrency + 1,
			wantWorkers:    yagocrawlcontract.DefaultFetchWorkerConcurrency,
			wantActiveRuns: yagocrawlcontract.DefaultActiveCrawlRunConcurrency,
		},
		{
			name:           "minimum accepted",
			workers:        1,
			runs:           1,
			wantWorkers:    1,
			wantActiveRuns: 1,
		},
		{
			name:           "nonpositive defaults",
			workers:        0,
			runs:           -1,
			wantWorkers:    yagocrawlcontract.DefaultFetchWorkerConcurrency,
			wantActiveRuns: yagocrawlcontract.DefaultActiveCrawlRunConcurrency,
		},
		{
			name:           "largest integer defaults",
			workers:        int(^uint(0) >> 1),
			runs:           int(^uint(0) >> 1),
			wantWorkers:    yagocrawlcontract.DefaultFetchWorkerConcurrency,
			wantActiveRuns: yagocrawlcontract.DefaultActiveCrawlRunConcurrency,
		},
	}
	if strconv.IntSize == 64 {
		overflow := uint64(1)<<32 + 1
		tests = append(tests, concurrencyCase{
			name:           "uint32 overflow defaults",
			workers:        int(overflow),
			runs:           int(overflow),
			wantWorkers:    yagocrawlcontract.DefaultFetchWorkerConcurrency,
			wantActiveRuns: yagocrawlcontract.DefaultActiveCrawlRunConcurrency,
		})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defaults, err := crawlerControlDefaultsFor(Config{
				FetchWorkers:      tt.workers,
				MaximumActiveRuns: tt.runs,
			})
			if err != nil {
				t.Fatalf("default controls: %v", err)
			}
			if defaults.fetchWorkers != tt.wantWorkers ||
				defaults.maximumActiveRuns != tt.wantActiveRuns {
				t.Fatalf("workers=%d active runs=%d, want %d and %d",
					defaults.fetchWorkers, defaults.maximumActiveRuns,
					tt.wantWorkers, tt.wantActiveRuns)
			}
		})
	}
}
