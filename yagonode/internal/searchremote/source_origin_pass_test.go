package searchremote

import (
	"encoding/json"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestVariantPassesRetainOnePeerSupport(t *testing.T) {
	var row searchcore.Result
	if err := json.Unmarshal(
		[]byte(
			`{"URL":"https://example.test/a","Source":"remote","PeerIdentities":["hash:AAAAAAAAAAAA"]}`,
		),
		&row,
	); err != nil {
		t.Fatal(err)
	}
	row.Evidence = searchcore.NewRankingEvidence(
		searchcore.RankingSignalValue{Signal: searchcore.SignalPeerSupport, Value: 1},
		searchcore.RankingSignalValue{Signal: searchcore.SignalSourceCount, Value: 1},
	)
	fused := fuseRemoteVariantRankings([][]searchcore.Result{{row}, {row}})
	if len(fused) != 1 || fused[0].Score != 2*searchcore.ReciprocalRankContribution(1) {
		t.Fatalf("fused = %#v", fused)
	}
	for _, signal := range []searchcore.RankingSignal{searchcore.SignalSourceCount, searchcore.SignalPeerSupport} {
		if value, known := fused[0].Evidence.Value(signal); !known || value != 1 {
			t.Errorf("%s = %v/%t, want 1", signal.Name(), value, known)
		}
	}
}
