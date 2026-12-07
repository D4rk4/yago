package recrawlfrontier

import (
	"context"
	"fmt"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/observationorder"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func (f *Frontier) ClearFailedScheduleValidators(
	ctx context.Context,
	url string,
	observedAt time.Time,
	observationID string,
) error {
	observation := observationorder.Observation{
		ObservedAt:    observedAt,
		ObservationID: observationID,
	}
	if err := f.vault.Update(ctx, func(tx *vault.Txn) error {
		key := scheduleKey(url)
		record, found, err := f.records.Get(tx, key)
		if err != nil {
			return fmt.Errorf("read recrawl record: %w", err)
		}
		if !found || record.ValidatorBinding == nil {
			return nil
		}
		watermark := record.observation()
		if observation.Compare(watermark) < 0 {
			return nil
		}
		record.ObservedAt = watermark.ObservedAt
		record.ObservationID = watermark.ObservationID
		record.ValidatorBinding = nil
		if err := f.records.Put(tx, key, record); err != nil {
			return fmt.Errorf("write recrawl record: %w", err)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("clear failed schedule validators: %w", err)
	}
	return nil
}
