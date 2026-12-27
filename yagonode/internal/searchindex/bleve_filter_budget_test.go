package searchindex

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search"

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

func TestFilteredSearchBudgetStopsAtCompletedRows(t *testing.T) {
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
	for _, facets := range []bool{false, true} {
		for _, phrase := range []bool{false, true} {
			t.Run(fmt.Sprintf("facets=%t/phrase=%t", facets, phrase), func(t *testing.T) {
				request := SearchRequest{
					Query: "shared observatory", MaxResults: 3, Language: "en", WithFacets: facets,
				}
				if phrase {
					request.RequiredPhrases = []string{"shared observatory"}
				}
				assertFilterRowBudget(t, index, directory, len(documents), request)
			})
		}
	}
}

func assertFilterRowBudget(
	t *testing.T,
	index *BleveDiskIndex,
	directory *fakeDocumentDirectory,
	documents int,
	request SearchRequest,
) {
	t.Helper()
	directory.loads = 0
	var result SearchResultSet
	var err error
	if len(request.RequiredPhrases) > 0 {
		result, _, err = index.searchTextConditionHitsWithin(t.Context(), request, documents, 16)
	} else {
		result, _, err = index.searchCompleteHitsWithin(t.Context(), request, documents, 16)
	}
	if err != nil || len(result.Results) != 3 || !result.TotalLowerBound || result.Partial ||
		len(result.Facets) != 0 {
		t.Fatalf("result=%#v error=%v", result, err)
	}
	if directory.loads != request.MaxResults {
		t.Fatalf("document loads=%d, want %d", directory.loads, request.MaxResults)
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
		return nil, fmt.Errorf("search context: %w", context.Cause(ctx))
	}
	result, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return result, fmt.Errorf("search page: %w", err)
	}
	return result, nil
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
		return result, fmt.Errorf("search probe: %w", err)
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

type facetReorderProbe struct {
	bleveIndexContract
	index     *BleveDiskIndex
	directory *fakeDocumentDirectory
	pages     [][]string
	changed   bool
}

func (probe *facetReorderProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	result, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return result, fmt.Errorf("search probe: %w", err)
	}
	ids := make([]string, len(result.Hits))
	for position, hit := range result.Hits {
		ids[position] = hit.ID
	}
	probe.pages = append(probe.pages, ids)
	if probe.changed || len(ids) == 0 {
		return result, nil
	}
	probe.changed = true
	revision := probe.directory.documents[ids[0]]
	revision.Title = "other"
	revision.ExtractedText = "amber lantern"
	probe.directory.documents[ids[0]] = revision
	if err := probe.index.Index(ctx, revision); err != nil {
		return nil, err
	}
	added := documentstore.Document{
		NormalizedURL: "https://sample.invalid/new",
		Title:         "amber lantern",
		ExtractedText: "amber lantern",
		Language:      "en",
		ContentType:   "text/html",
		Metadata:      map[string]string{"author": "other-author"},
	}
	probe.directory.documents[documentID(added)] = added
	if err := probe.index.Index(ctx, added); err != nil {
		return nil, err
	}
	return result, nil
}

func facetReorderDocuments() []documentstore.Document {
	documents := make([]documentstore.Document, 300)
	for position := range documents {
		documents[position] = documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://sample.invalid/%03d", position),
			Title:         "amber lantern",
			ExtractedText: "amber lantern",
			Language:      "en",
			ContentType:   "text/html",
			Metadata:      map[string]string{"author": "other-author"},
		}
	}
	documents[157].Metadata = map[string]string{"author": "duplicate-author"}
	return documents
}

