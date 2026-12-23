package searchcore

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

type FailureDiagnosticCount struct {
	Stage          string `json:"stage"`
	Cause          string `json:"cause"`
	SourceAnswered bool   `json:"sourceAnswered"`
	Count          int    `json:"count"`
}

func FailureDiagnosticCounts(failures []PartialFailure) []FailureDiagnosticCount {
	counts := make(map[FailureDiagnosticCount]int)
	for _, failure := range failures {
		if failure.Source == PartialFailureSourceQueryShape {
			continue
		}
		loss := FailureDiagnosticCount{
			Stage:          failureStageLabel(failure.Diagnostic.Stage),
			Cause:          FailureCauseLabel(failure.Diagnostic.Cause),
			SourceAnswered: failure.Diagnostic.SourceAnswered,
		}
		counts[loss]++
	}
	result := make([]FailureDiagnosticCount, 0, len(counts))
	for loss, count := range counts {
		loss.Count = count
		result = append(result, loss)
	}
	slices.SortFunc(result, func(left, right FailureDiagnosticCount) int {
		return cmp.Or(
			strings.Compare(left.Stage, right.Stage),
			strings.Compare(left.Cause, right.Cause),
			strings.Compare(
				strconv.FormatBool(left.SourceAnswered),
				strconv.FormatBool(right.SourceAnswered),
			),
		)
	})

	return result
}

func failureStageLabel(stage FailureStage) string {
	switch stage {
	case FailureStageLocalSearch:
		return PartialFailureSourceLocalSearch
	case FailureStageRemoteSearch:
		return PartialFailureSourceRemoteYaCy
	case FailureStageRemotePeer:
		return "remote-peer"
	case FailureStageRemoteStage:
		return PartialFailureSourceRemoteStage
	case FailureStagePeerReputation:
		return PartialFailureSourcePeerReputation
	case FailureStageExactSearch:
		return PartialFailureSourceExactStage
	case FailureStageLocalExactSearch:
		return PartialFailureSourceLocalExactStage
	case FailureStageFuzzySearch:
		return PartialFailureSourceFuzzyStage
	case FailureStageLocalEvidence:
		return PartialFailureSourceLocalEvidence
	case FailureStageWebSearch:
		return (PartialFailure{Source: PartialFailureSourceWeb}).SourceLabel()
	default:
		return "other"
	}
}

func FailureCauseLabel(cause FailureCause) string {
	switch cause {
	case FailureCauseNoTarget:
		return "no-target"
	case FailureCauseDeadline:
		return "deadline"
	case FailureCauseCapacity:
		return "capacity"
	case FailureCauseBudget:
		return "budget"
	case FailureCauseUnavailable:
		return "unavailable"
	case FailureCauseBackend:
		return "backend"
	case FailureCauseCanceled:
		return "canceled"
	case FailureCauseUnsupported:
		return "unsupported"
	default:
		return "other"
	}
}
