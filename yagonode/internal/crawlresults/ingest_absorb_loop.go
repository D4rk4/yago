package crawlresults

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

const (
	msgIngestBatchAbsorbed = "ingest batch absorbed"
	msgIngestBatchDeferred = "ingest batch deferred"
	msgIngestBatchRejected = "ingest batch rejected"
	msgIngestAckFailed     = "ingest batch ack failed"
	msgIngestNakFailed     = "ingest batch nak failed"
	msgRecrawlRecordFailed = "recrawl schedule record failed"
	msgIngestLowQuality    = "ingest document rejected by quality gate"
	msgIngestRemovalPurged = "ingest dead page purged"
)

func (c *IngestConsumer) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case delivery, ok := <-c.stream.Receive():
			if !ok {
				return
			}
			started := time.Now()
			group := c.drainPending(ctx, delivery)
			c.observeSubmittedIngestQueue(group)
			c.absorbGroup(ctx, group)
			c.observeIngestStage(IngestStageConsumerBatch, time.Since(started))
		}
	}
}

func (c *IngestConsumer) absorb(ctx context.Context, delivery IngestDelivery) {
	finishAuthorization := c.measureIngestStage(IngestStageDeliveryAuthorization)
	release, authorized := authorizeIngestDelivery(ctx, delivery)
	finishAuthorization()
	if !authorized {
		return
	}
	defer release()
	c.absorbAuthorized(ctx, delivery)
}

func (c *IngestConsumer) absorbAuthorized(ctx context.Context, delivery IngestDelivery) {
	if delivery.Batch.Removed {
		c.absorbRemoval(ctx, delivery)
		return
	}
	finishAdmission := c.measureIngestStage(IngestStageDeliveryAdmission)
	passedGates := c.passesGates(ctx, delivery)
	finishAdmission()
	if !passedGates {
		return
	}
	finishAdmission = c.measureIngestStage(IngestStageStorageAdmission)
	admitted := c.admitStorageGrowth(ctx, []IngestDelivery{delivery})
	finishAdmission()
	if !admitted {
		return
	}
	finishObservation := c.measureIngestStage(IngestStageObservationHistory)
	current := c.beginObservations(ctx, []IngestDelivery{delivery})
	finishObservation()
	if len(current) == 0 {
		return
	}
	delivery = current[0]
	finishReservation := c.measureIngestStage(IngestStageLineageReservation)
	reservation, err := c.reserveIngestDocumentLineages(ctx, []IngestDelivery{delivery})
	finishReservation()
	if err != nil {
		c.redeliver(ctx, delivery, delivery.Batch.SourceURL, "document lineage reservation", err)

		return
	}
	defer c.releaseIngestDocumentLineages(reservation)
	if c.absorbComparedDocument(ctx, delivery, reservation) {
		return
	}
	if deferred := c.storeReservedDocument(
		ctx,
		delivery,
		delivery.Batch,
		reservation,
	); deferred {
		return
	}
	c.absorbReservedTail(ctx, delivery, reservation)
}

// absorbRemoval purges a dead-page tombstone (ADR-0034): a Removed batch names a
// URL a recrawl found permanently gone (404/410) and carries no document, so the
// document-store and content-quality gates are bypassed. Profile ownership is
// still enforced — a foreign crawler must not be able to delete arbitrary URLs —
// then the URL's postings and metadata are dropped idempotently and the delivery
// is acked. A purge failure redelivers so the tombstone is retried; a malformed
// source URL is a poison batch and is dropped.
func (c *IngestConsumer) absorbRemoval(ctx context.Context, delivery IngestDelivery) {
	finishAdmission := c.measureIngestStage(IngestStageDeliveryAdmission)
	passedGates := c.passesGates(ctx, delivery)
	finishAdmission()
	if !passedGates {
		return
	}
	finishObservation := c.measureIngestStage(IngestStageObservationHistory)
	current := c.beginObservations(ctx, []IngestDelivery{delivery})
	finishObservation()
	if len(current) == 0 {
		return
	}
	delivery = current[0]
	c.purgeRemoval(ctx, delivery)
}

