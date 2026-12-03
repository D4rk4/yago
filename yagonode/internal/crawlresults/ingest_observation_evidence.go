package crawlresults

import "context"

func (c *IngestConsumer) prepareIngestEvidence(
	ctx context.Context,
	deliveries []IngestDelivery,
) []IngestDelivery {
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
