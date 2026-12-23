package searchcore

import (
	"slices"
	"testing"
)

func TestFailureDiagnosticCountsSeparateAnsweredSources(t *testing.T) {
	peerLoss := func(answered bool) PartialFailure {
		return PartialFailure{Diagnostic: PartialFailureDiagnostic{
			Stage:          FailureStageRemotePeer,
			Cause:          FailureCauseDeadline,
			SourceAnswered: answered,
		}}
	}
	got := FailureDiagnosticCounts([]PartialFailure{
		peerLoss(true), peerLoss(false), peerLoss(true),
	})
	want := []FailureDiagnosticCount{
		{Stage: "remote-peer", Cause: "deadline", SourceAnswered: false, Count: 1},
		{Stage: "remote-peer", Cause: "deadline", SourceAnswered: true, Count: 2},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("diagnostic counts = %#v, want %#v", got, want)
	}
}
