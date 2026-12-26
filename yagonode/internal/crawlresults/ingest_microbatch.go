package crawlresults

import (
	"context"
	"log/slog"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

// ingestMicroBatch caps how many pending deliveries one loop turn groups:
// grouped documents land in the vault through one Receive and in bleve through
// one batch per shard, amortizing the per-write flush that made
// document-at-a-time ingest the crawl bottleneck (PERF-05).
const ingestMicroBatch = 64

// absorbGroup absorbs regular deliveries before metadata-only empty renders.
// Each group uses the same admission, storage, and settlement path.
func (c *IngestConsumer) absorbGroup(ctx context.Context, group []IngestDelivery) {
	if len(group) == 0 {
		return
	}
	regular, empty := c.partitionEmptyRenders(group)
	if len(regular) == 0 {
		c.absorbIntakeGroup(ctx, empty, true)
		return
	}
	if len(empty) == 0 {
		c.absorbIntakeGroup(ctx, regular, false)
		return
	}
	retried := false
	for index := range regular {
		delivery := &regular[index]
		nak := delivery.Nak
		if nak != nil {
			delivery.Nak = func(ctx context.Context) error {
				retried = true
				return nak(ctx)
			}
		}
		leaseLost := delivery.LeaseLost
		if leaseLost != nil {
			delivery.LeaseLost = func(ctx context.Context) error {
				retried = true
				return leaseLost(ctx)
			}
		}
	}
	c.absorbIntakeGroup(ctx, regular, false)
	if retried {
		c.redeliverGroup(ctx, empty, "prior intake group deferred", nil)
		return
	}
	c.absorbIntakeGroup(ctx, empty, true)
}

func (c *IngestConsumer) absorbIntakeGroup(
	ctx context.Context,
	group []IngestDelivery,
	emptyRenders bool,
) {
	if len(group) == 1 {
		c.absorb(ctx, group[0])

		return
	}
	group, releases := authorizeIngestGroup(ctx, group)
	defer releaseIngestGroup(releases)

	admitted := c.admitIntakeGroup(ctx, group)
	if containsRedirectObservation(admitted) {
		c.absorbRedirectGroup(ctx, admitted)
		return
	}
	if emptyRenders {
		admitted = c.beginObservations(ctx, admitted)
	}
	admitted = coalesceIngestDeliveries(admitted)
	regular, ready := c.prepareIntakeObservations(ctx, admitted)
	if !ready {
		return
	}
	reservation, err := c.reserveIngestDocumentLineages(ctx, regular)
	if err != nil {
		c.redeliverGroup(ctx, regular, "document lineage reservation", err)

		return
	}
	defer c.releaseIngestDocumentLineages(reservation)
	regular = c.preserveTextOnEmptyPage(ctx, regular)
	c.absorbReservedIntakeGroup(ctx, regular, reservation)
}

func (c *IngestConsumer) absorbReservedIntakeGroup(
	ctx context.Context,
	regular []IngestDelivery,
	reservation documentstore.DocumentLineageReservation,
) {
	withDocs := make([]IngestDelivery, 0, len(regular))
	docs := make([]documentstore.Document, 0, len(regular))
	tail := make([]IngestDelivery, 0, len(regular))
	for _, delivery := range regular {
		batch := delivery.Batch
		if c.documents == nil || !hasDocument(batch.Document) {
			tail = append(tail, delivery)

			continue
		}
		doc := c.prepareDocument(&delivery, batch.Document)
		withDocs = append(withDocs, delivery)
		docs = append(docs, doc)
	}
	withDocs, docs = c.absorbUnchangedRecrawls(ctx, withDocs, docs, reservation)

	if len(docs) > 0 && !c.storeReservedDocumentGroup(
		ctx,
		withDocs,
		docs,
		reservation,
	) {
		withDocs = nil
	}
	c.absorbReservedTailGroup(ctx, append(tail, withDocs...), reservation)
}

func (c *IngestConsumer) absorbTailGroup(ctx context.Context, group []IngestDelivery) {
	c.absorbReservedTailGroup(ctx, group, nil)
}

func (c *IngestConsumer) absorbReservedTailGroup(
	ctx context.Context,
	group []IngestDelivery,
	reservation documentstore.DocumentLineageReservation,
) {
	if len(group) == 0 {
		return
	}
	if len(group) == 1 {
		c.absorbReservedTail(ctx, group[0], reservation)

		return
	}
	if c.updateReservedInboundAnchors(ctx, group, reservation) {
		return
	}
	metadata := make([]yagomodel.URIMetadataRow, 0, len(group))
	for _, delivery := range group {
		metadata = append(metadata, delivery.Batch.Metadata...)
	}
	urlReceipt, err := c.urls.Receive(ctx, ownedIngestMetadata(metadata))
	if err != nil {
		c.redeliverGroup(ctx, group, "url metadata store", err)

		return
	}
	if urlReceipt.Busy {
		c.redeliverGroup(ctx, group, "url metadata at capacity", nil)

		return
	}

	group = c.replaceStoredPostings(ctx, group)
	if len(group) == 0 {
		return
	}

	c.recordResponseValidators(ctx, c.recordFetchGroup(ctx, group))
	if !c.completeObservations(ctx, group) {
		return
	}
	for _, delivery := range group {
		c.finishAbsorbed(ctx, delivery)
	}
}

// finishAbsorbed counts, acknowledges, and logs one absorbed delivery after
// its group's stores committed.
func (c *IngestConsumer) finishAbsorbed(ctx context.Context, delivery IngestDelivery) {
	batch := delivery.Batch
	c.observeQualityDemotion(delivery)
	if c.observer != nil {
		c.observer.ObserveAbsorbed(
			len(batch.Document.ExtractedText),
			len(batch.Metadata),
			len(batch.Postings),
		)
	}
	if err := delivery.Ack(ctx); err != nil {
		slog.WarnContext(ctx, msgIngestAckFailed,
			slog.String("sourceUrl", batch.SourceURL), slog.Any("error", err))

		return
	}
	slog.DebugContext(ctx, msgIngestBatchAbsorbed,
		slog.String("sourceUrl", batch.SourceURL),
		slog.Bool("document", hasDocument(batch.Document)),
		slog.Int("metadata", len(batch.Metadata)),
		slog.Int("postings", len(batch.Postings)))
}

// staleBatchSweeper is the optional sweeper capability that purges a whole
// micro-batch's stale postings in one transaction; a sweeper without it falls
// back to the per-page sweep.
type staleBatchSweeper interface {
	PurgeStalePostingsForURLs(
		ctx context.Context,
		staleByURL map[yagomodel.Hash]map[yagomodel.Hash]struct{},
	) (int, error)
}

// sweepStaleGroup runs the RWI-01 stale sweep for the group and returns the
// deliveries that may proceed; failures redeliver (the whole group under the
// batch capability, per delivery on the fallback path).
func (c *IngestConsumer) sweepStaleGroup(
	ctx context.Context,
	group []IngestDelivery,
) []IngestDelivery {
	batchSweeper, batched := c.stale.(staleBatchSweeper)
	if !batched {
		kept := group[:0]
		for _, delivery := range group {
			if err := c.sweepStale(ctx, delivery.Batch); err != nil {
				c.redeliver(ctx, delivery, delivery.Batch.SourceURL, "stale posting sweep", err)

				continue
			}
			kept = append(kept, delivery)
		}

		return kept
	}

	kept, staleByURL := c.liveWords(ctx, group)
	if len(staleByURL) == 0 {
		return kept
	}
	if _, err := batchSweeper.PurgeStalePostingsForURLs(ctx, staleByURL); err != nil {
		c.redeliverGroup(ctx, kept, "stale posting sweep", err)

		return nil
	}

	return kept
}

// fetchBatchRecorder is the optional recorder capability that schedules a whole
// micro-batch's recrawls in one transaction; a recorder without it falls back
// to the per-page best-effort record.
type fetchBatchRecorder interface {
	RecordFetches(ctx context.Context, urls, profileHandles []string, fetchedAt []time.Time) error
}

// recordFetchGroup feeds the recrawl schedule for every real page fetch in the
// group. Like recordFetch it is best-effort: a failure is logged, never
// propagated, so it cannot fail an ingest that already stored its data.
func (c *IngestConsumer) recordFetchGroup(
	ctx context.Context, group []IngestDelivery,
) []IngestDelivery {
	if handled, recorded := c.recordObservedFetches(ctx, group, false); handled {
		if recorded {
			return group
		}
		return nil
	}
	hintedRecorder, hinted := c.recorder.(sourceModifiedFetchBatchRecorder)
	batchRecorder, batched := c.recorder.(fetchBatchRecorder)
	profileRecorder, profileBatched := c.recorder.(profileFetchBatchRecorder)
	if !hinted && !batched && !profileBatched {
		return c.recordFetchesIndividually(ctx, group)
	}
	fetches := collectRecrawlFetches(group)
	if len(fetches.urls) == 0 {
		return group
	}
	var err error
	switch {
	case profileBatched && len(fetches.profiles) == len(fetches.urls):
		err = profileRecorder.RecordProfileFetches(
			ctx, fetches.urls, fetches.profiles, fetches.fetched, fetches.modified,
		)
	case hinted:
		err = hintedRecorder.RecordFetchesWithSourceModified(
			ctx, fetches.urls, fetches.handles, fetches.fetched, fetches.modified,
		)
	case batched:
		err = batchRecorder.RecordFetches(ctx, fetches.urls, fetches.handles, fetches.fetched)
	default:
		return c.recordFetchesIndividually(ctx, group)
	}
	if err != nil {
		slog.WarnContext(ctx, msgRecrawlRecordFailed, slog.Any("error", err))
		c.clearFailedScheduleValidators(ctx, group)
		return nil
	}
	return group
}

func (c *IngestConsumer) recordFetchesIndividually(
	ctx context.Context, group []IngestDelivery,
) []IngestDelivery {
	recorded := make([]IngestDelivery, 0, len(group))
	for _, delivery := range group {
		if c.recordFetch(ctx, delivery) {
			recorded = append(recorded, delivery)
		}
	}
	return recorded
}

// storeDocumentGroup persists the documents through one vault Receive and one
// index batch; on failure or backpressure every carrying delivery is
// redelivered so the store and the index stay in step, and the group reports
// false.
func (c *IngestConsumer) storeDocumentGroup(
	ctx context.Context,
	deliveries []IngestDelivery,
	docs []documentstore.Document,
) bool {
	return c.storeReservedDocumentGroup(ctx, deliveries, docs, nil)
}

func (c *IngestConsumer) storeReservedDocumentGroup(
	ctx context.Context,
	deliveries []IngestDelivery,
	docs []documentstore.Document,
	reservation documentstore.DocumentLineageReservation,
) bool {
	canonical, err := c.canonicalIngestDocuments(ctx, reservation, docs)
	if err != nil {
		c.redeliverGroup(ctx, deliveries, "document canonicalization", err)

		return false
	}
	projection, err := c.prepareDocumentClusters(ctx, canonical)
	if err != nil {
		c.redeliverGroup(ctx, deliveries, "content cluster", err)

		return false
	}
	defer projection.release()
	docs = projection.documents
	receipt, err := c.documents.Receive(ctx, docs)
	if err != nil {
		c.redeliverGroup(ctx, deliveries, "document store", err)

		return false
	}
	if receipt.Busy {
		c.redeliverGroup(ctx, deliveries, "document store at capacity", nil)

		return false
	}
	clearGroupRefusedQualityEvidence(deliveries, receipt)
	docs = c.committedDocuments(receipt, docs)
	if projection.replay {
		docs = projection.documents
	}
	if c.index != nil {
		if err := c.indexDocuments(ctx, docs); err != nil {
			c.redeliverGroup(ctx, deliveries, "search index", err)

			return false
		}
	}
	if err := projection.finalize(ctx); err != nil {
		c.redeliverGroup(ctx, deliveries, "content cluster finalization", err)

		return false
	}

	return true
}

// indexDocuments prefers the index's bulk path and falls back to per-document
// indexing when the backend offers none.
func (c *IngestConsumer) indexDocuments(
	ctx context.Context,
	docs []documentstore.Document,
) error {
	started := time.Now()
	err := c.writeSearchIndexDocuments(ctx, docs)
	if c.indexWrites != nil {
		c.indexWrites.ObserveSearchIndexWrite(time.Since(started), len(docs), err != nil)
	}

	return err
}

func (c *IngestConsumer) writeSearchIndexDocuments(
	ctx context.Context,
	docs []documentstore.Document,
) error {
	if bulk, ok := c.index.(searchindex.BatchIndexer); ok {
		//nolint:wrapcheck // the caller labels the failure for redelivery.
		return bulk.IndexBatch(ctx, docs)
	}
	for _, doc := range docs {
		if err := c.index.Index(ctx, doc); err != nil {
			//nolint:wrapcheck // the caller labels the failure for redelivery.
			return err
		}
	}

	return nil
}

func (c *IngestConsumer) redeliverGroup(
	ctx context.Context,
	deliveries []IngestDelivery,
	reason string,
	cause error,
) {
	for _, delivery := range deliveries {
		c.redeliver(ctx, delivery, delivery.Batch.SourceURL, reason, cause)
	}
}
