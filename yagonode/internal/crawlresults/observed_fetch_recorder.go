package crawlresults

import (
	"context"
	"log/slog"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/observationorder"
)

type ObservedFetch struct {
	URL              string
	ProfileHandle    string
	Profile          *yagocrawlcontract.CrawlProfile
	FetchedAt        time.Time
	SourceModifiedAt time.Time
	Observation      observationorder.Observation
	Validators       ResponseValidatorObservation
}

type observedFetchRecorder interface {
	RecordObservedFetches(context.Context, []ObservedFetch, bool) error
}

func (c *IngestConsumer) recordObservedFetches(
	ctx context.Context, group []IngestDelivery, unchanged bool,
) (bool, bool) {
	recorder, ok := c.recorder.(observedFetchRecorder)
	if !ok {
		return false, false
	}
	fetches, err := observedRecrawlFetches(group)
	if err == nil && len(fetches) == 0 {
		return true, true
	}
	if err == nil {
		record := recorder.RecordObservedFetches
		if validated, ok := c.recorder.(validatedFetchRecorder); ok {
			record = validated.RecordValidatedFetches
		}
		err = record(ctx, fetches, unchanged)
		if err != nil {
			c.clearFailedScheduleValidators(ctx, group)
		}
	}
	if err != nil {
		if c.observer != nil {
			c.observer.ObserveScheduleFailure()
		}
		slog.WarnContext(ctx, msgRecrawlRecordFailed, slog.Any("error", err))
	}
	return true, err == nil
}
