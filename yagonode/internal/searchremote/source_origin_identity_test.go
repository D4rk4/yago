package searchremote

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestPeerFusionRetainsEveryStableSupplier(t *testing.T) {
	order := make([]string, 0, 72)
	peers := make(map[string]yagomodel.Seed)
	rows := make(map[string][]searchcore.Result)
	for index := 0; index < 70; index++ {
		peer := yagomodel.Seed{Hash: yagomodel.Hash(fmt.Sprintf("%012d", index))}
		identity := peerRankingIdentity(peer)
		order = append(order, identity)
		peers[identity] = peer
		rows[identity] = []searchcore.Result{{URL: "https://example.test/a", Source: searchcore.SourceRemote}}
	}
	anonymous := yagomodel.Seed{}
	identity := peerRankingIdentity(anonymous)
	order = append(order, identity)
	peers[identity] = anonymous
	rows[identity] = []searchcore.Result{{URL: "https://example.test/a", Source: searchcore.SourceRemote}}
	fused, err := fusedPeerResponseResults(nil, order, rows, peers)
	if err != nil || len(fused) != 1 {
		t.Fatalf("fused = %#v, %v", fused, err)
	}
	encoded, err := json.Marshal(fused[0])
	if err != nil {
		t.Fatal(err)
	}
	var result struct{ PeerIdentities []string }
	if err := json.Unmarshal(encoded, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.PeerIdentities) != 70 {
		t.Fatalf("stable suppliers = %d, want 70", len(result.PeerIdentities))
	}
}
