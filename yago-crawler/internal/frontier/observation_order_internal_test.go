package frontier

import (
	"testing"
	"time"
)

func TestClaimObservationFollowsDispatchOrder(t *testing.T) {
	for _, tc := range []struct {
		name    string
		delayed bool
	}{
		{name: "forward samples"},
		{name: "earlier sample waits before frontier lock", delayed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testClaimObservationOrder(t, tc.delayed)
		})
	}
}

func testClaimObservationOrder(t *testing.T, delayed bool) {
	t.Helper()
	crawlFrontier := NewFrontier(2, nil, WithMaxHostConcurrency(2))
	profile := internalProfile(t)
	firstRun := crawlFrontier.SeedRun(t.Context(), internalRequests(profile,
		"https://first.example/start"), []byte("first-run"), profile, nil)
	secondRun := crawlFrontier.SeedRun(t.Context(), internalRequests(profile,
		"https://second.example/start"), []byte("second-run"), profile, nil)
	if firstRun.Queued != 1 || secondRun.Queued != 1 {
		t.Fatalf("queued runs = %d, %d", firstRun.Queued, secondRun.Queued)
	}
	crawlFrontier.Pause([]byte("second-run"))
	firstSample := time.Now()
	secondSample := firstSample.Add(time.Second)
	if delayed {
		secondSample = firstSample
		firstSample = firstSample.Add(time.Second)
	}
	first, _, firstResult := crawlFrontier.claimNext(t.Context(), firstSample)
	crawlFrontier.Resume([]byte("second-run"))
	second, _, secondResult := crawlFrontier.claimNext(t.Context(), secondSample)
	if firstResult != takeClaimed || secondResult != takeClaimed {
		t.Fatalf("claim status = %v, %v", firstResult, secondResult)
	}
	defer crawlFrontier.Done(first, successfulPageOutcome())
	defer crawlFrontier.Done(second, successfulPageOutcome())
	if first.RunID != firstRun.RunID || second.RunID != secondRun.RunID {
		t.Fatalf("claim order = %s, %s; want %s, %s", first.RunID, second.RunID,
			firstRun.RunID, secondRun.RunID)
	}
	const source = "https://source.example/final"
	if !crawlFrontier.ResolveRedirect(first, source) ||
		!crawlFrontier.ResolveRedirect(second, source) {
		t.Fatal("separate runs did not admit the shared final source")
	}
	if !second.ObservedAt.After(first.ObservedAt) {
		t.Fatalf("later claim is older: first=%s second=%s; first sample=%s second sample=%s",
			first.ObservedAt.Format(time.RFC3339Nano), second.ObservedAt.Format(time.RFC3339Nano),
			firstSample.Format(time.RFC3339Nano), secondSample.Format(time.RFC3339Nano))
	}
}

func TestClaimObservationUsesTimeInsideLock(t *testing.T) {
	crawlFrontier := NewFrontier(1, nil)
	profile := internalProfile(t)
	crawlFrontier.SeedRun(t.Context(), internalRequests(profile, "https://example.org/a"),
		[]byte("claim-time"), profile, nil)
	future := time.Now().Add(time.Hour)
	job, _, result := crawlFrontier.claimNext(t.Context(), future)
	if result != takeClaimed {
		t.Fatalf("claim result = %v, want claimed", result)
	}
	defer crawlFrontier.Done(job, successfulPageOutcome())
	if !job.ObservedAt.Before(future) {
		t.Fatalf("observation time %v used the pacing sample %v", job.ObservedAt, future)
	}
}