func facetReorderIndex(t *testing.T) (*BleveDiskIndex, *facetReorderProbe) {
	t.Helper()
	documents := facetReorderDocuments()
	directory := newFakeDocumentDirectory(documents...)
	index, err := NewBleveDiskIndex(
		t.Context(), filepath.Join(t.TempDir(), "facet-reorder.bleve"),
		directory, &fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	probe := &facetReorderProbe{
		bleveIndexContract: index.alias,
		index:              index,
		directory:          directory,
	}
	return index, probe
}

func TestFacetScanCountsReorderedDocumentOnce(t *testing.T) {
	index, probe := facetReorderIndex(t)
	request := SearchRequest{Query: "amber lantern", MaxResults: 3, WithFacets: true}
	control, err := index.Search(t.Context(), request)
	if err != nil || control.Total != 300 || control.TotalLowerBound || control.Partial ||
		facetTermCounts(control.Facets, "author")["duplicate-author"] != 1 {
		t.Fatalf("unchanged result=%#v error=%v", control, err)
	}
	index.alias = probe
	result, err := index.Search(t.Context(), request)
	if !probe.changed || len(probe.pages) < 2 {
		t.Fatalf(
			"interleaving did not reach later pages: changed=%t pages=%d",
			probe.changed,
			len(probe.pages),
		)
	}
	if err != nil || result.Partial || result.TotalLowerBound || result.Total != 301 {
		t.Fatalf(
			"total=%d lower=%t partial=%t error=%v",
			result.Total,
			result.TotalLowerBound,
			result.Partial,
			err,
		)
	}
	if authors := facetTermCounts(result.Facets, "author"); authors["duplicate-author"] != 1 ||
		authors["other-author"] != 300 {
		t.Fatalf("author facets=%v, want one unique author and 300 other authors", authors)
	}
}

func TestFacetScanDoesNotReturnReorderedRowsTwice(t *testing.T) {
	index, probe := facetReorderIndex(t)
	index.alias = probe
	result, err := index.Search(t.Context(), SearchRequest{
		Query: "amber lantern", MaxResults: 275, WithFacets: true,
	})
	if err != nil || !probe.changed || len(probe.pages) < 2 {
		t.Fatalf("search error=%v changed=%t pages=%d", err, probe.changed, len(probe.pages))
	}
	seen := make(map[string]bool, len(result.Results))
	for _, row := range result.Results {
		if seen[row.DocumentID] {
			t.Fatalf("document %q was returned twice", row.DocumentID)
		}
		seen[row.DocumentID] = true
	}
	if len(result.Results) != 275 {
		t.Fatalf("rows=%d, want 275", len(result.Results))
	}
}

func TestTextConditionLookaheadDoesNotCountReorderedRowsTwice(t *testing.T) {
	index, probe := facetReorderIndex(t)
	request := SearchRequest{
		Query: "amber lantern", RequiredPhrases: []string{"amber lantern"}, MaxResults: 300,
	}
	control, err := index.Search(t.Context(), request)
	if err != nil || len(control.Results) != 300 || control.Total != 300 ||
		control.TotalLowerBound || control.Partial {
		t.Fatalf("unchanged result=%#v error=%v", control, err)
	}
	index.alias = probe
	result, err := index.Search(t.Context(), request)
	if err != nil || !probe.changed || len(probe.pages) < 2 || result.Partial {
		t.Fatalf(
			"changed=%t pages=%d partial=%t error=%v",
			probe.changed,
			len(probe.pages),
			result.Partial,
			err,
		)
	}
	seen := make(map[string]bool, len(result.Results))
	for _, row := range result.Results {
		if seen[row.DocumentID] {
			t.Fatalf("document %q was returned twice", row.DocumentID)
		}
		seen[row.DocumentID] = true
	}
	if result.Total != len(result.Results) || result.Total > 301 {
		t.Fatalf(
			"rows=%d total=%d lower=%t",
			len(result.Results),
			result.Total,
			result.TotalLowerBound,
		)
	}
}

type facetCountInsertProbe struct {
	bleveIndexContract
	index     *BleveDiskIndex
	directory *fakeDocumentDirectory
	document  documentstore.Document
	inserted  bool
}

func (probe *facetCountInsertProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	result, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return result, fmt.Errorf("search page: %w", err)
	}
	if request.Score != bleve.ScoreNone || probe.inserted {
		return result, nil
	}
	probe.inserted = true
	probe.directory.documents[documentID(probe.document)] = probe.document
	if err := probe.index.Index(ctx, probe.document); err != nil {
		return nil, err
	}
	return result, nil
}

