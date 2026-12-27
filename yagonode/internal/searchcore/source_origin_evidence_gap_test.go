package searchcore

import (
	"context"
	"encoding/json"
	"testing"
)

type originEvidenceGapSearcher struct{ result Result }

func (s originEvidenceGapSearcher) Search(context.Context, Request) (Response, error) {
	return Response{Results: []Result{s.result}}, nil
}

func TestFederatedLivePayloadDoesNotInheritCachedTextEvidence(t *testing.T) {
	local := Result{
		URL:    "https://example.test/evidence",
		Source: SourceLocal,
		Title:  "Cached title",
		Evidence: NewRankingEvidence(
			RankingSignalValue{Signal: SignalTitleScore, Value: 7},
			RankingSignalValue{Signal: SignalBodyScore, Value: 9},
		),
	}
	if err := json.Unmarshal(
		[]byte(`{"Origin":"peer","PeerIdentities":["hash:AAAAAAAAAAAA"]}`),
		&local,
	); err != nil {
		t.Fatal(err)
	}
	remote := Result{
		URL:    local.URL,
		Source: SourceRemote,
		Title:  "Live title",
		Evidence: NewRankingEvidence(
			RankingSignalValue{Signal: SignalRetrievalScore, Value: 3},
		),
	}
	if err := json.Unmarshal(
		[]byte(`{"PeerIdentities":["hash:AAAAAAAAAAAA"]}`),
		&remote,
	); err != nil {
		t.Fatal(err)
	}
	response, err := NewFederatedSearcher(
		originEvidenceGapSearcher{local},
		originEvidenceGapSearcher{remote},
	).
		Search(t.Context(), Request{Source: SourceGlobal, Limit: 10})
	if err != nil || len(response.Results) != 1 {
		t.Fatalf("response = %#v, error = %v", response, err)
	}
	result := response.Results[0]
	if result.Title != remote.Title || result.Source != SourceRemote {
		t.Errorf("selected title = %q, source = %q", result.Title, result.Source)
	}
	for _, signal := range []RankingSignal{SignalTitleScore, SignalBodyScore} {
		if value, known := result.Evidence.Value(signal); known {
			t.Errorf("cached signal %s = %v, want unknown", signal.Name(), value)
		}
	}
	for _, signal := range []RankingSignal{SignalLocalRank, SignalRemoteRank, SignalSourceCount} {
		if value, known := result.Evidence.Value(signal); !known || value != 1 {
			t.Errorf("federation signal %s = %v/%t, want 1", signal.Name(), value, known)
		}
	}
	if result.Score != ReciprocalRankContribution(1) {
		t.Errorf("score = %v, want %v", result.Score, ReciprocalRankContribution(1))
	}
}
