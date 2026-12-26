package yagonode

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/nodeidentity"
	"github.com/D4rk4/yago/yagonode/internal/peerreputation"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchremote"
	"github.com/D4rk4/yago/yagonode/internal/urldenylist"
	"github.com/D4rk4/yago/yagoproto"
)

type searchExplanationObservationSink struct{}

func (searchExplanationObservationSink) Observe(
	context.Context,
	[]peerreputation.Observation,
) {
}

func TestDiagnosticRemoteSearchDoesNotWritePeerReputation(t *testing.T) {
	sink := searchExplanationObservationSink{}
	assembly := publicSearchAssembly{peerObservations: sink}
	serving := publicRemoteSearchConfig(assembly)
	diagnostic := publicDiagnosticRemoteSearchConfig(assembly)
	if serving.ReputationObservations == nil {
		t.Fatal("serving remote search lost reputation observations")
	}
	if diagnostic.ReputationObservations != nil {
		t.Fatal("diagnostic remote search retained reputation observations")
	}
}

func onePeerSwarm(t *testing.T) (publicSearchAssembly, *atomic.Int64) {
	t.Helper()
	fixture := &strictStockMorphologyPeer{
		testing:       t,
		firstSibling:  yagomodel.WordHash("zephyr"),
		secondSibling: yagomodel.WordHash("basalt"),
		document:      stockMorphologyHash("peer-document"),
		description:   "Zephyr basalt",
	}
	requests := &atomic.Int64{}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		fixture.writeMetadata(
			w, r.URL.Query().Get(yagoproto.FieldQuery), fixture.document.String(),
		)
	}))
	t.Cleanup(peer.Close)

	return publicSearchAssembly{
		client:   peer.Client(),
		identity: nodeidentity.Identity{NetworkName: "freeworld"},
		roster: reachableRoster{
			peers: []yagomodel.Seed{stockMorphologySeed(t, peer.URL)},
		},
	}, requests
}

func searchSwarm(
	t *testing.T,
	search searchcore.Searcher,
) []searchcore.Result {
	t.Helper()
	response, err := search.Search(t.Context(), searchcore.Request{
		Terms: []string{"zephyr", "basalt"}, Source: searchcore.SourceGlobal, Limit: 10,
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}

	return response.Results
}

func TestOnlyTheServingSwarmSearchReusesTheFirstRound(t *testing.T) {
	for name, test := range map[string]struct {
		config   func(publicSearchAssembly) searchremote.Config
		requests int64
	}{
		"serving":     {config: publicRemoteSearchConfig, requests: 1},
		"explanation": {config: publicDiagnosticRemoteSearchConfig, requests: 2},
	} {
		t.Run(name, func(t *testing.T) {
			assembly, requests := onePeerSwarm(t)
			swarm := searchremote.NewSearcher(test.config(assembly))
			for range 2 {
				if rows := searchSwarm(t, swarm); len(rows) != 1 {
					t.Fatalf("rows = %+v", rows)
				}
			}
			if requests.Load() != test.requests {
				t.Fatalf("requests = %d, want %d", requests.Load(), test.requests)
			}
		})
	}
}

func TestDeniedHostLeavesARepeatedSwarmAnswer(t *testing.T) {
	assembly, requests := onePeerSwarm(t)
	denylist := openDenylistStore(t, nil)
	assembly.denylist = denylist
	search := assemblePublicRetrievalSearcher(
		staticSearcher{}, searchremote.NewSearcher(publicRemoteSearchConfig(assembly)), assembly,
	)
	rows := searchSwarm(t, search)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	if err := denylist.Add(t.Context(), urldenylist.KindURL, rows[0].URL); err != nil {
		t.Fatalf("deny host: %v", err)
	}
	if rows = searchSwarm(t, search); len(rows) != 0 || requests.Load() != 1 {
		t.Fatalf("rows = %+v, requests = %d", rows, requests.Load())
	}
}
