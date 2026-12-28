package searchlocal

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

type deepCandidateEvidenceIndex struct {
	searchindex.SearchIndex
	searchindex.SearchEvidenceSource
	candidates []searchindex.SearchResult
}

func (i deepCandidateEvidenceIndex) Search(
	_ context.Context,
	_ searchindex.SearchRequest,
) (searchindex.SearchResultSet, error) {
	return searchindex.SearchResultSet{
		Results: append([]searchindex.SearchResult(nil), i.candidates...),
		Total:   len(i.candidates),
	}, nil
}

func TestDeepCandidateRisesWithStoredTextEvidence(t *testing.T) {
	for _, position := range []int{11, 25, 50, 100} {
		t.Run(fmt.Sprintf("position-%d", position), func(t *testing.T) {
			before, after, ready, positions := deepCandidatePosition(t, position)
			t.Logf("candidate position before=%d after=%d, evidence ready=%t", before, after, ready)
			if position <= 30 {
				if !ready || !positions || after >= before {
					t.Fatalf(
						"candidate position before=%d after=%d, evidence ready=%t, body positions=%t",
						before,
						after,
						ready,
						positions,
					)
				}
			} else if ready || positions || after != before {
				t.Fatalf(
					"unmeasured candidate position before=%d after=%d, evidence ready=%t, body positions=%t",
					before,
					after,
					ready,
					positions,
				)
			}
		})
	}
}

func deepCandidatePosition(t *testing.T, position int) (int, int, bool, bool) {
	t.Helper()
	index, err := searchindex.NewBleveMemoryIndex(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := index.Close(); err != nil {
			t.Error(err)
		}
	})

	useful := position - 1
	candidates := make([]searchindex.SearchResult, 100)
	prefix := strings.Repeat("ordinary introductory material ", 40)
	weak := prefix + "alpha " + strings.Repeat("separate ", 30) + "beta"
	for position := range candidates {
		url := fmt.Sprintf("https://example.test/entry-%02d", position)
		candidates[position] = searchindex.SearchResult{
			DocumentID: url,
			URL:        url,
			Title:      "Similar entry",
			Snippet:    "ordinary introductory material",
			Score:      1 - float64(position)/1000,
			Analyzer:   "en",
		}
		if err := index.Index(t.Context(), documentstore.Document{
			NormalizedURL: url, Title: "Similar entry", ExtractedText: weak, Language: "en",
		}); err != nil {
			t.Fatal(err)
		}
	}
	searcher := searchcore.NewLexicalEvidenceSearcher(NewSearcher(deepCandidateEvidenceIndex{
		SearchIndex: index, SearchEvidenceSource: index, candidates: candidates,
	}))
	request := searchcore.Request{
		Query: "alpha beta", Terms: []string{"alpha", "beta"}, Source: searchcore.SourceLocal,
		Limit: 100,
	}
	before, err := searcher.Search(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if err := index.Index(t.Context(), documentstore.Document{
		NormalizedURL: candidates[useful].DocumentID, Title: "Similar entry",
		ExtractedText: prefix + "alpha beta", Language: "en",
	}); err != nil {
		t.Fatal(err)
	}
	after, err := searcher.Search(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	positionOf := func(results []searchcore.Result) (int, searchcore.Result) {
		for position, result := range results {
			if result.DocumentID == candidates[useful].DocumentID {
				return position, result
			}
		}
		t.Fatal("useful candidate is missing")
		return 0, searchcore.Result{}
	}
	beforePosition, _ := positionOf(before.Results)
	afterPosition, result := positionOf(after.Results)
	return beforePosition + 1, afterPosition + 1, result.EvidenceReady,
		len(result.FieldTermPositions["body"]["alpha"]) > 0
}