func TestFacetCountHandlesInsertionsAroundCursor(t *testing.T) {
	for _, example := range []struct {
		name       string
		url        string
		wantTotal  int
		wantAuthor int
	}{
		{name: "before", url: "https://sample.invalid/000-new", wantTotal: 300},
		{name: "after", url: "https://sample.invalid/999-new", wantTotal: 301, wantAuthor: 1},
	} {
		t.Run(example.name, func(t *testing.T) {
			index, original := facetReorderIndex(t)
			probe := &facetCountInsertProbe{
				bleveIndexContract: index.alias,
				index:              index,
				directory:          original.directory,
				document: documentstore.Document{
					NormalizedURL: example.url,
					Title:         "amber lantern",
					Language:      "en",
					Metadata:      map[string]string{"author": "new-author"},
				},
			}
			index.alias = probe
			result, err := index.Search(t.Context(), SearchRequest{
				Query: "amber lantern", MaxResults: 3, WithFacets: true,
			})
			if err != nil || !probe.inserted || result.Total != example.wantTotal ||
				result.Partial || result.TotalLowerBound ||
				facetTermCounts(result.Facets, "author")["new-author"] != example.wantAuthor ||
				facetTermCounts(result.Facets, "author")["duplicate-author"] != 1 {
				t.Fatalf("result=%#v inserted=%t error=%v", result, probe.inserted, err)
			}
		})
	}
}

type facetCountDeleteProbe struct {
	bleveIndexContract
	index   *BleveDiskIndex
	deleted int
}

func (probe *facetCountDeleteProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	result, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return result, fmt.Errorf("search page: %w", err)
	}
	if request.Score != bleve.ScoreNone || probe.deleted != 0 {
		return result, nil
	}
	for _, hit := range result.Hits[:200] {
		if err := probe.index.Delete(ctx, hit.ID); err != nil {
			return nil, err
		}
		probe.deleted++
	}
	return result, nil
}

type facetCountBudgetChangeProbe struct {
	bleveIndexContract
	index     *BleveDiskIndex
	directory *fakeDocumentDirectory
	inserted  bool
}

func (probe *facetCountBudgetChangeProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	result, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return result, fmt.Errorf("search page: %w", err)
	}
	if request.Score == bleve.ScoreNone || probe.inserted {
		return result, nil
	}
	probe.inserted = true
	document := documentstore.Document{
		NormalizedURL: "https://sample.invalid/999-new", Title: "amber lantern", Language: "en",
	}
	probe.directory.documents[documentID(document)] = document
	if err := probe.index.Index(ctx, document); err != nil {
		return nil, err
	}
	return result, nil
}

func TestFacetCountRetainsRowsWhenRawTotalExceedsBudget(t *testing.T) {
	index, original := facetReorderIndex(t)
	request := SearchRequest{Query: "amber lantern", MaxResults: 3, WithFacets: true}
	control, _, err := index.searchCompleteHitsWithin(t.Context(), request, 300, 301)
	if err != nil || control.Total != 300 || control.TotalLowerBound || control.Partial {
		t.Fatalf("unchanged result=%#v error=%v", control, err)
	}
	probe := &facetCountBudgetChangeProbe{
		bleveIndexContract: index.alias, index: index, directory: original.directory,
	}
	index.alias = probe
	result, _, err := index.searchCompleteHitsWithin(t.Context(), request, 300, 300)
	if err != nil || !probe.inserted || len(result.Results) != 3 || !result.TotalLowerBound ||
		result.Partial || len(result.Facets) != 0 {
		t.Fatalf("result=%#v inserted=%t error=%v", result, probe.inserted, err)
	}
}

type facetCountBalancedWriteProbe struct {
	bleveIndexContract
	index     *BleveDiskIndex
	directory *fakeDocumentDirectory
	changed   bool
}

func (probe *facetCountBalancedWriteProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	result, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return result, fmt.Errorf("search page: %w", err)
	}
	if request.Score != bleve.ScoreNone || probe.changed {
		return result, nil
	}
	probe.changed = true
	if err := probe.index.Delete(ctx, result.Hits[0].ID); err != nil {
		return nil, err
	}
	document := documentstore.Document{
		NormalizedURL: "https://sample.invalid/999-new",
		Title:         "amber lantern",
		Language:      "en",
		Metadata:      map[string]string{"author": "new-author"},
	}
	probe.directory.documents[documentID(document)] = document
	if err := probe.index.Index(ctx, document); err != nil {
		return nil, err
	}
	return result, nil
}

