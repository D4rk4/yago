package yagonode

import (
	"slices"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func incompleteScanAsRecoveryDeadline(
	failures []searchcore.PartialFailure,
	profile recoveryStageProfile,
) []searchcore.PartialFailure {
	named := slices.Clone(failures)
	for position, failure := range named {
		if failure.Source == searchcore.PartialFailureSourceLocalSearch &&
			failure.Diagnostic.Cause == searchcore.FailureCauseDeadline {
			named[position] = recoverySearchFailure(
				searchcore.Request{}, profile, profile.timeoutFailure,
				searchcore.FailureCauseDeadline,
			).PartialFailures[0]
		}
	}

	return named
}
