package crawlresults

import (
	"context"
	"slices"
)

func containsRedirectObservation(deliveries []IngestDelivery) bool {
	for _, delivery := range deliveries {
		if redirectObservationURL(delivery.Batch) != "" {
			return true
		}
	}
	return false
}

func (c *IngestConsumer) absorbRedirectGroup(ctx context.Context, deliveries []IngestDelivery) {
	slices.SortStableFunc(deliveries, func(left, right IngestDelivery) int {
		return compareObservations(
			right.observationEvidence.record,
			left.observationEvidence.record,
		)
	})
	for _, delivery := range deliveries {
		c.absorbAuthorized(ctx, delivery)
	}
}

func observationCompletionCandidates(candidates []observationCandidate) []observationCandidate {
	expanded := make([]observationCandidate, 0, len(candidates)*2)
	for _, candidate := range candidates {
		if candidate.redirectSourceURL == "" {
			expanded = append(expanded, candidate)
			continue
		}
		target := candidate
		target.targetOnly = true
		expanded = append(expanded, target)
		candidate.sourceURL = candidate.redirectSourceURL
		candidate.redirectSourceURL = ""
		candidate.requestedOnly = true
		candidate.record.AbsorbedRevision = nil
		expanded = append(expanded, candidate)
	}
	return expanded
}

func (c *IngestConsumer) acknowledgeRedirectSchedule(ctx context.Context, delivery IngestDelivery) {
	if c.recordFetch(ctx, delivery) {
		c.recordResponseValidators(ctx, []IngestDelivery{delivery})
	}
	if c.completeRequestedObservation(ctx, delivery) {
		c.acknowledgeOrderedObservation(ctx, delivery, observationSuperseded)
	}
}

func (c *IngestConsumer) completeRequestedObservation(
	ctx context.Context,
	delivery IngestDelivery,
) bool {
	candidate := *delivery.observationEvidence
	if candidate.redirectSourceURL != "" {
		candidate.sourceURL = candidate.redirectSourceURL
		candidate.redirectSourceURL = ""
	}
	candidate.requestedOnly = true
	delivery.observationEvidence = &candidate
	return c.completeObservations(ctx, []IngestDelivery{delivery})
}