func (c *IngestConsumer) purgeRemoval(ctx context.Context, delivery IngestDelivery) {
	batch := delivery.Batch
	hash, err := c.hashURL(batch.SourceURL)
	if err != nil {
		c.reject(ctx, delivery, "hash source url")

		return
	}
	var purgeErr error
	if resolved, ok := c.purger.(ResolvedURLPurger); ok {
		purgeErr = resolved.PurgeResolved(
			ctx,
			[]string{batch.SourceURL},
			[]yagomodel.Hash{hash.Hash()},
		)
	} else {
		purgeErr = c.purger.Purge(ctx, []yagomodel.Hash{hash.Hash()})
	}
	if purgeErr != nil {
		c.redeliver(ctx, delivery, batch.SourceURL, "purge removal", purgeErr)

		return
	}
	finishObservation := c.measureIngestStage(IngestStageObservationHistory)
	observationsComplete := c.completeObservations(ctx, []IngestDelivery{delivery})
	finishObservation()
	if !observationsComplete {
		return
	}
	if err := delivery.Ack(ctx); err != nil {
		slog.WarnContext(ctx, msgIngestAckFailed,
			slog.String("sourceUrl", batch.SourceURL), slog.Any("error", err))

		return
	}
	slog.DebugContext(ctx, msgIngestRemovalPurged, slog.String("sourceUrl", batch.SourceURL))
}

// passesGates runs the per-delivery admission gates — wire validity, profile
// ownership, and the content-quality rule — handling rejection and redelivery
// itself; it reports whether the delivery may proceed to storage.
func (c *IngestConsumer) passesGates(ctx context.Context, delivery IngestDelivery) bool {
	batch := delivery.Batch
	if reason := batchRejectionReason(batch); reason != "" {
		c.reject(ctx, delivery, reason)

		return false
	}
	owned, err := c.owner.OwnsProfile(ctx, batch.ProfileHandle)
	if err != nil {
		c.redeliver(ctx, delivery, batch.SourceURL, "ownership check", err)

		return false
	}
	if !owned {
		c.reject(ctx, delivery, "unowned profile")

		return false
	}
	if !delivery.ImportOnly {
		if rule := c.qualityRejectionRule(batch); rule != "" {
			c.rejectLowQuality(ctx, delivery, rule)

			return false
		}
	}

	return true
}

// absorbTail persists the batch's URL metadata and postings and acknowledges
// the delivery; it runs after the document (if any) is stored and indexed.
func (c *IngestConsumer) absorbTail(ctx context.Context, delivery IngestDelivery) {
	c.absorbReservedTail(ctx, delivery, nil)
}

