package recrawlfrontier

import (
	"context"
	"fmt"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

func (f *Frontier) RecordProfileFetch(
	ctx context.Context,
	url string,
	profile yagocrawlcontract.CrawlProfile,
	fetchedAt time.Time,
	sourceModifiedAt time.Time,
) error {
	if err := f.persistMissingProfiles(
		ctx,
		[]yagocrawlcontract.CrawlProfile{profile},
	); err != nil {
		return fmt.Errorf("record profile fetch: store profile: %w", err)
	}
	if err := f.observe(ctx, fetchObservation{
		url:              url,
		profileHandle:    profile.Handle,
		interval:         profile.RecrawlIfOlder,
		fetchedAt:        fetchedAt,
		sourceModifiedAt: sourceModifiedAt,
	}); err != nil {
		return fmt.Errorf("record profile fetch: %w", err)
	}

	return nil
}

func (f *Frontier) RecordProfileFetches(
	ctx context.Context,
	urls []string,
	profiles []yagocrawlcontract.CrawlProfile,
	fetchedAt []time.Time,
	sourceModifiedAt []time.Time,
) error {
	return f.recordProfileFetches(
		ctx,
		urls,
		profiles,
		fetchBatchTimes{fetched: fetchedAt, sourceModified: sourceModifiedAt},
		false,
	)
}

func (f *Frontier) recordProfileFetches(
	ctx context.Context,
	urls []string,
	profiles []yagocrawlcontract.CrawlProfile,
	times fetchBatchTimes,
	unchanged bool,
) error {
	if len(urls) != len(profiles) ||
		len(urls) != len(times.fetched) ||
		len(urls) != len(times.sourceModified) ||
		(times.observations != nil && len(urls) != len(times.observations)) {
		return fmt.Errorf("record profile fetches: mismatched slice lengths")
	}
	if err := f.persistMissingProfiles(ctx, profiles); err != nil {
		return fmt.Errorf("record profile fetches: store profiles: %w", err)
	}
	observations := make([]fetchObservation, len(urls))
	for index, url := range urls {
		profile := profiles[index]
		observations[index] = fetchObservation{
			url:              url,
			profileHandle:    profile.Handle,
			interval:         profile.RecrawlIfOlder,
			fetchedAt:        times.fetched[index],
			sourceModifiedAt: times.sourceModified[index],
			unchanged:        unchanged,
		}
		if times.observations != nil {
			observations[index].observation = times.observations[index]
		}
	}
	if err := f.recordFetchBatch(ctx, observations, times.validators); err != nil {
		return fmt.Errorf("record profile fetches: %w", err)
	}

	return nil
}
