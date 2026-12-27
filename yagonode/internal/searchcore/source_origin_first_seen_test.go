package searchcore

import (
	"testing"
	"time"
)

func TestFederatedFirstSeenBoundSelectsStoredPeerCopy(t *testing.T) {
	local := Result{
		URL:            "https://example.test/amber",
		Title:          "stored title",
		Snippet:        "stored text",
		Source:         SourceGlobal,
		Origin:         ContentOriginPeer,
		PeerIdentities: []string{"hash:AAAAAAAAAAAA"},
		Evidence:       NewRankingEvidence(RankingSignalValue{Signal: SignalTitleScore, Value: 3}),
	}
	remote := Result{
		URL: local.URL, Title: "live title", Snippet: "live text",
		Source: SourceRemote, PeerIdentities: []string{"hash:AAAAAAAAAAAA"},
		Evidence: NewRankingEvidence(RankingSignalValue{Signal: SignalTitleScore, Value: 7}),
	}
	for _, tc := range []struct {
		name  string
		start time.Time
		end   time.Time
		want  Result
	}{
		{name: "unbounded", want: remote},
		{name: "start bound", start: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), want: local},
		{name: "end bound", end: time.Date(2026, 7, 31, 0, 0, 0, 0, time.UTC), want: local},
	} {
		t.Run(tc.name, func(t *testing.T) {
			searcher := NewFederatedSearcher(
				&fakeCoreSearcher{response: Response{Results: []Result{local}}},
				&fakeCoreSearcher{response: Response{Results: []Result{remote}}},
			)
			response, err := searcher.Search(t.Context(), Request{
				Source: SourceGlobal, Limit: 10, MinFirstSeen: tc.start, MaxFirstSeen: tc.end,
			})
			if err != nil || len(response.Results) != 1 {
				t.Fatalf("response = %#v, error = %v", response, err)
			}
			got := response.Results[0]
			if got.Title != tc.want.Title || got.Snippet != tc.want.Snippet ||
				got.Source != tc.want.Source {
				t.Errorf("payload = %#v, want %#v", got, tc.want)
			}
			wantEvidence, _ := tc.want.Evidence.Value(SignalTitleScore)
			if value, known := got.Evidence.Value(
				SignalTitleScore,
			); !known ||
				value != wantEvidence {
				t.Errorf("title evidence = %v/%t, want %v", value, known, wantEvidence)
			}
			if sources, known := got.Evidence.Value(SignalSourceCount); !known || sources != 1 ||
				got.Score != ReciprocalRankContribution(1) || !got.OverlappingFederatedVotes {
				t.Errorf("vote = %#v, sources = %v/%t", got, sources, known)
			}
		})
	}
}

func TestFederatedSafeSearchDistinguishesPeerCopyAndPage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		origin string
		allow  bool
	}{
		{name: "peer copy", origin: ContentOriginPeer, allow: false},
		{name: "downloaded page", origin: ContentOriginPage, allow: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := Result{
				URL: "https://example.test/amber", Source: SourceGlobal,
				Origin: tc.origin, PeerIdentities: []string{"hash:AAAAAAAAAAAA"},
			}
			remote := Result{
				URL: local.URL, Source: SourceRemote, PeerIdentities: []string{"hash:AAAAAAAAAAAA"},
			}
			request := Request{Source: SourceGlobal, Limit: 10, SafeSearch: true}
			response, err := NewFederatedSearcher(
				&fakeCoreSearcher{response: Response{Results: []Result{local}}},
				&fakeCoreSearcher{response: Response{Results: []Result{remote}}},
			).Search(t.Context(), request)
			if err != nil || len(response.Results) != 1 {
				t.Fatalf("response = %#v, error = %v", response, err)
			}
			if allowed := ResultSatisfiesSafeSearch(
				request,
				response.Results[0],
			); allowed != tc.allow {
				t.Errorf(
					"safe-search admission = %t, want %t for %#v",
					allowed,
					tc.allow,
					response.Results[0],
				)
			}
		})
	}
}
