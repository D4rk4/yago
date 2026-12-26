package recrawlfrontier

import (
	"context"
	"fmt"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/observationorder"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func (f *Frontier) RecordRejectedFetch(
	ctx context.Context,
	url string,
	fetchedAt time.Time,
	observation observationorder.Observation,
) error {
	if err := f.vault.Update(ctx, func(tx *vault.Txn) error {
		record, scheduled, err := f.records.Get(tx, scheduleKey(url))
		if err != nil {
			return fmt.Errorf("read recrawl record: %w", err)
		}
		if !scheduled {
			return nil
		}
		profile, known, err := f.profiles.Get(tx, vault.Key(record.ProfileHandle))
		if err != nil {
			return fmt.Errorf("read recrawl profile: %w", err)
		}
		if !known {
			return nil
		}

		return f.observeInTx(tx, fetchObservation{
			url:           url,
			profileHandle: record.ProfileHandle,
			interval:      profile.RecrawlIfOlder,
			fetchedAt:     fetchedAt,
			unchanged:     true,
			observation:   observation,
		})
	}); err != nil {
		return fmt.Errorf("record rejected fetch: %w", err)
	}

	return nil
}
