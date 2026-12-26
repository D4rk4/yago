package yagonode

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/linkdiscovery"
)

const (
	linkDiscoveryProfileName    = "link-discovery"
	linkDiscoverySweepInterval  = time.Minute
	linkDiscoveryPendingOrders  = 64
	msgLinkDiscoverySweepFailed = "link discovery sweep failed"
	msgLinkDiscoverySwept       = "link discovery sweep requested pages"
)

var errDiscoveredPageNotPublished = errors.New("discovered page was not published")

type automaticDiscoveryBacklog interface {
	PendingAutomaticDiscoveries(context.Context) (int, error)
}

type linkDiscovery struct {
	enabled func() bool
	backlog automaticDiscoveryBacklog
	sweep   *linkdiscovery.Sweep
	seeder  *webCrawlSeeder
}

func linkDiscoveryProfile(options seedCrawlOptions) seedProfile {
	return seedProfile{name: linkDiscoveryProfileName, maxPages: 1, options: options}
}

func (r *crawlRuntime) automaticDiscoveryBacklog() automaticDiscoveryBacklog {
	return r.broker.Orders
}

func openLinkDiscovery(
	in assembleSurfacesInput,
	runtime crawlProcess,
) (*linkDiscovery, error) {
	crawl, crawling := runtime.(interface {
		automaticDiscoveryBacklog() automaticDiscoveryBacklog
	})
	targets, readable := in.storage.documentReceiver.(documentstore.LinkTargetReader)
	if !crawling || !readable {
		return nil, nil
	}
	sweep, err := linkdiscovery.Open(in.vault, targets, in.storage.documentDirectory)
	if err != nil {
		return nil, fmt.Errorf("open link discovery: %w", err)
	}

	return &linkDiscovery{
		enabled: in.toggles.LinkDiscoveryCrawlEnabled,
		backlog: crawl.automaticDiscoveryBacklog(),
		sweep:   sweep,
		seeder: newCrawlSeeder(
			crawlOrderQueue(runtime),
			in.storage.documentDirectory,
			in.identity.Hash,
			linkDiscoveryProfile(in.config.AutocrawlerCrawl),
			crawlPageBudgetSource(runtime),
		),
	}, nil
}

func startLinkDiscovery(
	ctx context.Context,
	background *sync.WaitGroup,
	discovery *linkDiscovery,
) {
	background.Go(func() { discovery.Run(ctx) })
}

func (d *linkDiscovery) Run(ctx context.Context) {
	if d == nil {
		return
	}
	d.sweepOnce(ctx)
	ticker := time.NewTicker(linkDiscoverySweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.sweepOnce(ctx)
		}
	}
}

func (d *linkDiscovery) sweepOnce(ctx context.Context) {
	if !d.enabled() {
		return
	}
	pending, err := d.backlog.PendingAutomaticDiscoveries(ctx)
	if err != nil {
		slog.WarnContext(ctx, msgLinkDiscoverySweepFailed, slog.Any("error", err))

		return
	}
	requested, err := d.sweep.RequestPages(ctx, linkDiscoveryPendingOrders-pending, d.request)
	if err != nil {
		slog.WarnContext(ctx, msgLinkDiscoverySweepFailed,
			slog.Int("requested", requested), slog.Any("error", err))

		return
	}
	slog.DebugContext(ctx, msgLinkDiscoverySwept, slog.Int("requested", requested))
}

func (d *linkDiscovery) request(ctx context.Context, page string) (bool, error) {
	target, admitted := d.seeder.AdmitCrawlSeedURL(page)
	if !admitted || target != page && d.seeder.stored(ctx, target) {
		return false, nil
	}
	switch d.seeder.publishWebDiscoveryOrder(ctx, target, d.seeder.now()) {
	case webSeedPublicationPublished:
		return true, nil
	case webSeedPublicationCoalesced:
		return false, nil
	}

	return false, errDiscoveredPageNotPublished
}