func TestFacetCountDoesNotClaimCompletionAtBudgetAfterBalancedWrites(t *testing.T) {
	index, original := facetReorderIndex(t)
	request := SearchRequest{Query: "amber lantern", MaxResults: 3, WithFacets: true}
	control, _, err := index.searchCompleteHitsWithin(t.Context(), request, 300, 301)
	if err != nil || control.Total != 300 || control.TotalLowerBound || control.Partial ||
		facetTermCounts(control.Facets, "author")["duplicate-author"] != 1 {
		t.Fatalf("unchanged result=%#v error=%v", control, err)
	}
	probe := &facetCountBalancedWriteProbe{
		bleveIndexContract: index.alias, index: index, directory: original.directory,
	}
	index.alias = probe
	result, _, err := index.searchCompleteHitsWithin(t.Context(), request, 300, 300)
	if err != nil || !probe.changed || len(result.Results) != 3 || !result.TotalLowerBound ||
		result.Partial || len(result.Facets) != 0 {
		t.Fatalf("result=%#v changed=%t error=%v", result, probe.changed, err)
	}
}

func TestFacetCountRequiresExhaustionWithinHitBudget(t *testing.T) {
	index, _ := facetReorderIndex(t)
	request := SearchRequest{Query: "amber lantern", MaxResults: 3, WithFacets: true}
	result, _, err := index.searchCompleteHitsWithin(t.Context(), request, 300, 301)
	if err != nil || len(result.Results) != 3 || result.Total != 300 || result.Partial ||
		result.TotalLowerBound || facetTermCounts(result.Facets, "language")["en"] != 300 {
		t.Fatalf("limit minus one result=%#v error=%v", result, err)
	}
	for _, budget := range []int{300, 299} {
		result, _, err := index.searchCompleteHitsWithin(t.Context(), request, 300, budget)
		if err != nil || len(result.Results) != 3 || !result.TotalLowerBound || result.Partial ||
			len(result.Facets) != 0 {
			t.Fatalf("budget=%d result=%#v error=%v", budget, result, err)
		}
	}
	if err := index.Delete(t.Context(), "https://sample.invalid/299"); err != nil {
		t.Fatal(err)
	}
	result, _, err = index.searchCompleteHitsWithin(t.Context(), request, 300, 300)
	if err != nil || len(result.Results) != 3 || result.Total != 299 || result.Partial ||
		result.TotalLowerBound || facetTermCounts(result.Facets, "language")["en"] != 299 {
		t.Fatalf("limit minus one at same budget result=%#v error=%v", result, err)
	}
}

func TestFacetCountHandlesDeletionsBeforeCursor(t *testing.T) {
	documents := make([]documentstore.Document, 700)
	for position := range documents {
		documents[position] = documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://sample.invalid/%03d", position),
			Title:         "amber lantern",
			Language:      "en",
		}
	}
	index, err := NewBleveDiskIndex(
		t.Context(), filepath.Join(t.TempDir(), "facet-count-deletions.bleve"),
		newFakeDocumentDirectory(documents...), &fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	request := SearchRequest{Query: "amber lantern", MaxResults: 3, WithFacets: true}
	control, err := index.Search(t.Context(), request)
	if err != nil || control.Total != len(documents) || control.TotalLowerBound ||
		control.Partial ||
		facetTermCounts(control.Facets, "language")["en"] != len(documents) {
		t.Fatalf("unchanged result=%#v error=%v", control, err)
	}
	probe := &facetCountDeleteProbe{bleveIndexContract: index.alias, index: index}
	index.alias = probe
	result, err := index.Search(t.Context(), request)
	if err != nil || probe.deleted != 200 || result.Total != len(documents) ||
		result.TotalLowerBound || result.Partial ||
		facetTermCounts(result.Facets, "language")["en"] != len(documents) {
		t.Fatalf("result=%#v deleted=%d error=%v", result, probe.deleted, err)
	}
}

type facetRowDeleteProbe struct {
	bleveIndexContract
	index   *BleveDiskIndex
	deleted int
}

