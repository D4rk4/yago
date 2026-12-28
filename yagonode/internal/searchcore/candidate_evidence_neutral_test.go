package searchcore

import (
	"reflect"
	"testing"
)

func TestLexicalRankingKeepsUnknownSignalsWithoutRequirements(t *testing.T) {
	results := []Result{
		{URL: "first", Score: 3},
		{URL: "second", Score: 2},
		{URL: "third", Score: 1},
	}
	got := rerankLexicalProximity(results, Request{})
	if !reflect.DeepEqual(urls(got), []string{"first", "second", "third"}) {
		t.Fatalf("order without requirements = %v", urls(got))
	}
	for _, result := range got {
		for _, signal := range []RankingSignal{
			SignalTermCoverage, SignalGlobalProximity, SignalOrderedProximity,
		} {
			if value, known := result.Evidence.Value(signal); known {
				t.Errorf("%s signal %s = %v, want unknown", result.URL, signal.Name(), value)
			}
		}
	}
}

func TestUnmeasuredLocalTextUsesFallbackFloorAndUnknownSignals(t *testing.T) {
	results := []Result{
		{
			URL: "anchor", DocumentID: "anchor", Source: SourceLocal, Score: 1,
			EvidenceReady: true, FieldTermPositions: bodyPositions(map[string][]int{
				"alpha": {2}, "beta": {3},
			}),
		},
		{URL: "first", DocumentID: "first", Source: SourceLocal, Score: 0.80, Title: "unrelated"},
		{
			URL:        "second",
			DocumentID: "second",
			Source:     SourceLocal,
			Score:      0.79,
			Title:      "alpha beta",
		},
		{URL: "third", DocumentID: "third", Source: SourceLocal, Score: 0.78, Title: "unrelated"},
		{URL: "fourth", DocumentID: "fourth", Source: SourceLocal, Score: 0.77, Title: "unrelated"},
	}
	got := rerankLexicalProximity(results, Request{Terms: []string{"alpha", "beta"}})
	if !reflect.DeepEqual(urls(got), []string{"anchor", "second", "first", "third", "fourth"}) {
		t.Fatalf("unmeasured order = %v", urls(got))
	}
	for _, result := range got[1:] {
		if relevance := DiversityRelevance(result); relevance < result.Score {
			t.Errorf(
				"%s fallback relevance = %v, below retrieval score %v",
				result.URL,
				relevance,
				result.Score,
			)
		}
		for _, signal := range []RankingSignal{
			SignalTermCoverage, SignalGlobalProximity, SignalOrderedProximity,
		} {
			if value, known := result.Evidence.Value(signal); known {
				t.Errorf("%s signal %s = %v, want unknown", result.URL, signal.Name(), value)
			}
		}
	}
}

func TestUnmeasuredLocalTextIsNeutralAgainstMeasuredText(t *testing.T) {
	results := []Result{
		{URL: "unknown", DocumentID: "unknown", Source: SourceLocal, Score: 1},
		{
			URL: "measured", DocumentID: "measured", Source: SourceLocal, Score: 0.99,
			EvidenceReady: true, FieldTermPositions: bodyPositions(map[string][]int{
				"alpha": {2}, "beta": {3},
			}),
		},
		{
			URL: "absent", DocumentID: "absent", Source: SourceLocal, Score: 0.98,
			EvidenceReady: true, FieldTermPositions: map[string]map[string][]int{},
		},
	}
	got := rerankLexicalProximity(results, Request{Terms: []string{"alpha", "beta"}})
	if got[0].URL != "unknown" || got[1].URL != "measured" {
		t.Fatalf("neutral order = %v", urls(got))
	}
	for _, result := range got {
		value, known := result.Evidence.Value(SignalTermCoverage)
		switch result.URL {
		case "unknown":
			if known {
				t.Errorf("unknown coverage = %v", value)
			}
		case "measured":
			if !known || value != 1 {
				t.Errorf("measured coverage = %v/%t", value, known)
			}
		case "absent":
			if !known || value != 0 {
				t.Errorf("absent coverage = %v/%t", value, known)
			}
		}
	}
}

func TestFederatedLocalPayloadKeepsOnlyItsOwnTextEvidence(t *testing.T) {
	local := Result{URL: "https://shared.example/", Source: SourceLocal, Origin: ContentOriginPage}
	remote := Result{
		URL: local.URL, Source: SourceRemote,
		Evidence: NewRankingEvidence(
			RankingSignalValue{Signal: SignalTermCoverage, Value: 1},
			RankingSignalValue{Signal: SignalGlobalProximity, Value: 0.8},
			RankingSignalValue{Signal: SignalOrderedProximity, Value: 0.7},
			RankingSignalValue{Signal: SignalUnorderedProximity, Value: 0.6},
		),
	}
	results := fuseFederatedOrigins([]Result{remote}, []Result{local}, false)
	if len(results) != 1 || results[0].Source != SourceLocal {
		t.Fatalf("results = %#v", results)
	}
	for _, signal := range []RankingSignal{
		SignalTermCoverage, SignalGlobalProximity, SignalOrderedProximity, SignalUnorderedProximity,
	} {
		if value, known := results[0].Evidence.Value(signal); known {
			t.Errorf("remote text signal %s = %v, want unknown", signal.Name(), value)
		}
	}
	if value, known := results[0].Evidence.Value(SignalSourceCount); !known || value != 2 {
		t.Errorf("source count = %v/%t", value, known)
	}
	local.Evidence = NewRankingEvidence(
		RankingSignalValue{Signal: SignalTermCoverage, Value: 0.25},
		RankingSignalValue{Signal: SignalGlobalProximity, Value: 0},
		RankingSignalValue{Signal: SignalOrderedProximity, Value: 0.4},
		RankingSignalValue{Signal: SignalUnorderedProximity, Value: 0.3},
	)
	results = fuseFederatedOrigins([]Result{remote}, []Result{local}, false)
	for signal, want := range map[RankingSignal]float64{
		SignalTermCoverage: 0.25, SignalGlobalProximity: 0,
		SignalOrderedProximity: 0.4, SignalUnorderedProximity: 0.3,
	} {
		if value, known := results[0].Evidence.Value(signal); !known || value != want {
			t.Errorf("local %s = %v/%t, want %v", signal.Name(), value, known, want)
		}
	}
}
