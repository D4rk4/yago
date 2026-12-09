package frontiercheckpoint

import (
	"context"
	"errors"
	"fmt"
)

func (checkpoint *FrontierCheckpoint) DiscardPendingPagesBeyondDepth(
	ctx context.Context,
	provenance []byte,
	maximumDepth int,
) (uint64, error) {
	if maximumDepth < 0 {
		return 0, fmt.Errorf("maximum pending page depth must not be negative")
	}
	prefix, err := provenancePrefix(provenance)
	if err != nil {
		return 0, err
	}
	discard := pendingPageDepthDiscard{
		provenance:   provenance,
		prefix:       prefix,
		maximumDepth: maximumDepth,
	}
	discarded := uint64(0)
	for {
		err := checkpoint.discardPendingPageDepthScan(ctx, &discard)
		discarded += discard.discarded
		if err != nil || discard.complete {
			return discarded, err
		}
	}
}

func (checkpoint *FrontierCheckpoint) discardPendingPageDepthScan(
	ctx context.Context,
	discard *pendingPageDepthDiscard,
) error {
	discard.discarded = 0
	err := checkpoint.boundedWriteTransaction(ctx, discard.apply)
	if errors.Is(err, errPendingPageDepthUnchanged) {
		return nil
	}
	return err
}
