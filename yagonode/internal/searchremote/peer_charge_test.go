package searchremote

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/peerreputation"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

type peerChargeCase struct {
	name     string
	perPeer  time.Duration
	overall  time.Duration
	serve    func(http.ResponseWriter, *http.Request, context.CancelFunc)
	closed   bool
	cause    searchcore.FailureCause
	cooled   bool
	outcomes []peerreputation.Outcome
}

func TestPeerIsChargedOnlyWhileTheSearchIsLive(t *testing.T) {
	hang := func(_ http.ResponseWriter, r *http.Request, _ context.CancelFunc) {
		<-r.Context().Done()
	}
	for _, test := range []peerChargeCase{
		{
			name: "caller cancels during the call", perPeer: time.Minute, overall: time.Minute,
			serve: func(w http.ResponseWriter, r *http.Request, cancel context.CancelFunc) {
				cancel()
				hang(w, r, cancel)
			},
			cause: searchcore.FailureCauseCanceled,
		},
		{
			name: "search budget ends during the call", perPeer: time.Minute, overall: time.Second,
			serve: hang, cause: searchcore.FailureCauseDeadline,
		},
		{
			name: "peer exceeds its own timeout", perPeer: 200 * time.Millisecond, overall: time.Minute,
			serve: hang, cause: searchcore.FailureCauseDeadline, cooled: true,
			outcomes: []peerreputation.Outcome{peerreputation.OutcomeTimeout},
		},
		{
			name: "peer connection fails", perPeer: time.Minute, overall: time.Minute,
			serve: hang, closed: true, cause: searchcore.FailureCauseBackend, cooled: true,
			outcomes: []peerreputation.Outcome{peerreputation.OutcomeFailure},
		},
		{
			name: "peer answers with a protocol error", perPeer: time.Minute, overall: time.Minute,
			serve: func(w http.ResponseWriter, _ *http.Request, _ context.CancelFunc) {
				w.WriteHeader(http.StatusInternalServerError)
			},
			cause:    searchcore.FailureCauseBackend,
			outcomes: []peerreputation.Outcome{peerreputation.OutcomeFailure},
		},
	} {
		t.Run(test.name, func(t *testing.T) { assertPeerCharge(t, test) })
	}
}

func assertPeerCharge(t *testing.T, test peerChargeCase) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) { test.serve(w, r, cancel) },
	))
	defer server.Close()
	peer := serverSeed(t, server.URL)
	if test.closed {
		server.Close()
	}
	reachability := &recordingPeerReachability{}
	reputation := &capturedReputationObservations{}

	response, err := NewSearcher(Config{
		Peers:                  fakePeerSource{peers: []yagomodel.Seed{peer}},
		PerPeerTimeout:         test.perPeer,
		OverallTimeout:         test.overall,
		Reachability:           reachability,
		ReputationObservations: reputation,
	}).Search(ctx, searchcore.Request{Terms: []string{"term"}, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}

	assertPeerChargeFailure(t, response, peer, test.cause)
	if cooled := len(reachability.unreachable) == 1; cooled != test.cooled {
		t.Fatalf("unreachable = %v", reachability.unreachable)
	}
	var outcomes []peerreputation.Outcome
	for _, batch := range reputation.batches {
		for _, observation := range batch {
			outcomes = append(outcomes, observation.Outcome)
		}
	}
	if !slices.Equal(outcomes, test.outcomes) {
		t.Fatalf("outcomes = %v, want %v", outcomes, test.outcomes)
	}
}

func assertPeerChargeFailure(
	t *testing.T,
	response searchcore.Response,
	peer yagomodel.Seed,
	cause searchcore.FailureCause,
) {
	t.Helper()
	if len(response.PartialFailures) != 1 {
		t.Fatalf("failures = %#v", response.PartialFailures)
	}
	failure := response.PartialFailures[0]
	if failure.Source != peer.Hash.String() ||
		failure.Diagnostic != (searchcore.PartialFailureDiagnostic{
			Stage: searchcore.FailureStageRemotePeer, Cause: cause,
		}) {
		t.Fatalf("failure = %#v", failure)
	}
}

type unsignaledDeadline struct{ context.Context }

func (unsignaledDeadline) Deadline() (time.Time, bool) {
	return time.Now().Add(-time.Millisecond), true
}

func TestPeerIsNotChargedPastTheSearchDeadlineBeforeItsSignal(t *testing.T) {
	reachability := &recordingPeerReachability{}
	reputation := &capturedReputationObservations{}
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial timeout")
	})}

	response, err := NewSearcher(Config{
		Client:                 client,
		Peers:                  fakePeerSource{peers: []yagomodel.Seed{searchSeed(t, "peer")}},
		Reachability:           reachability,
		ReputationObservations: reputation,
	}).Search(unsignaledDeadline{t.Context()}, searchcore.Request{Terms: []string{"term"}, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}

	if len(reachability.unreachable) != 0 || len(reputation.batches) != 0 ||
		len(response.PartialFailures) != 1 {
		t.Fatalf(
			"unreachable = %v, failures = %#v",
			reachability.unreachable,
			response.PartialFailures,
		)
	}
}

func TestPeerIsNotChargedForABudgetOrAdmissionCut(t *testing.T) {
	peer := searchSeed(t, "peer")
	for _, cut := range []error{
		errRemoteSearchBudgetExhausted,
		errRemoteSearchDecodedBudgetExhausted,
		fmt.Errorf("%w: %w", errRemoteSearchAdmissionCanceled, context.Canceled),
	} {
		reachability := &recordingPeerReachability{}
		lifecycle := newPeerLifecycleSession(reachability)
		lifecycle.observe([]peerSearchResult{{peer: peer, err: cut}})
		lifecycle.flush(t.Context())
		reputation := &reputationSession{observations: &capturedReputationObservations{}}
		recordPeerFailure(reputation, peer, cut)

		if len(reachability.unreachable) != 0 || len(reputation.pending) != 0 {
			t.Fatalf(
				"%v: unreachable = %v, pending = %v",
				cut,
				reachability.unreachable,
				reputation.pending,
			)
		}
	}
}
