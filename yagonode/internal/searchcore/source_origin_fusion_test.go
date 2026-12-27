package searchcore

import (
	"encoding/json"
	"fmt"
	"testing"
)

func originFusionResult(t *testing.T, data string) Result {
	t.Helper()
	var result Result
	if err := json.Unmarshal([]byte(data), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestFederatedSourceOriginVotesAndPayload(t *testing.T) {
	tests := []struct {
		name        string
		origin      string
		stored      string
		live        string
		independent bool
		wantTitle   string
	}{
		{"same peer", "peer", `["hash:AAAAAAAAAAAA"]`, `["hash:AAAAAAAAAAAA"]`, false, "live"},
		{"new peer", "peer", `["hash:AAAAAAAAAAAA"]`, `["hash:BBBBBBBBBBBB"]`, true, "live"},
		{
			"all suppliers returned",
			"peer",
			`["hash:AAAAAAAAAAAA","hash:BBBBBBBBBBBB"]`,
			`["hash:BBBBBBBBBBBB","hash:AAAAAAAAAAAA"]`,
			false,
			"live",
		},
		{
			"one supplier absent",
			"peer",
			`["hash:AAAAAAAAAAAA","hash:BBBBBBBBBBBB"]`,
			`["hash:BBBBBBBBBBBB"]`,
			true,
			"live",
		},
		{"downloaded page", "page", `[]`, `["hash:AAAAAAAAAAAA"]`, true, "local"},
		{"unknown old copy", "", `[]`, `["hash:AAAAAAAAAAAA"]`, false, "local"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			local := originFusionResult(
				t,
				fmt.Sprintf(
					`{"URL":"https://shared.example/","Title":"local","Source":"local","Origin":%q,"PeerIdentities":%s}`,
					tc.origin,
					tc.stored,
				),
			)
			remote := originFusionResult(
				t,
				fmt.Sprintf(
					`{"URL":"https://shared.example/","Title":"live","Source":"remote","PeerIdentities":%s}`,
					tc.live,
				),
			)
			localList := make([]Result, 1, 50)
			localList[0] = Result{URL: "https://leader.example/", Source: SourceLocal}
			remoteList := make([]Result, 0, 50)
			for range 48 {
				localList = append(
					localList,
					Result{URL: "https://local-filler.example/", Source: SourceLocal},
				)
			}
			localList = append(localList, local)
			for range 49 {
				remoteList = append(
					remoteList,
					Result{URL: "https://remote-filler.example/", Source: SourceRemote},
				)
			}
			remoteList = append(remoteList, remote)
			for _, lists := range [][][]Result{{localList, remoteList}, {remoteList, localList}} {
				assertOriginFusionVotes(
					t,
					fuseFederatedOrigins(lists[0], lists[1], false),
					local.URL,
					tc.wantTitle,
					tc.independent,
				)
			}
		})
	}
}

func assertOriginFusionVotes(t *testing.T, fused []Result, url, title string, independent bool) {
	t.Helper()
	var shared Result
	sharedPosition, leaderPosition := -1, -1
	for position, result := range fused {
		switch result.URL {
		case url:
			shared, sharedPosition = result, position
		case "https://leader.example/":
			leaderPosition = position
		}
	}
	wantScore := ReciprocalRankContribution(50)
	wantSources := 1.0
	if independent {
		wantScore *= 2
		wantSources = 2
	}
	if shared.Score != wantScore || shared.Title != title ||
		(sharedPosition < leaderPosition) != independent {
		t.Errorf(
			"shared = %#v at %d, leader at %d, want score %v and title %q",
			shared,
			sharedPosition,
			leaderPosition,
			wantScore,
			title,
		)
	}
	if sources, known := shared.Evidence.Value(
		SignalSourceCount,
	); !known ||
		sources != wantSources {
		t.Errorf("sources = %v/%t, want %v", sources, known, wantSources)
	}
}

func TestPseudoRelevancePassDoesNotIncreaseSourceEvidence(t *testing.T) {
	row := Result{URL: "https://example.test/a", Snippet: "amber shared words", Source: SourceLocal}
	other := Result{
		URL:     "https://example.test/b",
		Snippet: "amber shared text",
		Source:  SourceLocal,
	}
	inner := &scriptedSearcher{
		responses: []Response{{Results: []Result{row, other}}, {Results: []Result{row}}},
	}
	response, err := NewPseudoRelevanceSearcher(
		inner,
	).Search(t.Context(), Request{Query: "amber", Limit: 10})
	if err != nil || inner.calls != 2 {
		t.Fatalf("response = %#v, calls = %d, error = %v", response, inner.calls, err)
	}
	if response.Results[0].Score != 2*ReciprocalRankContribution(1) {
		t.Errorf("score = %v, want the two pass contributions", response.Results[0].Score)
	}
	if sources, known := response.Results[0].Evidence.Value(
		SignalSourceCount,
	); !known ||
		sources != 1 {
		t.Errorf("source count = %v/%t, want 1", sources, known)
	}
}
