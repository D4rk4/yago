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

type observationEvidenceHistory interface {
	completeObservationEvidence(
		context.Context,
		[]observationCandidate,
		[]*yagocrawlcontract.DocumentRevision,
	) error
}

func (h *URLObservationHistory) AbsorbedRevisions(
	ctx context.Context,
	batches []yagocrawlcontract.IngestBatch,
) ([]*yagocrawlcontract.DocumentRevision, error) {
	h.gate.Lock()
	defer h.gate.Unlock()
	if h.fault != nil {
		return nil, fmt.Errorf("read absorbed revisions: %w", h.fault)
	}
	revisions := make([]*yagocrawlcontract.DocumentRevision, len(batches))
	for index, batch := range batches {
		current, _, err := h.readObservation(ctx, batch.SourceURL)
		if err != nil {
			return nil, fmt.Errorf("read absorbed revisions: %w", err)
		}
		revisions[index] = current.AbsorbedRevision
	}

	return revisions, nil
}

func (h *URLObservationHistory) CompleteAbsorbed(
	ctx context.Context,
	batches []yagocrawlcontract.IngestBatch,
	revisions []*yagocrawlcontract.DocumentRevision,
) error {
	h.gate.Lock()
	defer h.gate.Unlock()
	if h.fault != nil {
		return fmt.Errorf("complete URL observations: %w", h.fault)
	}
	if len(batches) != len(revisions) {
		return fmt.Errorf("complete URL observations: revision length does not match batch length")
	}
	candidates, err := prepareObservationCandidates(batches, revisions)
	if err != nil {
		return fmt.Errorf("complete URL observations: %w", err)
	}
	return h.completeObservationCandidates(ctx, observationCompletionCandidates(candidates))
}

func (h *URLObservationHistory) completeObservationEvidence(
	ctx context.Context,
	evidence []observationCandidate,
	revisions []*yagocrawlcontract.DocumentRevision,
) error {
	h.gate.Lock()
	defer h.gate.Unlock()
	if h.fault != nil {
		return fmt.Errorf("complete URL observations: %w", h.fault)
	}
	if len(evidence) != len(revisions) {
		return fmt.Errorf("complete URL observations: revision length does not match batch length")
	}
	candidates, err := observationCandidatesWithRevisions(evidence, revisions)
	if err != nil {
		return fmt.Errorf("complete URL observations: %w", err)
	}
	return h.completeObservationCandidates(ctx, observationCompletionCandidates(candidates))
}

func (h *URLObservationHistory) completeObservationCandidates(
	ctx context.Context,
	candidates []observationCandidate,
) error {
	attempted := false
	err := h.vault.Update(ctx, func(tx *vault.Txn) error {
		writes, err := h.observationWrites(tx, candidates)
		if err != nil {
			return err
		}
		for _, candidate := range writes {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("complete URL observations: %w", err)
			}
			attempted = true
			if err := h.records.Put(
				tx,
				observationURLKey(candidate.sourceURL),
				candidate.record,
			); err != nil {
				return fmt.Errorf("complete URL observation %q: %w", candidate.sourceURL, err)
			}
		}

		return nil
	})
	if err != nil {
		if attempted {
			h.fault = fmt.Errorf("URL observation history has an uncertain completion: %w", err)
		}
		return fmt.Errorf("complete URL observations: %w", err)
	}

	return nil
}