func (c *IngestConsumer) absorbReservedTail(
	ctx context.Context,
	delivery IngestDelivery,
	reservation documentstore.DocumentLineageReservation,
) {
	batch := delivery.Batch
	finishAnchors := c.measureIngestStage(IngestStageOutboundAnchorUpdate)
	anchorsDeferred := c.updateReservedInboundAnchors(ctx, []IngestDelivery{delivery}, reservation)
	finishAnchors()
	if anchorsDeferred {
		return
	}
	started := time.Now()
	urlReceipt, err := c.urls.Receive(ctx, batch.Metadata)
	if err != nil {
		c.observeIngestStage(IngestStageURLMetadataWrite, time.Since(started))
		c.redeliver(ctx, delivery, batch.SourceURL, "url metadata store", err)
		return
	}
	c.observeIngestStage(IngestStageURLMetadataWrite, time.Since(started))
	if urlReceipt.Busy {
		c.redeliver(ctx, delivery, batch.SourceURL, "url metadata at capacity", nil)
		return
	}

	started = time.Now()
	if err := c.sweepStale(ctx, batch); err != nil {
		c.observeIngestStage(IngestStageStalePostingSweep, time.Since(started))
		c.redeliver(ctx, delivery, batch.SourceURL, "stale posting sweep", err)
		return
	}
	c.observeIngestStage(IngestStageStalePostingSweep, time.Since(started))
	started = time.Now()
	postingReceipt, err := c.postings.Receive(ctx, batch.Postings)
	c.observeIngestStage(IngestStageRWIPostingWrite, time.Since(started))
	if err != nil {
		c.redeliver(ctx, delivery, batch.SourceURL, "posting store", err)
		return
	}
	if postingReceipt.Busy {
		c.redeliver(ctx, delivery, batch.SourceURL, "posting store at capacity", nil)
		return
	}

	finishRecrawl := c.measureIngestStage(IngestStageRecrawlSchedule)
	c.recordFetch(ctx, delivery)
	finishRecrawl()
	finishObservation := c.measureIngestStage(IngestStageObservationHistory)
	observationsComplete := c.completeObservations(ctx, []IngestDelivery{delivery})
	finishObservation()
	if !observationsComplete {
		return
	}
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

// storeDocument persists and indexes the batch's document, if it carries one. It
// returns true when the batch was redelivered (a store error or capacity
// backpressure), so absorb stops before metadata and postings; a document store
// and its search index must stay in step.
func (c *IngestConsumer) storeDocument(
	ctx context.Context,
	delivery IngestDelivery,
	batch yagocrawlcontract.IngestBatch,
) bool {
	return c.storeReservedDocument(ctx, delivery, batch, nil)
}

func (c *IngestConsumer) storeReservedDocument(
	ctx context.Context,
	delivery IngestDelivery,
	batch yagocrawlcontract.IngestBatch,
	reservation documentstore.DocumentLineageReservation,
) bool {
	if c.documents == nil || !hasDocument(batch.Document) {
		return false
	}

	doc := documentFromIngestWithSafety(batch.Document, c.safety)
	finishCanonicalization := c.measureIngestStage(IngestStageDocumentCanonicalization)
	docs, err := c.canonicalIngestDocuments(
		ctx,
		reservation,
		[]documentstore.Document{doc},
	)
	finishCanonicalization()
	if err != nil {
		c.redeliver(ctx, delivery, batch.SourceURL, "document canonicalization", err)

		return true
	}
	finishClusterPreparation := c.measureIngestStage(IngestStageContentClusterPreparation)
	projection, err := c.prepareIngestDocumentClusters(
		ctx,
		[]IngestDelivery{delivery},
		docs,
	)
	finishClusterPreparation()
	if err != nil {
		c.redeliver(ctx, delivery, batch.SourceURL, "content cluster", err)

		return true
	}
	defer projection.release()
	docs = projection.documents
	started := time.Now()
	receipt, err := c.documents.Receive(ctx, docs)
	c.observeIngestStage(IngestStageDocumentWrite, time.Since(started))
	if err != nil {
		c.redeliver(ctx, delivery, batch.SourceURL, "document store", err)
		return true
	}
	if receipt.Busy {
		c.redeliver(ctx, delivery, batch.SourceURL, "document store at capacity", nil)
		return true
	}
	docs = c.committedDocuments(receipt, docs)
	if projection.replay {
		docs = projection.documents
	}
	if c.index != nil {
		if err := c.indexDocuments(ctx, docs); err != nil {
			c.redeliver(ctx, delivery, batch.SourceURL, "search index", err)
			return true
		}
	}
	finishClusterFinalization := c.measureIngestStage(IngestStageContentClusterFinalization)
	finalizationErr := projection.finalize(ctx)
	finishClusterFinalization()
	if finalizationErr != nil {
		c.redeliver(ctx, delivery, batch.SourceURL, "content cluster finalization", finalizationErr)

		return true
	}

	return false
}

func (c *IngestConsumer) prepareIngestDocumentClusters(
	ctx context.Context,
	deliveries []IngestDelivery,
	docs []documentstore.Document,
) (documentClusterProjection, error) {
	if len(deliveries) == 0 {
		return c.prepareDocumentClusters(ctx, docs)
	}
	for _, delivery := range deliveries {
		if !delivery.ImportOnly {
			return c.prepareDocumentClusters(ctx, docs)
		}
	}

	return documentClusterProjection{documents: docs}, nil
}

// qualityRejectionRule names the quality rule the batch's document text
// violates, or "" when the batch may be absorbed (no gate, no document, or
// text worth indexing). The gate's Gopher/C4 heuristics model WEB PAGES —
// word-count floors and boilerplate ratios; a parsed document format (PDF
// bulletin, vCard, image or audio metadata) legitimately extracts a handful
// of words, so only web-page content types face the gate (CRAWL-17 wrap-up:
// a real 1999 PDF was fetched, parsed, and then silently dropped here).
func (c *IngestConsumer) qualityRejectionRule(batch yagocrawlcontract.IngestBatch) string {
	if c.quality == nil || !hasDocument(batch.Document) ||
		batch.Document.ExtractedText == "" ||
		!webPageContentType(batch.Document.ContentType) {
		return ""
	}

	return c.quality(batch.Document.ExtractedText)
}

// webPageContentType reports whether the document is an ordinary web page —
// the corpus the spam heuristics were built for.
func webPageContentType(contentType string) bool {
	mediaType, _, _ := strings.Cut(contentType, ";")
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "", "text/html", "application/xhtml+xml", "text/plain":
		return true
	default:
		return false
	}
}

