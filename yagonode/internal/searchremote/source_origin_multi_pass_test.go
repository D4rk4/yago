package searchremote

import (
	"encoding/json"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestVariantPassesKeepExistingPeerEvidence(t *testing.T) {
	var row searchcore.Result
	if err := json.Unmarshal(
		[]byte(
			`{"URL":"https://example.test/a","Source":"remote","PeerIdentities":["hash:AAAAAAAAAAAA","hash:BBBBBBBBBBBB","hash:CCCCCCCCCCCC"]}`,
		),
		&row,
	); err != nil {
		t.Fatal(err)
	}
	row.Evidence = searchcore.NewRankingEvidence(
		searchcore.RankingSignalValue{Signal: searchcore.SignalPeerSupport, Value: 2.5},
		searchcore.RankingSignalValue{Signal: searchcore.SignalSourceCount, Value: 3},
	)
	fused := fuseRemoteVariantRankings([][]searchcore.Result{{row}, {row}})
	if len(fused) != 1 || fused[0].Score != 2*searchcore.ReciprocalRankContribution(1) {
		t.Fatalf("fused = %#v", fused)
	}
	for signal, want := range map[searchcore.RankingSignal]float64{
		searchcore.SignalSourceCount: 3,
		searchcore.SignalPeerSupport: 2.5,
	} {
		if value, known := fused[0].Evidence.Value(signal); !known || value != want {
			t.Errorf("%s = %v/%t, want %v", signal.Name(), value, known, want)
		}
	}
}
