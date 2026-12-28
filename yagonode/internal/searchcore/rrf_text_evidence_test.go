package searchcore

import "testing"

func TestReciprocalRankFusionKeepsSelectedPayloadTextEvidence(t *testing.T) {
	signals := []RankingSignal{
		SignalTermCoverage, SignalGlobalProximity, SignalOrderedProximity, SignalUnorderedProximity,
	}
	for _, signal := range signals {
		t.Run(signal.Name(), func(t *testing.T) {
			for _, test := range []struct {
				name     string
				selected RankingEvidence
				known    bool
				value    float64
			}{
				{name: "unknown"},
				{name: "known zero", selected: NewRankingEvidence(RankingSignalValue{
					Signal: signal, Value: 0,
				}), known: true},
				{name: "known positive", selected: NewRankingEvidence(RankingSignalValue{
					Signal: signal, Value: 0.25,
				}), known: true, value: 0.25},
			} {
				t.Run(test.name, func(t *testing.T) {
					selected := Result{
						URL: "https://example.test/entry", Title: "selected", Source: SourceLocal,
						Evidence: test.selected,
					}
					other := Result{
						URL: selected.URL, Title: "other", Source: SourceRemote,
						Evidence: NewRankingEvidence(
							RankingSignalValue{Signal: signal, Value: 0.9},
							RankingSignalValue{Signal: SignalPeerReputation, Value: 0.75},
						),
					}
					fused := FuseByReciprocalRank([]Result{selected}, []Result{other})
					if len(fused) != 1 || fused[0].Title != selected.Title {
						t.Fatalf("selected payload = %#v", fused)
					}
					value, known := fused[0].Evidence.Value(signal)
					if known != test.known || value != test.value {
						t.Errorf(
							"text evidence = %v/%t, want %v/%t",
							value,
							known,
							test.value,
							test.known,
						)
					}
					for nonText, want := range map[RankingSignal]float64{
						SignalSourceCount: 2, SignalPeerSupport: 1, SignalPeerReputation: 0.75,
					} {
						if value, known := fused[0].Evidence.Value(
							nonText,
						); !known ||
							value != want {
							t.Errorf("%s = %v/%t, want %v", nonText.Name(), value, known, want)
						}
					}
				})
			}
		})
	}
}