// rejectLowQuality drops a batch whose page failed the content-quality gate:
// the document is not stored, its postings never reach the shared index, and
// the rejection is counted with its rule named.
func (c *IngestConsumer) rejectLowQuality(
	ctx context.Context,
	delivery IngestDelivery,
	rule string,
) {
	if c.observer != nil {
		c.observer.ObserveLowQuality()
	}
	// Info, not Debug: this is a silent page loss. Production runs at INFO, so
	// a Debug line meant an operator watching pages vanish had nothing to grep
	// and only an aggregate counter to go on.
	slog.InfoContext(ctx, msgIngestLowQuality,
		slog.String("sourceUrl", delivery.Batch.SourceURL),
		slog.String("rule", rule))
	if err := rejectIngestDelivery(ctx, delivery, rule); err != nil {
		slog.WarnContext(ctx, msgIngestAckFailed,
			slog.String("sourceUrl", delivery.Batch.SourceURL), slog.Any("error", err))
	}
}

// rejectIngestDelivery consumes a delivery whose document was refused, telling
// the crawler the page was not stored so it is not tallied as indexed. Deliveries
// without a Reject hook fall back to a plain acknowledgement.
func rejectIngestDelivery(
	ctx context.Context,
	delivery IngestDelivery,
	rule string,
) error {
	if delivery.Reject != nil {
		return delivery.Reject(ctx, rule)
	}

	return delivery.Ack(ctx)
}

// recordFetch feeds the recrawl schedule after a page batch is absorbed. It is
// best-effort: a failure is logged, never propagated, so it cannot fail an ingest
// that already stored its document, metadata, and postings. Only real page fetches
// (a document with a source URL and a fetch time) are recorded.
func (c *IngestConsumer) recordFetch(ctx context.Context, delivery IngestDelivery) bool {
	if handled, recorded := c.recordObservedFetches(
		ctx,
		[]IngestDelivery{delivery},
		false,
	); handled {
		return recorded
	}
	batch := delivery.Batch
	if delivery.ImportOnly || batch.SourceURL == "" ||
		!hasDocument(batch.Document) ||
		batch.Document.FetchedAt.IsZero() {
		return true
	}
	url := recrawlScheduleURL(batch)
	var err error
	if recorder, ok := c.recorder.(profileFetchRecorder); ok &&
		delivery.CrawlProfile != nil &&
		delivery.CrawlProfile.Handle == batch.ProfileHandle {
		err = recorder.RecordProfileFetch(
			ctx,
			url,
			*delivery.CrawlProfile,
			batch.Document.FetchedAt,
			batch.SourceModifiedAt,
		)
	} else if recorder, ok := c.recorder.(sourceModifiedFetchRecorder); ok {
		err = recorder.RecordFetchWithSourceModified(
			ctx,
			url,
			batch.ProfileHandle,
			batch.Document.FetchedAt,
			batch.SourceModifiedAt,
		)
	} else {
		err = c.recorder.RecordFetch(
			ctx,
			url,
			batch.ProfileHandle,
			batch.Document.FetchedAt,
		)
	}
	if err != nil {
		if c.observer != nil {
			c.observer.ObserveScheduleFailure()
		}
		slog.WarnContext(ctx, msgRecrawlRecordFailed,
			slog.String("sourceUrl", batch.SourceURL), slog.Any("error", err))
		c.clearFailedScheduleValidators(ctx, []IngestDelivery{delivery})
	}
	return err == nil
}

