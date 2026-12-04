package crawlresults

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func (h *URLObservationHistory) ConfirmObservation(
	ctx context.Context,
	source [32]byte,
	observedAt time.Time,
	observationID string,
	fingerprint [32]byte,
) (bool, error) {
	h.gate.Lock()
	defer h.gate.Unlock()
	if h.fault != nil {
		return false, fmt.Errorf("confirm URL observation: %w", h.fault)
	}
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("confirm URL observation: %w", err)
	}
	if observationID == "" || !utf8.ValidString(observationID) {
		return false, fmt.Errorf("confirm URL observation: invalid observation identity")
	}
	if _, err := observedAt.MarshalJSON(); err != nil {
		return false, fmt.Errorf("confirm URL observation: invalid observation time: %w", err)
	}
	candidate := urlObservationRecord{
		ObservedAt: observedAt, ObservationID: observationID,
		Fingerprint: hex.EncodeToString(fingerprint[:]),
	}
	var current urlObservationRecord
	var found bool
	err := h.vault.View(ctx, func(tx *vault.Txn) error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("read URL observation: %w", err)
		}
		var readErr error
		current, found, readErr = h.records.Get(tx, vault.Key(source[:]))
		if readErr != nil {
			return fmt.Errorf("read URL observation: %w", readErr)
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("confirm URL observation: %w", err)
	}
	if !found || current.RequestedOnly {
		return false, nil
	}
	return confirmTargetObservation(candidate, current)
}

func confirmTargetObservation(candidate, current urlObservationRecord) (bool, error) {
	if current.ObservationID == "" || !utf8.ValidString(current.ObservationID) {
		return false, fmt.Errorf("confirm URL observation: %w", errObservationEvidenceMalformed)
	}
	comparison := compareObservations(candidate, current)
	if err := compareObservationEvidence(current, current); err != nil {
		if !errors.Is(err, errObservationEvidenceLegacy) || comparison == 0 {
			return false, fmt.Errorf("confirm URL observation: %w", err)
		}
	}
	if comparison > 0 {
		return false, nil
	}
	if comparison < 0 {
		return true, nil
	}
	if err := compareObservationEvidence(candidate, current); err != nil {
		return false, fmt.Errorf("confirm URL observation: %w", err)
	}
	return true, nil
}
