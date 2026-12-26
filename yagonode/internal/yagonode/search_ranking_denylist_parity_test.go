package yagonode

import (
	"reflect"
	"slices"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/hostrank"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/searchsession"
	"github.com/D4rk4/yago/yagonode/internal/urldenylist"
)

func TestRankingTrainingUsesLiveDenylist(t *testing.T) {
	index, err := searchindex.NewBleveMemoryIndex(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	const denied = "https://denied.example/"
	const allowed = "https://allowed.example/"
	for _, url := range []string{denied, allowed} {
		if err := index.Index(t.Context(), documentstore.Document{
			NormalizedURL: url, Title: "alpha beta", ExtractedText: "alpha beta", Language: "en",
		}); err != nil {
			t.Fatal(err)
		}
	}
	denylist := openDenylistStore(t, nil)
	runtime := newNodeRankingRuntime(nodeParts{
		storage: nodeStorage{
			searchIndex: index,
		},
		hostRank: hostrank.NewHolder(),
		denylist: denylist,
	})
	assembly := publicSearchAssembly{denylist: denylist}
	local := newLocalRankingSearcher(index, nil, nil)
	serving := searchsession.NewStableWindow(assembleRankingStages(
		assemblePublicRetrievalSearcher(local, nil, assembly), assembly,
	))
	request := searchcore.RequestWithParsedQuery(searchcore.Request{
		Query: "alpha beta", Source: searchcore.SourceLocal, Limit: 100, RankingFeatures: true,
	})
	check := func(wantDenied bool) {
		t.Helper()
		pool, searchErr := runtime.trainer.candidates.Search(t.Context(), request)
		if searchErr != nil {
			t.Fatal(searchErr)
		}
		offlineRequest := request
		offlineRequest.Limit = searchsession.FirstWindowRetrievalDepth()
		offline := searchcore.FinalizeRanking(pool, offlineRequest)
		pageRequest := request
		pageRequest.Limit = 10
		page, pageErr := serving.Search(t.Context(), pageRequest)
		if pageErr != nil {
			t.Fatal(pageErr)
		}
		poolURLs := rankingParityURLs(pool.Results)
		offlineURLs := rankingParityURLs(offline.Results)
		servingURLs := rankingParityURLs(page.Results)
		if slices.Contains(poolURLs, denied) != wantDenied || !slices.Contains(poolURLs, allowed) {
			t.Errorf("training pool = %v, want denied=%t and allowed=true", poolURLs, wantDenied)
		}
		if slices.Contains(offlineURLs, denied) != wantDenied ||
			!slices.Contains(offlineURLs, allowed) {
			t.Errorf(
				"training first page = %v, want denied=%t and allowed=true",
				offlineURLs,
				wantDenied,
			)
		}
		if !reflect.DeepEqual(offlineURLs, servingURLs) {
			t.Errorf("training first page = %v, serving first page = %v", offlineURLs, servingURLs)
		}
	}
	check(true)
	if err := denylist.Add(t.Context(), urldenylist.KindURL, denied); err != nil {
		t.Fatal(err)
	}
	check(false)
	if removed, removeErr := denylist.Remove(
		t.Context(),
		urldenylist.KindURL,
		denied,
	); removeErr != nil ||
		!removed {
		t.Fatalf("remove denylist entry: removed=%t, error=%v", removed, removeErr)
	}
	check(true)
}
