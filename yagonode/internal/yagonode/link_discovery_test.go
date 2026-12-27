package yagonode

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/linkdiscovery"
	"github.com/D4rk4/yago/yagonode/internal/nodeidentity"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type knownLinkTargets []string

func (k knownLinkTargets) LinkTargetsAfter(
	_ context.Context,
	after string,
	limit int,
) ([]documentstore.LinkTarget, error) {
	targets := make([]documentstore.LinkTarget, 0, limit)
	for _, target := range k {
		if target > after && len(targets) < limit {
			targets = append(targets, documentstore.LinkTarget{
				URL:   target,
				Links: []documentstore.AnchorText{{URL: "https://elsewhere.example/"}},
			})
		}
	}

	return targets, nil
}

func targetsOnSeparateHosts(count int) knownLinkTargets {
	targets := make(knownLinkTargets, count)
	for number := range targets {
		targets[number] = fmt.Sprintf("https://host-%03d.example/page", number)
	}

	return targets
}

type discoveryBacklog struct {
	pending int
	err     error
}

func (b *discoveryBacklog) PendingAutomaticDiscoveries(context.Context) (int, error) {
	return b.pending, b.err
}

type linkDiscoveryFixture struct {
	discovery *linkDiscovery
	backlog   *discoveryBacklog
	queue     *fakeCrawlQueue
	enabled   atomic.Bool
}

func openLinkDiscoveryFixture(
	t *testing.T,
	targets knownLinkTargets,
	crawled ...string,
) *linkDiscoveryFixture {
	t.Helper()
	documents := fakeSeedDocuments{stored: map[string]bool{}}
	for _, page := range crawled {
		documents.stored[page] = true
	}
	sweep, err := linkdiscovery.Open(openTestVault(t), targets, documents)
	if err != nil {
		t.Fatalf("open sweep: %v", err)
	}
	fixture := &linkDiscoveryFixture{
		backlog: &discoveryBacklog{}, queue: &fakeCrawlQueue{},
	}
	fixture.enabled.Store(true)
	fixture.discovery = &linkDiscovery{
		enabled: fixture.enabled.Load,
		backlog: fixture.backlog,
		sweep:   sweep,
		seeder: newCrawlSeeder(
			fixture.queue, documents, "initiator", linkDiscoveryProfile(defaultSeedCrawlOptions()),
		),
	}

	return fixture
}

func (f *linkDiscoveryFixture) requested() []string {
	pages, _ := f.queue.snapshot()

	return pages
}

func TestLinkDiscoveryOrdersOnePageWithoutItsLinks(t *testing.T) {
	fixture := openLinkDiscoveryFixture(t, knownLinkTargets{"https://new.example/page"})
	fixture.discovery.sweepOnce(t.Context())
	pages, orders := fixture.queue.snapshot()
	if !slices.Equal(pages, []string{"https://new.example/"}) {
		t.Fatalf("requested = %v", pages)
	}
	order := orders[0]
	if order.Priority != yagocrawlcontract.CrawlOrderPriorityAutomaticDiscovery ||
		order.Recrawl || len(order.Requests) != 1 || order.Requests[0].URL != pages[0] {
		t.Fatalf("order = %+v", order)
	}
	profile := order.Profile
	if profile.Name != "link-discovery" || profile.MaxDepth != 0 ||
		profile.MaxPagesPerHost != 1 || *profile.MaxPagesPerRun != 1 ||
		profile.IgnoreRobots || profile.RecrawlIfOlder != yagocrawlcontract.DefaultRecrawlInterval {
		t.Fatalf("profile = %+v", profile)
	}
}

func TestLinkDiscoveryKeepsThePendingLimit(t *testing.T) {
	for _, test := range []struct {
		name    string
		pending int
		err     error
		want    int
	}{
		{name: "empty", want: 64},
		{name: "partial", pending: 61, want: 3},
		{name: "full", pending: 64},
		{name: "overfull", pending: 70},
		{name: "unreadable", err: errors.New("unavailable")},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := openLinkDiscoveryFixture(t, targetsOnSeparateHosts(80))
			fixture.backlog.pending, fixture.backlog.err = test.pending, test.err
			fixture.discovery.sweepOnce(t.Context())
			if pages := fixture.requested(); len(pages) != test.want {
				t.Fatalf("requested = %d, want %d", len(pages), test.want)
			}
		})
	}
}

func TestLinkDiscoverySkipsAddressesThatCannotBeCrawled(t *testing.T) {
	fixture := openLinkDiscoveryFixture(t, knownLinkTargets{
		"ftp://files.example/page",
		"https://HOST.example/page",
		"https://new.example/page",
		"mailto:someone",
	}, "https://host.example/")
	fixture.discovery.sweepOnce(t.Context())
	if pages := fixture.requested(); !slices.Equal(pages, []string{"https://new.example/"}) {
		t.Fatalf("requested = %v", pages)
	}
}

type decidingCrawlQueue struct {
	fakeCrawlQueue
	coalesced bool
	err       error
}

