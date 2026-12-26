package crawlresults

import (
	"context"
	"unicode"
)

func (c *IngestConsumer) partitionEmptyRenders(
	group []IngestDelivery,
) ([]IngestDelivery, []IngestDelivery) {
	regular := make([]IngestDelivery, 0, len(group))
	empty := make([]IngestDelivery, 0, len(group))
	for _, delivery := range group {
		batch := delivery.Batch
		if c.quality != nil && batch.RedirectSourceURL == "" && qualityGateDocument(batch) &&
			hasPageMetadata(batch.Document) && !hasExtractedWords(batch.Document.ExtractedText) {
			empty = append(empty, delivery)
		} else {
			regular = append(regular, delivery)
		}
	}
	return regular, empty
}

func (c *IngestConsumer) admitIntakeGroup(
	ctx context.Context,
	group []IngestDelivery,
) []IngestDelivery {
	admitted := make([]IngestDelivery, 0, len(group))
	for _, delivery := range group {
		if c.passesGates(ctx, &delivery) && c.admitRedirectSource(ctx, delivery) {
			admitted = append(admitted, delivery)
		}
	}
	admitted = c.prepareIngestEvidence(ctx, admitted)
	return c.absorbNotModifiedDeliveries(ctx, admitted)
}

func (c *IngestConsumer) prepareIntakeObservations(
	ctx context.Context,
	admitted []IngestDelivery,
) ([]IngestDelivery, bool) {
	regular := make([]IngestDelivery, 0, len(admitted))
	removals := make([]IngestDelivery, 0, len(admitted))
	for _, delivery := range admitted {
		if delivery.Batch.Removed {
			removals = append(removals, delivery)
			continue
		}
		regular = append(regular, delivery)
	}
	for _, delivery := range c.beginObservations(ctx, removals) {
		c.purgeRemoval(ctx, delivery)
	}
	if !c.admitStorageGrowth(ctx, regular) {
		return nil, false
	}
	return c.beginObservations(ctx, regular), true
}

func hasExtractedWords(text string) bool {
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return true
		}
	}
	return false
}
