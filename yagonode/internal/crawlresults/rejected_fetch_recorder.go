package crawlresults

import (
	"context"
	"log/slog"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/observationorder"
)

type rejectedFetchRecorder interface {
	RecordRejectedFetch(context.Context, string, time.Time, observationorder.Observation) error
}

func (c *IngestConsumer) recordRejectedFetch(ctx context.Context, delivery IngestDelivery) {
	recorder, ok := c.recorder.(rejectedFetchRecorder)
	if !ok {
		return
	}
	fetches, err := observedRecrawlFetches([]IngestDelivery{delivery})
	for _, fetch := range fetches {
		err = recorder.RecordRejectedFetch(ctx, fetch.URL, fetch.FetchedAt, fetch.Observation)
	}
	if err != nil {
		if c.observer != nil {
			c.observer.ObserveScheduleFailure()
		}
		slog.WarnContext(ctx, msgRecrawlRecordFailed,
			slog.String("sourceUrl", delivery.Batch.SourceURL), slog.Any("error", err))
	}
}
