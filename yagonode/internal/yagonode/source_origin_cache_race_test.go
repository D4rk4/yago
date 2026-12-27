package yagonode

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

type pausedCacheDocumentIndex struct {
	searchindex.SearchIndex
	pauseFetched bool
	entered      chan struct{}
	resume       chan struct{}
	once         sync.Once
}

func (p *pausedCacheDocumentIndex) Index(ctx context.Context, doc documentstore.Document) error {
	if (!doc.FetchedAt.IsZero()) == p.pauseFetched {
		p.once.Do(func() {
			close(p.entered)
			<-p.resume
		})
	}
	if err := p.SearchIndex.Index(ctx, doc); err != nil {
		return fmt.Errorf("index paused document: %w", err)
	}
	return nil
}

type observedRemoteCacheReceiver struct {
	documentstore.DocumentReceiver
	documentstore.DocumentLineageReserver
	entered chan struct{}
}

func (r observedRemoteCacheReceiver) ReserveDocumentLineages(
	ctx context.Context,
	urls []string,
) (documentstore.DocumentLineageReservation, error) {
	close(r.entered)
	reservation, err := r.DocumentLineageReserver.ReserveDocumentLineages(ctx, urls)
	if err != nil {
		return nil, fmt.Errorf("reserve observed cache lineage: %w", err)
	}
	return reservation, nil
}

func TestRemoteCacheAndCrawlerSerializeDocumentAndIndex(t *testing.T) {
	for _, firstFetched := range []bool{false, true} {
		t.Run(fmt.Sprint(firstFetched), func(t *testing.T) {
			testRemoteCacheAndCrawlerOrder(t, firstFetched)
		})
	}
}

func testRemoteCacheAndCrawlerOrder(t *testing.T, firstFetched bool) {
	cache, index, directory := newRoundTripCache(t)
	paused := &pausedCacheDocumentIndex{
		SearchIndex:  index,
		pauseFetched: firstFetched,
		entered:      make(chan struct{}),
		resume:       make(chan struct{}),
	}
	var resume sync.Once
	cache.index = paused
	stream := documentLineageTestStream{deliveries: make(chan crawlresults.IngestDelivery, 1)}
	crawlerReceiver := newPausedDocumentLineageReceiver(cache.receiver)
	crawlerReceiver.reserveEntered = make(chan struct{})
	consumer := crawlresults.NewIngestConsumerWithIndex(
		stream,
		crawlerReceiver,
		paused,
		documentLineageTestURLReceiver{},
		documentLineageTestPostingReceiver{},
	)
	ctx, cancel := context.WithCancel(t.Context())
	finished := make(chan struct{})
	go func() { defer close(finished); consumer.Run(ctx) }()
	t.Cleanup(func() { resume.Do(func() { close(paused.resume) }); cancel(); <-finished })
	const url = "https://example.test/lineage"
	acked := make(chan struct{})
	delivery := crawlresults.IngestDelivery{Batch: yagocrawlcontract.IngestBatch{
		SourceURL: url, Document: yagocrawlcontract.DocumentIngest{
			NormalizedURL: url,
			CanonicalURL:  url,
			Title:         "Downloaded page",
			ExtractedText: "complete downloaded words",
			FetchStatus:   "fetched",
			FetchedAt:     time.Unix(1_800_000_000, 0),
		},
	}, Ack: func(context.Context) error { close(acked); return nil }, Nak: func(context.Context) error { t.Error("unexpected redelivery"); return nil }}
	cacheDone := make(chan struct{})
	cacheResult := []searchcore.Result{
		{URL: url, Title: "Peer copy", Snippet: "peer words", Source: searchcore.SourceRemote},
	}
	startCache := func() { go func() { defer close(cacheDone); cache.store(ctx, cacheResult) }() }
	if !firstFetched {
		startCache()
		waitDocumentLineageSignal(t, paused.entered)
		stream.deliveries <- delivery
		waitDocumentLineageSignal(t, crawlerReceiver.reserveEntered)
		assertDocumentLineagePending(t, acked)
	} else {
		stream.deliveries <- delivery
		waitDocumentLineageSignal(t, paused.entered)
		observed := observedRemoteCacheReceiver{
			DocumentReceiver:        cache.receiver,
			DocumentLineageReserver: cache.receiver,
			entered:                 make(chan struct{}),
		}
		cache.receiver = observed
		startCache()
		waitDocumentLineageSignal(t, observed.entered)
		assertDocumentLineagePending(t, cacheDone)
	}
	resume.Do(func() { close(paused.resume) })
	waitDocumentLineageSignal(t, cacheDone)
	waitDocumentLineageSignal(t, acked)
	stored, found, err := directory.Document(ctx, url)
	if err != nil || !found || stored.Title != "Downloaded page" {
		t.Fatalf("stored page = %#v, %t, %v", stored, found, err)
	}
	results, err := index.Search(ctx, searchindex.SearchRequest{Query: "complete", MaxResults: 5})
	if err != nil || results.Total != 1 || results.Results[0].Title != stored.Title {
		t.Fatalf("indexed page = %#v, %v", results, err)
	}
}