func (probe *facetRowDeleteProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	result, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return result, fmt.Errorf("search page: %w", err)
	}
	if request.Score == bleve.ScoreNone || probe.deleted != 0 {
		return result, nil
	}
	for _, hit := range result.Hits[:200] {
		if err := probe.index.Delete(ctx, hit.ID); err != nil {
			return nil, err
		}
		probe.deleted++
	}
	return result, nil
}

func TestFacetRowsContinueAfterDeletionsBeforeCursor(t *testing.T) {
	documents := make([]documentstore.Document, 700)
	for position := range documents {
		author := "other"
		if position >= 512 {
			author = "selected"
		}
		documents[position] = documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://sample.invalid/%03d", position),
			Title:         "amber lantern",
			Language:      "en",
			Metadata:      map[string]string{"author": author},
		}
	}
	index, err := NewBleveDiskIndex(
		t.Context(), filepath.Join(t.TempDir(), "facet-row-deletions.bleve"),
		newFakeDocumentDirectory(documents...), &fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	request := SearchRequest{
		Query: "amber lantern", Author: "selected", MaxResults: 3, WithFacets: true,
	}
	control, err := index.Search(t.Context(), request)
	if err != nil || len(control.Results) != 3 || control.Total != 188 ||
		control.TotalLowerBound || control.Partial ||
		facetTermCounts(control.Facets, "author")["selected"] != 188 {
		t.Fatalf("unchanged result=%#v error=%v", control, err)
	}
	probe := &facetRowDeleteProbe{bleveIndexContract: index.alias, index: index}
	index.alias = probe
	result, err := index.Search(t.Context(), request)
	if err != nil || probe.deleted != 200 || len(result.Results) != 3 || result.Total != 141 ||
		result.TotalLowerBound || result.Partial ||
		facetTermCounts(result.Facets, "author")["selected"] != 141 {
		t.Fatalf("result=%#v deleted=%d error=%v", result, probe.deleted, err)
	}
}

func TestFacetCountContinuesAfterFullLaterPageWithChangedTotal(t *testing.T) {
	documents := make([]documentstore.Document, 512)
	for position := range documents {
		documents[position] = documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://sample.invalid/%03d", position),
			Title:         "amber lantern",
			Language:      "en",
		}
	}
	directory := newFakeDocumentDirectory(documents...)
	index, err := NewBleveDiskIndex(
		t.Context(), filepath.Join(t.TempDir(), "facet-count-full-page.bleve"),
		directory, &fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	request := SearchRequest{Query: "amber lantern", MaxResults: 3, WithFacets: true}
	control, err := index.Search(t.Context(), request)
	if err != nil || control.Total != 512 || control.TotalLowerBound || control.Partial {
		t.Fatalf("unchanged result=%#v error=%v", control, err)
	}
	probe := &facetCountBalancedWriteProbe{
		bleveIndexContract: index.alias, index: index, directory: directory,
	}
	index.alias = probe
	result, err := index.Search(t.Context(), request)
	if err != nil || !probe.changed || result.Total != 513 || result.TotalLowerBound ||
		result.Partial || facetTermCounts(result.Facets, "author")["new-author"] != 1 {
		t.Fatalf("result=%#v changed=%t error=%v", result, probe.changed, err)
	}
}

type facetCountShardFailureProbe struct {
	bleveIndexContract
	countPages int
}

func (probe *facetCountShardFailureProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	result, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return result, fmt.Errorf("search page: %w", err)
	}
	if request.Score != bleve.ScoreNone {
		return result, nil
	}
	probe.countPages++
	if probe.countPages == 2 {
		result.Status = &bleve.SearchStatus{Total: 1, Failed: 1}
	}
	return result, nil
}

func TestFacetCountRejectsFailedLaterShard(t *testing.T) {
	index, _ := facetReorderIndex(t)
	request := SearchRequest{Query: "amber lantern", MaxResults: 3, WithFacets: true}
	control, err := index.Search(t.Context(), request)
	if err != nil || control.Total != 300 || control.Partial || control.TotalLowerBound ||
		facetTermCounts(control.Facets, "author")["duplicate-author"] != 1 {
		t.Fatalf("complete result=%#v error=%v", control, err)
	}
	probe := &facetCountShardFailureProbe{bleveIndexContract: index.alias}
	index.alias = probe
	result, err := index.Search(t.Context(), request)
	if !errors.Is(err, errIncompleteBleveSearch) || probe.countPages != 2 ||
		result.Total != 0 || len(result.Facets) != 0 {
		t.Fatalf("result=%#v count pages=%d error=%v", result, probe.countPages, err)
	}
}

