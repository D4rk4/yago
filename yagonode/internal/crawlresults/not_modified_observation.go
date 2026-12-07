package crawlresults

import (
	"context"
	"log/slog"
)

const (
	msgNotModifiedRecorded = "not-modified observation recorded"
	msgNotModifiedRefused  = "not-modified observation refused"
)

func (c *IngestConsumer) absorbNotModifiedDeliveries(
	ctx context.Context,
	deliveries []IngestDelivery,
) []IngestDelivery {
	remaining := make([]IngestDelivery, 0, len(deliveries))
	for _, delivery := range deliveries {
		if delivery.Batch.NotModified == nil {
			remaining = append(remaining, delivery)

			continue
		}
		c.recordNotModified(ctx, delivery)
	}

	return remaining
}

func (c *IngestConsumer) recordNotModified(ctx context.Context, delivery IngestDelivery) {
	sourceURL := delivery.Batch.SourceURL
	observation, err := notModifiedObservation(delivery)
	if err != nil {
		c.redeliver(ctx, delivery, sourceURL, "not-modified observation", err)
		return
	}
	if delivery.CrawlProfile != nil &&
		delivery.CrawlProfile.Handle == delivery.Batch.ProfileHandle {
		interval := delivery.CrawlProfile.RecrawlIfOlder
		observation.ProfileInterval = &interval
	}
	recorded, err := c.conditional.RecordNotModifiedObservation(ctx, observation)
	if err != nil {
		c.redeliver(ctx, delivery, sourceURL, "not-modified observation", err)

		return
	}
	if history, tracked := c.observations.(notModifiedObservationHistory); recorded && tracked {
		if err := history.recordNotModifiedEvidence(
			ctx,
			*delivery.observationEvidence,
		); err != nil {
			c.redeliver(ctx, delivery, sourceURL, "not-modified history", err)
			return
		}
	}
	c.observeNotModified(recorded)
	settle := delivery.Ack
	if recorded {
		slog.DebugContext(ctx, msgNotModifiedRecorded, slog.String("sourceUrl", sourceURL))
		if delivery.AckRecordedNotModified != nil {
			settle = delivery.AckRecordedNotModified
		}
	} else {
		slog.WarnContext(ctx, msgNotModifiedRefused, slog.String("sourceUrl", sourceURL))
	}
	if err := settle(ctx); err != nil {
		slog.WarnContext(ctx, msgIngestAckFailed,
			slog.String("sourceUrl", sourceURL), slog.Any("error", err))
	}
}
