package crawlresults

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type absorbedRevisionHistory interface {
	AbsorbedRevisions(
		context.Context,
		[]yagocrawlcontract.IngestBatch,
	) ([]*yagocrawlcontract.DocumentRevision, error)
	CompleteAbsorbed(
		context.Context,
		[]yagocrawlcontract.IngestBatch,
		[]*yagocrawlcontract.DocumentRevision,
	) error
}

func (h *URLObservationHistory) AbsorbedRevisions(
	ctx context.Context,
	batches []yagocrawlcontract.IngestBatch,
) ([]*yagocrawlcontract.DocumentRevision, error) {
	revisions := make([]*yagocrawlcontract.DocumentRevision, len(batches))
	err := h.vault.View(ctx, func(tx *vault.Txn) error {
		for index, batch := range batches {
			current, _, err := h.records.Get(tx, observationURLKey(batch.SourceURL))
			if err != nil {
				return fmt.Errorf("read URL observation %q: %w", batch.SourceURL, err)
			}
			revisions[index] = current.AbsorbedRevision
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read absorbed revisions: %w", err)
	}

	return revisions, nil
}

func (h *URLObservationHistory) CompleteAbsorbed(
	ctx context.Context,
	batches []yagocrawlcontract.IngestBatch,
	revisions []*yagocrawlcontract.DocumentRevision,
) error {
	if err := h.vault.Update(ctx, func(tx *vault.Txn) error {
		for index, batch := range batches {
			if err := h.completeOne(tx, batch, revisions[index]); err != nil {
				return err
			}
		}

		return nil
	}); err != nil {
		return fmt.Errorf("complete URL observations: %w", err)
	}

	return nil
}
