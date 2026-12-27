package searchindex

import (
	"context"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestFilteredSearchNarrowsCandidatesBeforeTheCompleteBudget(t *testing.T) {
	documents := filterBudgetDocuments()
	index, err := NewBleveDiskIndex(
		t.Context(),
		filepath.Join(t.TempDir(), "filter.bleve"),
		newFakeDocumentDirectory(documents...),
		&fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })

	request := SearchRequest{
		Query: "shared observatory", MaxResults: 4, Language: "en", WithFacets: true,
	}
	result, _, err := index.searchCompleteHitsWithin(t.Context(), request, len(documents), 16)
	if err != nil {
		t.Fatalf("filtered search: %v", err)
	}
	assertFilterBudgetResult(t, result)
}

func TestFilteredPhraseNarrowsCandidatesBeforeTheCompleteBudget(t *testing.T) {
	documents := filterBudgetDocuments()
	index, err := NewBleveDiskIndex(
		t.Context(),
		filepath.Join(t.TempDir(), "filter-phrase.bleve"),
		newFakeDocumentDirectory(documents...),
		&fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })

	request := SearchRequest{
		Query: "shared observatory", RequiredPhrases: []string{"shared observatory"},
		MaxResults: 4, Language: "en", WithFacets: true,
	}
	result, _, err := index.searchTextConditionHitsWithin(t.Context(), request, len(documents), 16)
	if err != nil {
		t.Fatalf("filtered phrase: %v", err)
	}
	assertFilterBudgetResult(t, result)
}

