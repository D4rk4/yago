package crawlresults

import (
	"context"

	"github.com/D4rk4/yago/yagonode/internal/observationorder"
)

func (c *IngestConsumer) prepareIngestEvidence(
	ctx context.Context,
	deliveries []IngestDelivery,
) []IngestDelivery {
	if len(deliveries) == 1 && deliveries[0].observationEvidence != nil {
		return deliveries
	}
	candidates, err := prepareObservationCandidates(ingestBatches(deliveries), nil)
	if err != nil {
		c.redeliverGroup(ctx, deliveries, "observation evidence", err)
		return nil
	}
	for index := range deliveries {
		deliveries[index].observationEvidence = &candidates[index]
	}
	return deliveries
}

func deliveryObservationRecord(delivery IngestDelivery) (urlObservationRecord, error) {
	if delivery.observationEvidence != nil {
		return delivery.observationEvidence.record, nil
	}
	return observationRecord(delivery.Batch)
}

func deliveryObservation(delivery IngestDelivery) (observationorder.Observation, error) {
	record, err := deliveryObservationRecord(delivery)
	if err != nil {
		return observationorder.Observation{}, err
	}
	return observationorder.Observation{
		ObservedAt:    record.ObservedAt,
		ObservationID: record.ObservationID,
	}, nil
}
