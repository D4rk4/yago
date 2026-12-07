package crawlresults

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type notModifiedObservationHistory interface {
	recordNotModifiedEvidence(context.Context, observationCandidate) error
}

func (h *URLObservationHistory) recordNotModifiedEvidence(
	ctx context.Context, candidate observationCandidate,
) error {
	h.gate.Lock()
	defer h.gate.Unlock()
	if h.fault != nil {
		return fmt.Errorf("record not-modified history: %w", h.fault)
	}
	err := h.vault.Update(ctx, func(tx *vault.Txn) error {
		current, found, err := h.records.Get(tx, observationURLKey(candidate.sourceURL))
		if err != nil {
			return fmt.Errorf("read URL observation: %w", err)
		}
		requested, requestedFound := requestedObservation(current, found)
		newerThanTarget := !found || current.RequestedOnly ||
			candidate.record.ObservedAt.After(current.ObservedAt)
		newerThanRequested := !requestedFound ||
			candidate.record.ObservedAt.After(requested.ObservedAt)
		if !newerThanTarget && !newerThanRequested {
			return nil
		}
		candidate.redirectSourceURL = ""
		candidate.targetOnly = !newerThanRequested
		candidate.requestedOnly = !newerThanTarget
		next, _, _ := mergeObservationCandidate(candidate, current, found)
		if newerThanTarget {
			next.AbsorbedRevision = current.AbsorbedRevision
		}
		if err := h.records.Put(tx, observationURLKey(candidate.sourceURL), next); err != nil {
			return fmt.Errorf("write URL observation: %w", err)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("record not-modified history: %w", err)
	}
	return nil
}