func TestFilteredFacetBudgetRetainsRowsWithoutPartialCounts(t *testing.T) {
	documents := filterBudgetDocuments()
	for position := range documents {
		documents[position].Language = "en"
	}
	directory := newFakeDocumentDirectory(documents...)
	index, err := NewBleveDiskIndex(
		t.Context(), filepath.Join(t.TempDir(), "facet-budget.bleve"),
		directory, &fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	for _, phrase := range []bool{false, true} {
		t.Run(fmt.Sprintf("phrase=%t", phrase), func(t *testing.T) {
			request := SearchRequest{
				Query:      "shared observatory",
				MaxResults: 3,
				Language:   "en",
				WithFacets: true,
			}
			if phrase {
				request.RequiredPhrases = []string{"shared observatory"}
			}
			directory.loads = 0
			var result SearchResultSet
			var err error
			if phrase {
				result, _, err = index.searchTextConditionHitsWithin(
					t.Context(),
					request,
					len(documents),
					16,
				)
			} else {
				result, _, err = index.searchCompleteHitsWithin(
					t.Context(),
					request,
					len(documents),
					16,
				)
			}
			if err != nil || len(result.Results) != 3 || !result.TotalLowerBound ||
				result.Partial ||
				len(result.Facets) != 0 {
				t.Fatalf("result=%#v error=%v", result, err)
			}
			if directory.loads > request.MaxResults {
				t.Fatalf("document loads=%d, want at most %d", directory.loads, request.MaxResults)
			}
		})
	}
}

type facetPageProbe struct {
	bleveIndexContract
	calls atomic.Int64
}

func (probe *facetPageProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	if probe.calls.Add(1) > 1 {
		<-ctx.Done()
		return nil, context.Cause(ctx)
	}
	return probe.bleveIndexContract.SearchInContext(ctx, request)
}

func TestFacetDeadlineRetainsCompletedRowPage(t *testing.T) {
	documents := filterBudgetDocuments()
	for position := range documents {
		documents[position].Language = "en"
	}
	for position := 80; position < 300; position++ {
		documents = append(documents, documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://sample.invalid/%03d", position),
			Title:         "shared observatory", Language: "en",
		})
	}
	index, err := NewBleveDiskIndex(
		t.Context(), filepath.Join(t.TempDir(), "facet-page.bleve"),
		newFakeDocumentDirectory(documents...), &fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	probe := &facetPageProbe{bleveIndexContract: index.alias}
	index.alias = probe
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	result, err := index.Search(ctx, SearchRequest{
		Query: "shared observatory", MaxResults: 3, Language: "en", WithFacets: true,
	})
	if err != nil || len(result.Results) != 3 || result.Partial || !result.TotalLowerBound ||
		len(result.Facets) != 0 {
		t.Fatalf("result=%#v error=%v", result, err)
	}
	if calls := probe.calls.Load(); calls != 2 {
		t.Fatalf("search calls=%d, want two pages in one scan", calls)
	}
}

func TestFacetBudgetBeforeRowWindowIsPartial(t *testing.T) {
	documents := filterBudgetDocuments()
	for position := range documents {
		documents[position].Language = "en"
	}
	index, err := NewBleveDiskIndex(
		t.Context(), filepath.Join(t.TempDir(), "facet-short-window.bleve"),
		newFakeDocumentDirectory(documents...), &fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	result, _, err := index.searchCompleteHitsWithin(t.Context(), SearchRequest{
		Query: "shared observatory", MaxResults: 20, Language: "en", WithFacets: true,
	}, len(documents), 16)
	if err != nil || len(result.Results) != 16 || !result.Partial || !result.TotalLowerBound ||
		len(result.Facets) != 0 {
		t.Fatalf("result=%#v error=%v", result, err)
	}
}

type facetWriteProbe struct {
	bleveIndexContract
	index *BleveDiskIndex
	doc   documentstore.Document
}

func (probe *facetWriteProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	result, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return result, err
	}
	if err := probe.index.Index(ctx, probe.doc); err != nil {
		return nil, err
	}
	return result, nil
}

func TestFacetScanRetainsGroupsAfterConcurrentIndexWrite(t *testing.T) {
	documents := filterBudgetDocuments()
	for position := range documents {
		documents[position].Language = "en"
	}
	index, err := NewBleveDiskIndex(
		t.Context(), filepath.Join(t.TempDir(), "facet-write.bleve"),
		newFakeDocumentDirectory(documents...), &fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	probe := &facetWriteProbe{bleveIndexContract: index.alias, index: index, doc: documents[0]}
	probe.doc.Title = "an unrelated replacement"
	index.alias = probe
	result, err := index.Search(t.Context(), SearchRequest{
		Query: "shared observatory", MaxResults: 3, Language: "en", WithFacets: true,
	})
	if err != nil || len(result.Results) != 3 || result.Total != len(documents) ||
		result.Partial || result.TotalLowerBound || facetTermCounts(result.Facets, "language")["en"] != len(documents) {
		t.Fatalf("result=%#v error=%v", result, err)
	}
}

func TestFacetScanBatchesCandidatePresenceByPage(t *testing.T) {
	documents := filterBudgetDocuments()
	for position := range documents {
		documents[position].Language = "en"
	}
	directory := &batchPresenceDocumentDirectory{
		documents: make(map[string]documentstore.Document, len(documents)),
	}
	for _, document := range documents {
		directory.documents[documentID(document)] = document
	}
	index, err := NewBleveDiskIndex(
		t.Context(), filepath.Join(t.TempDir(), "facet-batch.bleve"),
		directory, &fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	result, err := index.Search(t.Context(), SearchRequest{
		Query:         "shared observatory",
		MaxResults:    3,
		Language:      "en",
		CandidateOnly: true,
		WithFacets:    true,
	})
	if err != nil || result.Total != len(documents) || len(result.Results) != 3 ||
		directory.batchCalls != 1 ||
		directory.individualCalls != 0 {
		t.Fatalf(
			"result=%#v error=%v batch=%d individual=%d",
			result,
			err,
			directory.batchCalls,
			directory.individualCalls,
		)
	}
}

func TestFacetCollectorOmitsOnlyOverflowedDimension(t *testing.T) {
	collector := newFacetCollector(true)
	for position := 0; position < 16384; position++ {
		collector.observe(documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://host%05d.invalid/page", position), Language: "en",
		})
	}
	if got := facetTermCounts(collector.groups(), "language")["en"]; got != 16384 {
		t.Fatalf("language count at capacity = %d, want 16384", got)
	}
	collector.observe(
		documentstore.Document{NormalizedURL: "https://overflow.invalid/page", Language: "en"},
	)
	groups := collector.groups()
	if hosts := facetTermCounts(groups, "host"); len(hosts) != 0 {
		t.Fatalf("overflowed host facet = %#v", hosts)
	}
	if got := facetTermCounts(groups, "language")["en"]; got != 16385 {
		t.Fatalf("language count after host overflow = %d, want 16385", got)
	}
}

func TestFacetCapacityReturnsExactGroupsForThreeHundredHosts(t *testing.T) {
	documents := make([]documentstore.Document, 300)
	languages := []string{"de", "en", "fr"}
	for position := range documents {
		documents[position] = documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://host%03d.invalid/page", position),
			Title:         "shared observatory",
			Language:      languages[position%len(languages)],
		}
	}
	indexes := map[string]SearchIndex{}
	memory, err := NewBleveMemoryIndex(t.Context(), &fakeStoredDocuments{documents: documents})
	if err != nil {
		t.Fatal(err)
	}
	indexes["memory"] = memory
	t.Cleanup(func() { _ = memory.Close() })
	disk, err := NewBleveDiskIndex(
		t.Context(), filepath.Join(t.TempDir(), "facet-capacity.bleve"),
		newFakeDocumentDirectory(documents...), &fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	indexes["disk"] = disk
	t.Cleanup(func() { _ = disk.Close() })
	for name, index := range indexes {
		t.Run(name, func(t *testing.T) {
			result, err := index.Search(t.Context(), SearchRequest{
				Query: "shared observatory", MaxResults: 3, WithFacets: true,
			})
			if err != nil || len(result.Results) != 3 || result.Total != len(documents) ||
				result.TotalLowerBound ||
				result.Partial {
				t.Fatalf("result=%#v error=%v", result, err)
			}
			hosts := facetTermCounts(result.Facets, "host")
			if len(hosts) != facetTermLimit {
				t.Fatalf("host facets = %#v", hosts)
			}
			for host, count := range hosts {
				if count != 1 {
					t.Fatalf("host %q count = %d, want 1", host, count)
				}
			}
			counts := facetTermCounts(result.Facets, "language")
			for _, language := range languages {
				if counts[language] != 100 {
					t.Fatalf("language facets = %#v", counts)
				}
			}
			if count := facetTermCounts(result.Facets, "protocol")["https"]; count != len(
				documents,
			) {
				t.Fatalf("protocol count = %d, want %d", count, len(documents))
			}
		})
	}
}

func filterBudgetDocuments() []documentstore.Document {
	documents := make([]documentstore.Document, 80)
	for ordinal := range documents {
		language := "de"
		if ordinal >= len(documents)-3 {
			language = "en"
		}
		documents[ordinal] = documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://sample.invalid/%03d", ordinal),
			Title:         "shared observatory",
			Language:      language,
		}
	}
	return documents
}

func assertFilterBudgetResult(t *testing.T, result SearchResultSet) {
	t.Helper()
	if result.Partial || result.TotalLowerBound || result.Total != 3 || len(result.Results) != 3 {
		t.Fatalf("filtered result = %#v, want three exact rows", result)
	}
	if got := facetTermCounts(result.Facets, "language")["en"]; got != 3 {
		t.Fatalf("language facet = %d, want 3", got)
	}
}