// batchRejectionReason returns why a batch is malformed, or "" when it is well
// formed. A batch must name the source URL it came from, and any document it
// carries must have a URL to be stored under; a batch failing either cannot be
// attributed or indexed, so retrying it would only re-fail — it is dropped, not
// deferred.
func batchRejectionReason(batch yagocrawlcontract.IngestBatch) string {
	if batch.SourceURL == "" {
		return "missing source url"
	}
	if hasDocument(batch.Document) &&
		batch.Document.NormalizedURL == "" &&
		batch.Document.CanonicalURL == "" {
		return "document without url"
	}

	return ""
}

// reject drops a malformed batch: it records the rejection, logs the reason, and
// acks the delivery so the poison batch leaves the queue instead of being
// redelivered forever.
func (c *IngestConsumer) reject(ctx context.Context, delivery IngestDelivery, reason string) {
	if c.observer != nil {
		c.observer.ObserveRejected()
	}
	slog.WarnContext(ctx, msgIngestBatchRejected,
		slog.String("sourceUrl", delivery.Batch.SourceURL),
		slog.String("reason", reason))
	if err := delivery.Ack(ctx); err != nil {
		slog.WarnContext(ctx, msgIngestAckFailed,
			slog.String("sourceUrl", delivery.Batch.SourceURL), slog.Any("error", err))
	}
}

func hasDocument(doc yagocrawlcontract.DocumentIngest) bool {
	return doc.NormalizedURL != "" || doc.CanonicalURL != "" || doc.ExtractedText != ""
}

func documentFromIngest(doc yagocrawlcontract.DocumentIngest) documentstore.Document {
	return documentFromIngestWithSafety(doc, nil)
}

func documentFromIngestWithSafety(
	doc yagocrawlcontract.DocumentIngest,
	classifier ContentSafetyClassifier,
) documentstore.Document {
	return documentstore.Document{
		ExtractionGeneration:        doc.ExtractionGeneration,
		CanonicalURL:                doc.CanonicalURL,
		NormalizedURL:               doc.NormalizedURL,
		Title:                       doc.Title,
		Headings:                    slices.Clone(doc.Headings),
		ExtractedText:               doc.ExtractedText,
		ContentQuality:              contentQualityFromText(doc.ExtractedText),
		ContentSafety:               contentSafetyFromIngest(doc, classifier),
		RawContentReference:         doc.RawContentReference,
		Language:                    doc.Language,
		ContentType:                 doc.ContentType,
		FetchStatus:                 doc.FetchStatus,
		FetchedAt:                   doc.FetchedAt,
		IndexedAt:                   doc.IndexedAt,
		PublishedAt:                 doc.PublishedAt,
		ModifiedAt:                  doc.ModifiedAt,
		FirstSeenAt:                 doc.FirstSeenAt,
		ContentChangedAt:            doc.ContentChangedAt,
		DateConfidence:              doc.DateConfidence,
		DateSource:                  doc.DateSource,
		ContentHash:                 doc.ContentHash,
		Outlinks:                    slices.Clone(doc.Outlinks),
		Inlinks:                     anchorTextFromIngest(doc.Inlinks),
		OutboundAnchors:             outboundAnchorsFromIngest(doc.OutboundAnchors),
		OutboundAnchorEvidenceKnown: doc.OutboundAnchorEvidenceKnown,
		Images:                      imageMetadataFromIngest(doc.Images),
		Metadata:                    maps.Clone(doc.Metadata),
	}
}