func (q *decidingCrawlQueue) PublishOnce(
	ctx context.Context,
	page string,
	order yagocrawlcontract.CrawlOrder,
) (bool, error) {
	_, _ = q.fakeCrawlQueue.PublishOnce(ctx, page, order)

	return q.coalesced, q.err
}

func TestLinkDiscoveryDoesNotCountAPageThatWaitsAlready(t *testing.T) {
	fixture := openLinkDiscoveryFixture(t, targetsOnSeparateHosts(80))
	queue := &decidingCrawlQueue{coalesced: true}
	fixture.discovery.seeder.queue = queue
	fixture.discovery.sweepOnce(t.Context())
	if pages, _ := queue.snapshot(); len(pages) != 80 {
		t.Fatalf("requested = %d", len(pages))
	}
}

func TestLinkDiscoveryStopsAtAFailedOrderAndAsksAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixture := openLinkDiscoveryFixture(t, targetsOnSeparateHosts(3))
		failing := &decidingCrawlQueue{err: errors.New("unavailable")}
		fixture.discovery.seeder.queue = failing
		fixture.discovery.sweepOnce(t.Context())
		pages, _ := failing.snapshot()
		if len(slices.Compact(pages)) != 1 {
			t.Fatalf("requested = %v", pages)
		}
		fixture.discovery.seeder.queue = fixture.queue
		fixture.discovery.sweepOnce(t.Context())
		if again := fixture.requested(); len(again) != 3 || again[0] != pages[0] {
			t.Fatalf("requested = %v", again)
		}
	})
}

func TestLinkDiscoveryFollowsTheLiveSwitchEachMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixture := openLinkDiscoveryFixture(t, targetsOnSeparateHosts(1))
		fixture.enabled.Store(false)
		ctx, cancel := context.WithCancel(t.Context())
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			fixture.discovery.Run(ctx)
		}()
		requireRequested := func(want int) {
			t.Helper()
			synctest.Wait()
			if pages := fixture.requested(); len(pages) != want {
				t.Fatalf("requested = %v, want %d", pages, want)
			}
		}
		requireRequested(0)
		for _, minute := range []struct {
			enabled bool
			want    int
		}{{false, 0}, {true, 1}, {true, 2}, {false, 2}} {
			fixture.enabled.Store(minute.enabled)
			time.Sleep(linkDiscoverySweepInterval)
			requireRequested(minute.want)
		}
		cancel()
		<-stopped
	})
}

func TestLinkDiscoveryStartsWithoutWaitingForTheFirstMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixture := openLinkDiscoveryFixture(t, targetsOnSeparateHosts(1))
		ctx, cancel := context.WithCancel(t.Context())
		go fixture.discovery.Run(ctx)
		synctest.Wait()
		cancel()
		if pages := fixture.requested(); len(pages) != 1 {
			t.Fatalf("requested = %v", pages)
		}
	})
}

func TestLinkDiscoveryNeedsACrawler(t *testing.T) {
	var absent *linkDiscovery
	absent.Run(t.Context())
	discovery, err := openLinkDiscovery(assembleSurfacesInput{}, nil)
	if err != nil || discovery != nil {
		t.Fatalf("discovery = %v, %v", discovery, err)
	}
}

func TestAssembledNodeHasLinkDiscoveryTurnedOff(t *testing.T) {
	config := testConfig(t)
	config.Crawl = crawlConfig{
		ListenAddr: "127.0.0.1:0", StatePath: filepath.Join(t.TempDir(), "crawl-state.db"),
	}
	config.AutocrawlerCrawl = defaultSeedCrawlOptions()
	assembled := assembleTestNode(t, config, openTestVault(t))
	t.Cleanup(assembled.crawl.Close)
	if assembled.linkDiscovery == nil || assembled.linkDiscovery.enabled() {
		t.Fatal("link discovery is absent, or it is on by default")
	}
}

type discoveringCrawl struct {
	recordingCrawl
}

func (*discoveringCrawl) automaticDiscoveryBacklog() automaticDiscoveryBacklog {
	return &discoveryBacklog{}
}

type linkedDocumentReceiver struct {
	documentstore.DocumentLineageReceiver
	knownLinkTargets
}

func TestNodeDoesNotStartWithoutTheLinkDiscoveryPositions(t *testing.T) {
	restoreAssemblySeams(t)
	runtime := &discoveringCrawl{}
	buildRuntimeCrawl = func(
		context.Context,
		crawlConfig,
		nodeidentity.Identity,
		nodeStorage,
		*vault.Vault,
	) (crawlProcess, error) {
		return runtime, nil
	}
	engine := newCtrlEngine()
	engine.failProvision["linkdiscoverypositions"] = true

	_, err := assembleNodeSurfaces(assembleSurfacesInput{
		ctx: t.Context(), config: testConfig(t), vault: ctrlVault(t, engine),
		storage: nodeStorage{documentReceiver: linkedDocumentReceiver{}},
	})
	if err == nil || !strings.Contains(err.Error(), "open link discovery") {
		t.Fatalf("err = %v", err)
	}
	if !runtime.closed.Load() {
		t.Fatal("crawl runtime stayed open")
	}
}
