package crawlresults

import (
	"context"
	"log/slog"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/observationorder"
)

type unchangedProfileFetchBatchRecorder interface {
	unchangedFetchBatchRecorder
	RecordUnchangedProfileFetches(
		context.Context,
		[]string,
		[]yagocrawlcontract.CrawlProfile,
		[]time.Time,
		[]time.Time,
	) error
}

type unchangedFetchBatchRecorder interface {
	RecordUnchangedFetches(context.Context, []string, []string, []time.Time, []time.Time) error
}

type recrawlFetches struct {
	urls     []string
	handles  []string
	profiles []yagocrawlcontract.CrawlProfile
	fetched  []time.Time
	modified []time.Time
}

func observedRecrawlFetches(group []IngestDelivery) ([]ObservedFetch, error) {
	fetches := make([]ObservedFetch, 0, len(group))
	for _, delivery := range group {
		batch := delivery.Batch
		if !recrawlSchedulable(batch) {
			continue
		}
		validators, err := responseValidatorObservation(delivery)
		if err != nil {
			return nil, err
		}
		fetch := ObservedFetch{
			URL: recrawlScheduleURL(batch), ProfileHandle: batch.ProfileHandle,
			FetchedAt: batch.Document.FetchedAt, SourceModifiedAt: batch.SourceModifiedAt,
			Observation: observationorder.Observation{
				ObservedAt: validators.ObservedAt, ObservationID: validators.ObservationID,
			},
			Validators: validators,
		}
		if delivery.CrawlProfile != nil && delivery.CrawlProfile.Handle == batch.ProfileHandle {
			fetch.Profile = delivery.CrawlProfile
		}
		fetches = append(fetches, fetch)
	}
	return fetches, nil
}

func collectRecrawlFetches(group []IngestDelivery) recrawlFetches {
	fetches := recrawlFetches{
		urls:     make([]string, 0, len(group)),
		handles:  make([]string, 0, len(group)),
		profiles: make([]yagocrawlcontract.CrawlProfile, 0, len(group)),
		fetched:  make([]time.Time, 0, len(group)),
		modified: make([]time.Time, 0, len(group)),
	}
	for _, delivery := range group {
		batch := delivery.Batch
		if !recrawlSchedulable(batch) {
			continue
		}
		fetches.urls = append(fetches.urls, recrawlScheduleURL(batch))
		fetches.handles = append(fetches.handles, batch.ProfileHandle)
		fetches.fetched = append(fetches.fetched, batch.Document.FetchedAt)
		fetches.modified = append(fetches.modified, batch.SourceModifiedAt)
		if delivery.CrawlProfile != nil && delivery.CrawlProfile.Handle == batch.ProfileHandle {
			fetches.profiles = append(fetches.profiles, *delivery.CrawlProfile)
		}
	}
	return fetches
}

func (c *IngestConsumer) recordUnchangedFetchGroup(
	ctx context.Context, group []IngestDelivery,
) []IngestDelivery {
	unchanged := make([]IngestDelivery, 0, len(group))
	recorded := make([]IngestDelivery, 0, len(group))
	for _, delivery := range group {
		if redirectObservationURL(delivery.Batch) != "" {
			if c.recordFetch(ctx, delivery) {
				recorded = append(recorded, delivery)
			}
			continue
		}
		unchanged = append(unchanged, delivery)
	}
	if handled, success := c.recordObservedFetches(ctx, unchanged, true); handled {
		if success {
			recorded = append(recorded, unchanged...)
		}
		return recorded
	}
	profileRecorder, profiled := c.recorder.(unchangedProfileFetchBatchRecorder)
	recorder, batched := c.recorder.(unchangedFetchBatchRecorder)
	if !batched {
		return append(recorded, c.recordFetchGroup(ctx, unchanged)...)
	}
	fetches := collectRecrawlFetches(unchanged)
	if len(fetches.urls) == 0 {
		return append(recorded, unchanged...)
	}
	var err error
	switch {
	case profiled && len(fetches.profiles) == len(fetches.urls):
		err = profileRecorder.RecordUnchangedProfileFetches(
			ctx, fetches.urls, fetches.profiles, fetches.fetched, fetches.modified,
		)
	default:
		err = recorder.RecordUnchangedFetches(
			ctx, fetches.urls, fetches.handles, fetches.fetched, fetches.modified,
		)
	}
	if err != nil {
		slog.WarnContext(ctx, msgRecrawlRecordFailed, slog.Any("error", err))
		c.clearFailedScheduleValidators(ctx, unchanged)
		return recorded
	}
	return append(recorded, unchanged...)
}
