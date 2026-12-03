package yagonode

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
)

type postingObservationConfirmation struct {
	history *crawlresults.URLObservationHistory
}

func (c postingObservationConfirmation) ConfirmPostingRevision(
	ctx context.Context,
	identity rwi.PostingJournalIdentity,
	fingerprint [32]byte,
) (bool, error) {
	confirmed, err := c.history.ConfirmObservation(
		ctx, identity.Source, identity.ObservedAt, identity.ObservationID, fingerprint,
	)
	if err != nil {
		return false, fmt.Errorf("confirm posting observation: %w", err)
	}
	return confirmed, nil
}
