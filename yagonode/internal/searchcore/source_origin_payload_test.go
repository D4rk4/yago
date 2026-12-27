package searchcore

import (
	"encoding/json"
	"reflect"
	"testing"
)

func originPayloadResult(t *testing.T, origin, title string, source Source) Result {
	t.Helper()
	var row Result
	if err := json.Unmarshal(
		[]byte(`{"Origin":"`+origin+`","PeerIdentities":["hash:AAAAAAAAAAAA"]}`),
		&row,
	); err != nil {
		t.Fatal(err)
	}
	row.URL = "https://example.test/shared"
	row.Source = source
	row.Title = title
	row.Snippet = title + " snippet"
	row.Analyzer = title + " analyzer"
	row.EvidenceReady = true
	row.EvidenceRequirementOrdinals = []int{len(title)}
	row.QueryMatches = []QueryMatch{{Start: len(title), End: len(title) + 1}}
	row.BodyQueryMatches = []QueryMatch{{Start: len(title) + 2, End: len(title) + 3}}
	row.FieldScores = map[string]float64{"body": float64(len(title))}
	row.FieldTermPositions = map[string]map[string][]int{"body": {title: {len(title)}}}
	row.Evidence = NewRankingEvidence(
		RankingSignalValue{Signal: SignalTitleScore, Value: float64(len(title))},
	)
	return row
}

func assertOriginPayload(t *testing.T, got, want Result) {
	t.Helper()
	if got.Title != want.Title || got.Snippet != want.Snippet || got.Analyzer != want.Analyzer ||
		got.EvidenceReady != want.EvidenceReady ||
		!reflect.DeepEqual(got.EvidenceRequirementOrdinals, want.EvidenceRequirementOrdinals) ||
		!reflect.DeepEqual(got.QueryMatches, want.QueryMatches) ||
		!reflect.DeepEqual(got.BodyQueryMatches, want.BodyQueryMatches) ||
		!reflect.DeepEqual(got.FieldScores, want.FieldScores) ||
		!reflect.DeepEqual(got.FieldTermPositions, want.FieldTermPositions) {
		t.Errorf("payload = %#v, want selected payload %#v", got, want)
	}
	if value, known := got.Evidence.Value(
		SignalTitleScore,
	); !known ||
		value != float64(len(want.Title)) {
		t.Errorf("title evidence = %v/%t, want %d", value, known, len(want.Title))
	}
}

func TestFederatedOriginKeepsCompleteSelectedEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, origin          string
		wantLive, noSuppliers bool
	}{
		{"peer copy", "peer", true, false},
		{"downloaded page", "page", false, false},
		{"unknown copy", "", false, false},
		{"peer copy without suppliers", "peer", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := originPayloadResult(t, tc.origin, "local", SourceLocal)
			if tc.noSuppliers {
				if err := json.Unmarshal([]byte(`{"PeerIdentities":null}`), &local); err != nil {
					t.Fatal(err)
				}
			}
			remote := originPayloadResult(t, "", "remote payload", SourceRemote)
			response, err := NewFederatedSearcher(
				&fakeCoreSearcher{response: Response{Results: []Result{local}}},
				&fakeCoreSearcher{response: Response{Results: []Result{remote}}},
			).Search(t.Context(), Request{Source: SourceGlobal, Limit: 10})
			if err != nil || len(response.Results) != 1 {
				t.Fatalf("response = %#v, error = %v", response, err)
			}
			want := local
			if tc.wantLive {
				want = remote
			}
			for _, got := range []Result{
				response.Results[0],
				fuseFederatedOrigins([]Result{remote}, []Result{local}, false)[0],
			} {
				assertOriginPayload(t, got, want)
			}
		})
	}
}
