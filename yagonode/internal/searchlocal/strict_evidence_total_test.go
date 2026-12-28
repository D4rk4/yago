package searchlocal

import (
	"context"
	"fmt"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

type changedPageIndex struct {
	*searchindex.BleveMemoryIndex
	current   documentstore.Document
	interrupt context.CancelFunc
}

func (index changedPageIndex) SearchEvidence(
	ctx context.Context,
	req searchindex.SearchRequest,
	results []searchindex.SearchResult,
) ([]searchindex.SearchResult, error) {
	if err := index.Index(ctx, index.current); err != nil {
		return nil, fmt.Errorf("change page: %w", err)
	}
	if index.interrupt != nil {
		index.interrupt()
	}
	proven, err := index.BleveMemoryIndex.SearchEvidence(ctx, req, results)
	if err != nil {
		return nil, fmt.Errorf("read page evidence: %w", err)
	}

	return proven, nil
}

func searchChangedPage(t *testing.T, current string, interrupted bool) searchcore.Response {
	t.Helper()
	index, err := searchindex.NewBleveMemoryIndex(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	changed := unionDocument("changed", "amber lantern", "the amber lantern is visible")
	for _, doc := range []documentstore.Document{
		changed, unionDocument("stable", "amber lantern", "the amber lantern is visible"),
	} {
		if err := index.Index(t.Context(), doc); err != nil {
			t.Fatal(err)
		}
	}
	changed.Title, changed.ExtractedText = current, current
	req, err := searchcore.ParsePublicRequest(searchcore.Request{
		Query:      `"amber lantern"`,
		Source:     searchcore.SourceLocal,
		Limit:      10,
		WithFacets: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	searched := changedPageIndex{BleveMemoryIndex: index, current: changed}
	if interrupted {
		searched.interrupt = cancel
	}
	response, err := NewSearcher(searched).Search(ctx, req)
	if err != nil {
		t.Fatal(err)
	}

	return response
}

func TestStrictTotalAndFacetsNeedCompletePageEvidence(t *testing.T) {
	const kept, lost = "the amber lantern remains visible",
		"the amber light and the lantern remain visible"
	for _, test := range []struct {
		name        string
		current     string
		interrupted bool
		total       int
		complete    bool
	}{
		{"page keeps the phrase", kept, false, 2, true},
		{"page loses the phrase", lost, false, 1, false},
		{"evidence read ends early", lost, true, 2, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := searchChangedPage(t, test.current, test.interrupted)
			if len(response.Results) != test.total || response.TotalResults != test.total ||
				response.Availability.TotalLowerBound == test.complete ||
				(len(response.Facets) > 0) != test.complete {
				t.Fatalf("rows = %d, total = %d, lower bound = %t, facets = %v",
					len(response.Results), response.TotalResults,
					response.Availability.TotalLowerBound, response.Facets)
			}
		})
	}
}
