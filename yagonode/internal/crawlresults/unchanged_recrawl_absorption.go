package crawlresults

import (
	"context"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type UnchangedRecrawlObserver interface {
	ObserveUnchangedRecrawl()
}

func (c *IngestConsumer) submittedRevisionComparison(
	reservation documentstore.DocumentLineageReservation,
) (absorbedRevisionHistory, documentstore.ReservedSubmittedRevisionDirectory, bool) {
	history, tracked := c.observations.(absorbedRevisionHistory)
	directory, compared := c.documents.(documentstore.ReservedSubmittedRevisionDirectory)

	return history, directory, tracked && compared && reservation != nil
}

func (c *IngestConsumer) absorbComparedDocument(
	ctx context.Context,
	delivery IngestDelivery,
	reservation documentstore.DocumentLineageReservation,
) bool {
	_, _, comparable := c.submittedRevisionComparison(reservation)
	if !comparable || !hasDocument(delivery.Batch.Document) {
		return false
	}
	document := c.prepareDocument(&delivery, delivery.Batch.Document)
	changed, documents := c.absorbUnchangedRecrawls(
		ctx,
		[]IngestDelivery{delivery},
		[]documentstore.Document{document},
		reservation,
	)
	if len(changed) == 1 && c.storeReservedDocumentGroup(ctx, changed, documents, reservation) {
		c.absorbReservedTail(ctx, changed[0], reservation)
	}

	return true
}

func (c *IngestConsumer) absorbUnchangedRecrawls(
	ctx context.Context,
	deliveries []IngestDelivery,
	documents []documentstore.Document,
	reservation documentstore.DocumentLineageReservation,
) ([]IngestDelivery, []documentstore.Document) {
	history, directory, comparable := c.submittedRevisionComparison(reservation)
	if !comparable || len(deliveries) == 0 {
		return deliveries, documents
	}
	submitted, err := directory.SubmittedReservedRevisions(ctx, reservation, documents)
	if err != nil {
		c.redeliverGroup(ctx, deliveries, "stored revision comparison", err)

		return nil, nil
	}
	absorbed, err := history.AbsorbedRevisions(ctx, ingestBatches(deliveries))
	if err != nil {
		c.redeliverGroup(ctx, deliveries, "absorbed revision history", err)

		return nil, nil
	}
	unchanged := make([]IngestDelivery, 0, len(deliveries))
	changed := deliveries[:0]
	changedDocuments := documents[:0]
	for index, delivery := range deliveries {
		revision := revisionAfterIngest(documents[index], submitted[index])
		delivery.absorbedRevision = &revision
		if submitted[index].Unchanged && absorbed[index] != nil &&
			absorbed[index].Matches(revision) {
			unchanged = append(unchanged, delivery)

			continue
		}
		changed = append(changed, delivery)
		changedDocuments = append(changedDocuments, documents[index])
	}
	c.acknowledgeUnchangedRecrawls(ctx, unchanged)

	return changed, changedDocuments
}

func revisionAfterIngest(
	document documentstore.Document,
	submitted documentstore.SubmittedRevision,
) yagocrawlcontract.DocumentRevision {
	if submitted.Unchanged {
		return yagocrawlcontract.DocumentRevision{
			ContentHash:          submitted.StoredContentHash,
			ExtractionGeneration: submitted.StoredExtractionGeneration,
			FetchedAt:            submitted.StoredFetchedAt,
		}
	}

	return yagocrawlcontract.DocumentRevision{
		ContentHash:          document.ContentHash,
		ExtractionGeneration: document.ExtractionGeneration,
		FetchedAt:            document.FetchedAt,
	}
}

func (c *IngestConsumer) acknowledgeUnchangedRecrawls(
	ctx context.Context,
	unchanged []IngestDelivery,
) {
	c.recordResponseValidators(ctx, c.recordUnchangedFetchGroup(ctx, unchanged))
	if !c.completeObservations(ctx, unchanged) {
		return
	}
	observer, counted := c.observer.(UnchangedRecrawlObserver)
	for _, delivery := range unchanged {
		if counted {
			observer.ObserveUnchangedRecrawl()
		}
		c.finishAbsorbed(ctx, delivery)
	}
}

func (c *IngestConsumer) completeObservationHistory(
	ctx context.Context,
	deliveries []IngestDelivery,
) bool {
	batches := ingestBatches(deliveries)
	var err error
	if history, tracked := c.observations.(absorbedRevisionHistory); tracked {
		revisions := make([]*yagocrawlcontract.DocumentRevision, 0, len(deliveries))
		for _, delivery := range deliveries {
			revisions = append(revisions, delivery.absorbedRevision)
		}
		if evidenceHistory, ok := c.observations.(observationEvidenceHistory); ok {
			evidence := make([]observationCandidate, 0, len(deliveries))
			for _, delivery := range deliveries {
				evidence = append(evidence, *delivery.observationEvidence)
			}
			err = evidenceHistory.completeObservationEvidence(ctx, evidence, revisions)
		} else {
			err = history.CompleteAbsorbed(ctx, batches, revisions)
		}
	} else {
		err = c.observations.Complete(ctx, batches)
	}
	if err != nil {
		c.redeliverGroup(ctx, deliveries, "observation completion", err)

		return false
	}

	return true
}
