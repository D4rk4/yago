package searchremote

import (
	"slices"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestPeerExclusionHashesKeepJoinedTokensWhole(t *testing.T) {
	for _, token := range []string{"real-time", "node.js", "1.2.3"} {
		t.Run(token, func(t *testing.T) {
			request := searchcore.RequestWithParsedQuery(
				searchcore.Request{Query: "amber -" + token + " -obsolete", Limit: 10},
			)
			wire := remoteSearchRequest(request, "freeworld", time.Second)
			want := []yagomodel.Hash{yagomodel.WordHash("obsolete")}
			if !slices.Equal(wire.Exclude, want) {
				t.Fatalf("peer exclusion hashes = %v, want %v", wire.Exclude, want)
			}
		})
	}
}