type facetRowInsertProbe struct {
	bleveIndexContract
	index     *BleveDiskIndex
	directory *fakeDocumentDirectory
	document  documentstore.Document
	inserted  bool
}

func (probe *facetRowInsertProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	result, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return result, fmt.Errorf("search page: %w", err)
	}
	if request.Score == bleve.ScoreNone || probe.inserted {
		return result, nil
	}
	probe.inserted = true
	probe.directory.documents[documentID(probe.document)] = probe.document
	if err := probe.index.Index(ctx, probe.document); err != nil {
		return nil, err
	}
	return result, nil
}

func TestFacetRowsHandleInsertionDuringScan(t *testing.T) {
	index, original := facetReorderIndex(t)
	for id, document := range original.directory.documents {
		document.Metadata["author"] = "other-author"
		original.directory.documents[id] = document
	}
	probe := &facetRowInsertProbe{
		bleveIndexContract: index.alias,
		index:              index,
		directory:          original.directory,
		document: documentstore.Document{
			NormalizedURL: "https://sample.invalid/000-new",
			Title:         "amber lantern",
			Language:      "en",
			Metadata:      map[string]string{"author": "other-author"},
		},
	}
	index.alias = probe
	result, err := index.Search(t.Context(), SearchRequest{
		Query: "amber lantern", Author: "not-present", MaxResults: 3, WithFacets: true,
	})
	if err != nil || !probe.inserted || len(result.Results) != 0 || result.Total != 0 ||
		result.Partial || result.TotalLowerBound || len(result.Facets) != 0 {
		t.Fatalf("result=%#v inserted=%t error=%v", result, probe.inserted, err)
	}
}

type facetCountDeadlineProbe struct {
	bleveIndexContract
	countCalls int
}

func (probe *facetCountDeadlineProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	if request.Score == bleve.ScoreNone {
		probe.countCalls++
		<-ctx.Done()
		return nil, fmt.Errorf("search context: %w", context.Cause(ctx))
	}
	result, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return result, fmt.Errorf("search page: %w", err)
	}
	return result, nil
}

func TestFacetCountDeadlineRetainsRows(t *testing.T) {
	index, _ := facetReorderIndex(t)
	request := SearchRequest{Query: "amber lantern", MaxResults: 3, WithFacets: true}
	control, err := index.Search(t.Context(), request)
	if err != nil || control.Total != 300 || control.TotalLowerBound || control.Partial ||
		facetTermCounts(control.Facets, "author")["duplicate-author"] != 1 {
		t.Fatalf("complete result=%#v error=%v", control, err)
	}
	probe := &facetCountDeadlineProbe{bleveIndexContract: index.alias}
	index.alias = probe
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	result, err := index.Search(ctx, request)
	if err != nil || len(result.Results) != 3 || !result.TotalLowerBound || result.Partial ||
		len(result.Facets) != 0 || probe.countCalls != 1 {
		t.Fatalf("result=%#v error=%v count calls=%d", result, err, probe.countCalls)
	}
}

func TestFacetCountDeadlineAfterExhaustedRows(t *testing.T) {
	index, _ := facetReorderIndex(t)
	request := SearchRequest{
		Query: "amber lantern", Author: "duplicate-author", MaxResults: 3, WithFacets: true,
	}
	control, err := index.Search(t.Context(), request)
	if err != nil || len(control.Results) != 1 || control.Total != 1 || control.TotalLowerBound ||
		control.Partial || facetTermCounts(control.Facets, "author")["duplicate-author"] != 1 {
		t.Fatalf("complete result=%#v error=%v", control, err)
	}
	probe := &facetCountDeadlineProbe{bleveIndexContract: index.alias}
	index.alias = probe
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	result, err := index.Search(ctx, request)
	if err != nil || len(result.Results) != 1 || !result.TotalLowerBound || result.Partial ||
		len(result.Facets) != 0 || probe.countCalls != 1 {
		t.Fatalf("result=%#v error=%v count calls=%d", result, err, probe.countCalls)
	}
}

