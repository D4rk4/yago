package searchremote

import (
	"context"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

const selfSeedWithoutIdentityReason = "self seed has no identity"

func (s searcher) withSelfSeedSnapshot(
	ctx context.Context,
) (searcher, []searchcore.PartialFailure) {
	if s.selfSeed == nil {
		return s, nil
	}
	seed := s.selfSeed(ctx)
	if err := ctx.Err(); err != nil {
		return s, selfSeedLoss(err.Error(), searchcore.FailureCauseFor(err))
	}
	if seed.Hash == "" {
		return s, selfSeedLoss(selfSeedWithoutIdentityReason, searchcore.FailureCauseUnavailable)
	}
	s.selfSeed = func(context.Context) yagomodel.Seed {
		return seed
	}

	return s, nil
}

func selfSeedLoss(reason string, cause searchcore.FailureCause) []searchcore.PartialFailure {
	return []searchcore.PartialFailure{{
		Source: searchcore.PartialFailureSourceRemoteStage,
		Reason: reason,
		Diagnostic: searchcore.PartialFailureDiagnostic{
			Stage: searchcore.FailureStageRemoteStage,
			Cause: cause,
		},
	}}
}
