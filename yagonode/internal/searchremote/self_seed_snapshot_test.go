package searchremote

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagoproto"
)

func TestRemoteSearchReusesSelfSeedAcrossPeersAndMorphologyPasses(t *testing.T) {
	var formsMu sync.Mutex
	forms := make([]string, 0, 4)
	newPeer := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			encoded := r.URL.Query().Get(yagoproto.FieldMySeed)
			if encoded == "" {
				t.Fatal("remote request has no self seed")
			}
			formsMu.Lock()
			forms = append(forms, encoded)
			formsMu.Unlock()
			writeFixtureResponse(t, w, yagoproto.SearchResponse{}.Encode().Encode())
		}))
	}
	first := newPeer()
	defer first.Close()
	second := newPeer()
	defer second.Close()

	var resolverCalls atomic.Int32
	searcher := NewSearcher(Config{
		Client:      http.DefaultClient,
		NetworkName: "freeworld",
		Peers: fakePeerSource{peers: []yagomodel.Seed{
			serverSeed(t, first.URL),
			serverSeed(t, second.URL),
		}},
		MaxPeers:   2,
		Redundancy: 2,
		SelfSeed: func(context.Context) yagomodel.Seed {
			resolverCalls.Add(1)

			return searchSeed(t, "snapshot")
		},
		ExpandWord: func(string) []string { return []string{"examplelab", "examplelabs"} },
	})
	_, err := searcher.Search(t.Context(), searchcore.Request{
		Query: "examplelab", Terms: []string{"examplelab"},
		Source: searchcore.SourceGlobal, Limit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	formsMu.Lock()
	gotForms := slices.Clone(forms)
	formsMu.Unlock()
	if resolverCalls.Load() != 1 || len(gotForms) != 4 {
		t.Fatalf("resolver calls = %d, remote forms = %d", resolverCalls.Load(), len(gotForms))
	}
	for _, encoded := range gotForms[1:] {
		if encoded != gotForms[0] {
			t.Fatalf("self seed forms = %q", gotForms)
		}
	}
}