type facetDocumentSetProbe struct {
	*fakeDocumentDirectory
	batchCalls int
}

func (directory *facetDocumentSetProbe) Documents(
	ctx context.Context,
	ids []string,
) ([]documentstore.Document, []bool, error) {
	directory.batchCalls++
	documents := make([]documentstore.Document, len(ids))
	found := make([]bool, len(ids))
	for position, id := range ids {
		documents[position], found[position] = directory.documents[id]
	}
	if err := ctx.Err(); err != nil {
		return documents, found, fmt.Errorf("document context: %w", err)
	}
	return documents, found, nil
}

type facetCountDocumentSetFault struct {
	*fakeDocumentDirectory
	err       error
	documents []documentstore.Document
	found     []bool
	calls     int
}

func (directory *facetCountDocumentSetFault) Documents(
	ctx context.Context,
	_ []string,
) ([]documentstore.Document, []bool, error) {
	directory.calls++
	if err := ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("document context: %w", err)
	}
	return directory.documents, directory.found, directory.err
}

func TestFacetCountProjectionSetPreservesOrderAndRejectsFailures(t *testing.T) {
	first := documentstore.Document{NormalizedURL: "https://sample.invalid/one", Title: "one"}
	second := documentstore.Document{NormalizedURL: "https://sample.invalid/two", Title: "two"}
	hits := []*search.DocumentMatch{{ID: second.NormalizedURL}, {ID: first.NormalizedURL}}
	directory := &facetCountDocumentSetFault{
		fakeDocumentDirectory: newFakeDocumentDirectory(first, second),
		documents:             []documentstore.Document{second, first},
		found:                 []bool{true, true},
	}
	index := &BleveDiskIndex{documents: directory}
	projections, found, err := index.loadTextConditionCountProjections(
		t.Context(),
		hits,
		SearchRequest{},
	)
	if err != nil || len(projections) != 2 || !reflect.DeepEqual(found, []bool{true, true}) ||
		!reflect.DeepEqual(projections[0].document, second) ||
		!reflect.DeepEqual(projections[1].document, first) {
		t.Fatalf("projections=%#v found=%v error=%v", projections, found, err)
	}
	failure := errors.New("synthetic document failure")
	directory.err = failure
	if _, _, err := index.loadTextConditionCountProjections(
		t.Context(),
		hits,
		SearchRequest{},
	); !errors.Is(
		err,
		failure,
	) {
		t.Fatalf("document failure=%v", err)
	}
	directory.err = nil
	for _, example := range []struct {
		documents []documentstore.Document
		found     []bool
	}{
		{documents: []documentstore.Document{first}, found: []bool{true, true}},
		{documents: []documentstore.Document{first, second}, found: []bool{true}},
	} {
		directory.documents, directory.found = example.documents, example.found
		if _, _, err := index.loadTextConditionCountProjections(
			t.Context(),
			hits,
			SearchRequest{},
		); err == nil ||
			!strings.Contains(err.Error(), "document set results") {
			t.Fatalf("malformed document set error=%v", err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := index.loadTextConditionCountProjections(
		ctx,
		hits,
		SearchRequest{},
	); !errors.Is(
		err,
		context.Canceled,
	) {
		t.Fatalf("canceled document set error=%v", err)
	}
	index.documents = directory.fakeDocumentDirectory
	projections, found, err = index.loadTextConditionCountProjections(
		t.Context(),
		hits,
		SearchRequest{},
	)
	if err != nil || len(projections) != 2 || !reflect.DeepEqual(found, []bool{true, true}) ||
		!reflect.DeepEqual(projections[0].document, second) ||
		!reflect.DeepEqual(projections[1].document, first) {
		t.Fatalf("fallback projections=%#v found=%v error=%v", projections, found, err)
	}
}

func TestFacetCountPropagatesDocumentSetFailure(t *testing.T) {
	documents := facetReorderDocuments()
	directory := &facetCountDocumentSetFault{
		fakeDocumentDirectory: newFakeDocumentDirectory(documents...),
	}
	index, err := NewBleveDiskIndex(
		t.Context(), filepath.Join(t.TempDir(), "facet-document-failure.bleve"),
		directory, &fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	request := SearchRequest{Query: "amber lantern", MaxResults: 3, WithFacets: true}
	failure := errors.New("synthetic document failure")
	directory.err = failure
	result, err := index.Search(t.Context(), request)
	if !errors.Is(err, failure) || len(result.Facets) != 0 || result.Total != 0 {
		t.Fatalf("result=%#v error=%v", result, err)
	}
	directory.err = nil
	directory.documents = make([]documentstore.Document, 256)
	directory.found = make([]bool, 256)
	for position := range directory.documents {
		directory.documents[position] = documents[position]
		directory.found[position] = true
	}
	directory.found[0] = false
	page := make([]*search.DocumentMatch, 256)
	for position, document := range documents[:256] {
		page[position] = &search.DocumentMatch{ID: documentID(document)}
	}
	projections, found, err := index.loadTextConditionCountProjections(t.Context(), page, request)
	if err != nil || len(projections) != len(page) || found[0] || !found[1] {
		t.Fatalf("projections=%d found=%v error=%v", len(projections), found, err)
	}
}

func TestFacetCountExcludesMissingStoredDocuments(t *testing.T) {
	documents := facetReorderDocuments()
	index, err := NewBleveDiskIndex(
		t.Context(), filepath.Join(t.TempDir(), "facet-count-orphan.bleve"),
		newFakeDocumentDirectory(documents...), &fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	request := SearchRequest{Query: "amber lantern", MaxResults: 3, WithFacets: true}
	baseline, orphans, err := index.searchCompleteHitsWithin(
		t.Context(),
		request,
		len(documents),
		1000,
	)
	if err != nil || baseline.Total != len(documents) || len(orphans) != 0 {
		t.Fatalf("baseline total=%d orphans=%v error=%v", baseline.Total, orphans, err)
	}
	missing := documents[157]
	delete(index.documents.(*fakeDocumentDirectory).documents, documentID(missing))
	result, orphans, err := index.searchCompleteHitsWithin(
		t.Context(),
		request,
		len(documents),
		1000,
	)
	if err != nil || result.Total != len(documents)-1 || result.TotalLowerBound || result.Partial ||
		facetTermCounts(result.Facets, "author")["duplicate-author"] != 0 {
		t.Fatalf("total=%d orphans=%v error=%v", result.Total, orphans, err)
	}
	found := false
	for _, id := range orphans {
		found = found || id == documentID(missing)
	}
	if !found {
		t.Fatalf("missing orphan %q in %v", documentID(missing), orphans)
	}
}

func TestFacetCountBatchesStoredDocumentsByPage(t *testing.T) {
	documents := facetReorderDocuments()
	directory := &facetDocumentSetProbe{
		fakeDocumentDirectory: newFakeDocumentDirectory(documents...),
	}
	index, err := NewBleveDiskIndex(
		t.Context(), filepath.Join(t.TempDir(), "facet-document-set.bleve"),
		directory, &fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	result, err := index.Search(t.Context(), SearchRequest{
		Query: "amber lantern", MaxResults: 3, WithFacets: true,
	})
	if err != nil || result.Total != len(documents) || len(result.Results) != 3 ||
		directory.batchCalls != 2 || directory.loads != 3 {
		t.Fatalf("total=%d rows=%d batches=%d individual=%d error=%v", result.Total,
			len(result.Results), directory.batchCalls, directory.loads, err)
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
			assertFacetCapacity(t, index, len(documents), languages)
		})
	}
}

func assertFacetCapacity(t *testing.T, index SearchIndex, documents int, languages []string) {
	t.Helper()
	result, err := index.Search(t.Context(), SearchRequest{
		Query: "shared observatory", MaxResults: 3, WithFacets: true,
	})
	if err != nil || len(result.Results) != 3 || result.Total != documents ||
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
	if count := facetTermCounts(result.Facets, "protocol")["https"]; count != documents {
		t.Fatalf("protocol count = %d, want %d", count, documents)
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
