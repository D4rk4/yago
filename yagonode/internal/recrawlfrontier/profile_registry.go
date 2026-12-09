package recrawlfrontier

import (
	"context"
	"fmt"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

// RecordProfile stores a crawl profile by its handle, together with the priority
// of the order that dispatched it, so that when one of its pages later reports a
// fetch the recrawl interval is known, and so the sweeper can rebuild a faithful
// crawl order for a due URL. Re-recording the same handle overwrites, keeping a
// profile's evolving fields current.
func (f *Frontier) RecordProfile(
	ctx context.Context,
	profile yagocrawlcontract.CrawlProfile,
	priority yagocrawlcontract.CrawlOrderPriority,
) error {
	if profile.Handle == "" {
		return fmt.Errorf("record recrawl profile: empty handle")
	}
	record := profileRecord{CrawlProfile: profile, Priority: priority}
	if err := f.vault.Update(ctx, func(tx *vault.Txn) error {
		if err := f.profiles.Put(tx, vault.Key(profile.Handle), record); err != nil {
			return fmt.Errorf("write recrawl profile: %w", err)
		}

		return nil
	}); err != nil {
		return fmt.Errorf("record recrawl profile: %w", err)
	}

	return nil
}

// ProfileByHandle returns the crawl profile recorded for handle, if any.
func (f *Frontier) ProfileByHandle(
	ctx context.Context,
	handle string,
) (yagocrawlcontract.CrawlProfile, bool, error) {
	record, found, err := f.profileRecordByHandle(ctx, handle)

	return record.CrawlProfile, found, err
}

// DispatchByHandle returns the crawl profile recorded for handle and the priority
// it was dispatched under. The sweeper uses it to turn a due URL back into the
// order that first crawled it, priority included.
func (f *Frontier) DispatchByHandle(
	ctx context.Context,
	handle string,
) (yagocrawlcontract.CrawlProfile, yagocrawlcontract.CrawlOrderPriority, bool, error) {
	record, found, err := f.profileRecordByHandle(ctx, handle)

	return record.CrawlProfile, record.Priority, found, err
}

func (f *Frontier) profileRecordByHandle(
	ctx context.Context,
	handle string,
) (profileRecord, bool, error) {
	var (
		record profileRecord
		found  bool
	)
	if err := f.vault.View(ctx, func(tx *vault.Txn) error {
		var err error
		record, found, err = f.profiles.Get(tx, vault.Key(handle))
		if err != nil {
			return fmt.Errorf("read recrawl profile: %w", err)
		}

		return nil
	}); err != nil {
		return profileRecord{}, false, fmt.Errorf("profile by handle: %w", err)
	}

	return record, found, nil
}

// OwnsProfile reports whether a crawl profile with the given handle has been
// recorded — that is, whether the node dispatched a crawl under it — so ingest
// batches for a handle the node never dispatched can be rejected as unsolicited.
func (f *Frontier) OwnsProfile(ctx context.Context, handle string) (bool, error) {
	_, found, err := f.ProfileByHandle(ctx, handle)
	if err != nil {
		return false, fmt.Errorf("owns profile: %w", err)
	}

	return found, nil
}

// RecordFetch schedules url for recrawl from the profile recorded for
// profileHandle: it becomes due at fetchedAt plus that profile's RecrawlIfOlder.
// If no profile is known for the handle, or the profile never recrawls, the fetch
// is not scheduled — recording profiles at dispatch is what makes handles known.
func (f *Frontier) RecordFetch(
	ctx context.Context,
	url, profileHandle string,
	fetchedAt time.Time,
) error {
	return f.RecordFetchWithSourceModified(
		ctx,
		url,
		profileHandle,
		fetchedAt,
		time.Time{},
	)
}

func (f *Frontier) RecordFetchWithSourceModified(
	ctx context.Context,
	url, profileHandle string,
	fetchedAt, sourceModifiedAt time.Time,
) error {
	profile, found, err := f.ProfileByHandle(ctx, profileHandle)
	if err != nil {
		return fmt.Errorf("record fetch: %w", err)
	}
	if !found {
		return nil
	}
	if err := f.observe(ctx, fetchObservation{
		url:              url,
		profileHandle:    profileHandle,
		interval:         profile.RecrawlIfOlder,
		fetchedAt:        fetchedAt,
		sourceModifiedAt: sourceModifiedAt,
	}); err != nil {
		return fmt.Errorf("record fetch: %w", err)
	}

	return nil
}

func (f *Frontier) ScheduleAtIfAbsent(
	ctx context.Context,
	url, profileHandle string,
	nextDueAt time.Time,
	retryInterval time.Duration,
) (bool, error) {
	if url == "" || profileHandle == "" || nextDueAt.IsZero() || retryInterval <= 0 {
		return false, fmt.Errorf("schedule imported recrawl: invalid schedule")
	}
	if _, found, err := f.ProfileByHandle(ctx, profileHandle); err != nil {
		return false, fmt.Errorf("schedule imported recrawl: %w", err)
	} else if !found {
		return false, fmt.Errorf("schedule imported recrawl: unknown profile")
	}
	hash, _ := yagomodel.HashURL(url)
	key := vault.Key(string(hash))
	created := false
	err := f.vault.Update(ctx, func(tx *vault.Txn) error {
		if _, found, err := f.records.Get(tx, key); err != nil {
			return fmt.Errorf("read existing imported schedule: %w", err)
		} else if found {
			return nil
		}
		if err := f.schedule(tx, key, scheduleRecord{
			URL:           url,
			ProfileHandle: profileHandle,
			Interval:      retryInterval,
			NextDueAt:     nextDueAt.UTC(),
		}); err != nil {
			return err
		}
		created = true

		return nil
	})
	if err != nil {
		return false, fmt.Errorf("schedule imported recrawl: %w", err)
	}

	return created, nil
}

// RecordFetches schedules a whole ingest micro-batch of fetches in one
// transaction: each distinct profile resolves once, fetches for unknown
// handles are skipped like RecordFetch, and every surviving observation
// commits together — one fsync per touched shard instead of one per page
// (IO-AGG-01). The three slices run in parallel; their lengths must match.
func (f *Frontier) RecordFetches(
	ctx context.Context,
	urls, profileHandles []string,
	fetchedAt []time.Time,
) error {
	return f.RecordFetchesWithSourceModified(
		ctx,
		urls,
		profileHandles,
		fetchedAt,
		nil,
	)
}

func (f *Frontier) RecordFetchesWithSourceModified(
	ctx context.Context,
	urls, profileHandles []string,
	fetchedAt, sourceModifiedAt []time.Time,
) error {
	return f.recordFetchesWithSourceModified(
		ctx,
		urls,
		profileHandles,
		fetchBatchTimes{fetched: fetchedAt, sourceModified: sourceModifiedAt},
		false,
	)
}

func (f *Frontier) recordFetchesWithSourceModified(
	ctx context.Context,
	urls, profileHandles []string,
	times fetchBatchTimes,
	unchanged bool,
) error {
	if err := validateFetchBatchLengths(
		urls,
		profileHandles,
		times.fetched,
		times.sourceModified,
	); err != nil {
		return err
	}
	if times.observations != nil && len(urls) != len(times.observations) {
		return fmt.Errorf("record fetches: mismatched observation length")
	}
	profiles, err := f.fetchBatchProfiles(ctx, profileHandles)
	if err != nil {
		return err
	}
	observations := fetchBatchObservations(urls, profileHandles, times, profiles)
	for index := range observations {
		observations[index].unchanged = unchanged
	}
	if err := f.recordFetchBatch(ctx, observations); err != nil {
		return fmt.Errorf("record fetches: %w", err)
	}

	return nil
}
