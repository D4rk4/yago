package crawlresults

import (
	"context"
	"log/slog"
)

const msgFailedScheduleValidatorsClearFailed = "failed schedule validators clear failed"

type failedScheduleValidatorClearer interface {
	ClearFailedScheduleValidators(context.Context, ResponseValidatorObservation) error
}

func (c *IngestConsumer) clearFailedScheduleValidators(
	ctx context.Context,
	deliveries []IngestDelivery,
) {
	clearer, ok := c.conditional.(failedScheduleValidatorClearer)
	if !ok {
		return
	}
	for _, delivery := range deliveries {
		batch := delivery.Batch
		if batch.SourceURL == "" || !hasDocument(batch.Document) ||
			batch.Document.FetchedAt.IsZero() {
			continue
		}
		observation, err := responseValidatorObservation(delivery)
		if err == nil {
			err = clearer.ClearFailedScheduleValidators(ctx, observation)
		}
		if err != nil {
			slog.WarnContext(ctx, msgFailedScheduleValidatorsClearFailed,
				slog.String("sourceUrl", batch.SourceURL), slog.Any("error", err))
		}
	}
}