func outboundAnchorsFromIngest(
	in []yagocrawlcontract.OutboundAnchor,
) []documentstore.OutboundAnchor {
	out := make([]documentstore.OutboundAnchor, 0, len(in))
	for _, anchor := range in {
		out = append(out, documentstore.OutboundAnchor{
			TargetURL:     anchor.TargetURL,
			Text:          anchor.Text,
			NoFollow:      anchor.NoFollow,
			UserGenerated: anchor.UserGenerated,
			Sponsored:     anchor.Sponsored,
		})
	}

	return out
}

func anchorTextFromIngest(in []yagocrawlcontract.AnchorText) []documentstore.AnchorText {
	out := make([]documentstore.AnchorText, 0, len(in))
	for _, anchor := range in {
		out = append(out, documentstore.AnchorText{
			URL:           anchor.URL,
			Text:          anchor.Text,
			NoFollow:      anchor.NoFollow,
			UserGenerated: anchor.UserGenerated,
			Sponsored:     anchor.Sponsored,
		})
	}
	return out
}

func imageMetadataFromIngest(in []yagocrawlcontract.ImageMetadata) []documentstore.ImageMetadata {
	out := make([]documentstore.ImageMetadata, 0, len(in))
	for _, image := range in {
		out = append(out, documentstore.ImageMetadata{
			URL:     image.URL,
			AltText: image.AltText,
		})
	}
	return out
}

// redeliver naks a batch so the stream hands it back later. A nil cause means
// plain capacity backpressure — an expected, self-clearing condition logged at
// debug so a busy vault cannot flood the operator; a non-nil cause is a real
// storage fault and is logged at warn with the error.
func (c *IngestConsumer) redeliver(
	ctx context.Context,
	delivery IngestDelivery,
	sourceURL string,
	reason string,
	cause error,
) {
	if c.observer != nil {
		c.observer.ObserveDeferred()
	}
	if cause != nil {
		slog.WarnContext(ctx, msgIngestBatchDeferred,
			slog.String("sourceUrl", sourceURL),
			slog.String("reason", reason),
			slog.Any("error", cause))
	} else {
		slog.DebugContext(ctx, msgIngestBatchDeferred,
			slog.String("sourceUrl", sourceURL),
			slog.String("reason", reason))
	}
	if err := delivery.Nak(ctx); err != nil {
		slog.WarnContext(ctx, msgIngestNakFailed,
			slog.String("sourceUrl", sourceURL), slog.Any("error", err))
	}
}

// sweepStale purges the source URL's postings for words the fresh batch no
// longer carries (RWI-01), so a changed page stops matching its removed words.
// A batch without postings is left untouched: partial ingests (and the DHT
// intake, which never passes here) must not wipe a URL's index.
func (c *IngestConsumer) sweepStale(
	ctx context.Context,
	batch yagocrawlcontract.IngestBatch,
) error {
	if len(batch.Postings) == 0 {
		return nil
	}
	urlHash, err := c.hashURL(batch.SourceURL)
	if err != nil {
		return fmt.Errorf("hash source url: %w", err)
	}
	live := make(map[yagomodel.Hash]struct{}, len(batch.Postings))
	for _, posting := range batch.Postings {
		live[posting.WordHash] = struct{}{}
	}
	if _, err := c.stale.PurgeStalePostings(ctx, urlHash.Hash(), live); err != nil {
		return fmt.Errorf("purge stale postings: %w", err)
	}

	return nil
}
