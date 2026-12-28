package searchlocal

import (
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

func TestLocalCandidateProximityIsUnknownUntilMeasured(t *testing.T) {
	request := searchcore.Request{Terms: []string{"alpha", "beta"}, RankingFeatures: true}
	for _, measured := range []bool{false, true} {
		result := searchindex.SearchResult{
			EvidenceReady:    measured,
			Proximity:        0.6,
			OrderedProximity: 0.4,
		}
		evidence := localRankingEvidence(request, result)
		for signal, expected := range map[searchcore.RankingSignal]float64{
			searchcore.SignalUnorderedProximity: 0.6,
			searchcore.SignalOrderedProximity:   0.4,
		} {
			value, known := evidence.Value(signal)
			if known != measured || measured && value != expected {
				t.Errorf(
					"measured=%t signal=%s value=%v known=%t",
					measured,
					signal.Name(),
					value,
					known,
				)
			}
		}
	}
}
